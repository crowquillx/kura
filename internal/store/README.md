# internal/store

Kura's SQLite database (`modernc.org/sqlite`, pure Go): migrations, the sqlc-generated queries in `db/`, the publisher's journal, the job queue and the event log.

```go
st, _ := store.Open(ctx, "data/kura.db")   // applies pending migrations
st.Q()                                      // *db.Queries on the single writer connection
st.R()                                      // *db.Queries on the read pool
st.Keyed()                                  // *db.Queries on the small pool for lookups by key
st.Tx(ctx, func(q *db.Queries) error { … }) // one write transaction
```

- **Connections.** WAL, `foreign_keys=ON`, `busy_timeout` 10 s, `synchronous=NORMAL`. One writer connection (`BEGIN IMMEDIATE`) with every statement prepared once, a read pool of four and a keyed pool of two, both with `query_only`. A read on `Q()` waits for the write transaction under way, which an import can hold for hundreds of milliseconds; a read on `R()` or `Keyed()` does not, and sees every write committed before it started. A read that decides what to write stays on `Q()` or inside `Tx`. `Keyed()` is for a request's session, API key and user and for settings: slow lists fill the pool of `R()` and cannot make those wait. Never run a list on it. `Setting` reads there; a value that is changed and stored again is read with `SettingForUpdate`. Reads that overlap without a gap keep SQLite from restarting the write-ahead log, so `Tx` empties it once it is past 64 MiB (`trimWAL`): it holds the writer for at most a second, at most every ten; past 256 MiB for at most ten seconds.
- **Migrations.** `migrations/NNNN_name.sql`, embedded, numbered 1..N without gaps, each applied in its own transaction and recorded in `schema_migrations`. `Migrate` is idempotent. A database newer than the binary is refused.
- **Timestamps** are `store.TimeLayout`: RFC 3339 UTC with fixed millisecond width, so text comparison orders by time.
- **sqlc.** Schema from `migrations/`, queries from `queries/`, output committed in `db/`. Regenerate with `make generate`. SQLite uses a partial index only for a query that implies its condition: a lookup by `info_hash = ?` has to say `info_hash <> ''` too. `TestLookupsUsePartialIndexes` checks the plans of such lookups.
- **Acquisition tables** (`0007_acquisition.sql`, queries in `queries/acquire.sql`): `indexers`, `backends`, `quality_profiles`, `monitors`, `acquisitions`, `acquisition_episodes`, `acquisition_history`, `blocklist`, `backend_audit`, and four columns on `media_assets` (`info_hash`, `acquisition_id`, `quality_score`, `ident_hints`). Three rules are in the schema itself: a unique index over `(anidb_aid, kind, number)` where `in_flight = 1` (one acquisition under way per episode); a unique index over `info_hash` for live acquisitions; triggers that refuse an update of `acquisition_history`, and an update or a deletion of `backend_audit`. `indexers.api_key`, `backends.secret` and `acquisitions.candidates` hold secrets in clear.

- **AniDB tables** (`0008_anidb.sql`, queries in `queries/anidb.sql`): `anidb_state` (limiter state per channel), `anidb_http_cache` (the gzip-compressed raw reply per anime), `anidb_anime`, `anidb_titles`, `anidb_relations`, `anidb_episodes`, `anidb_episode_titles` (metadata with `source` and `fetched_at`), `franchise_overrides`, and `anidb_file_lookups` (one row per ED2K and exact size, with a `CHECK` that a `found` row has a file ID). The metadata and lookup tables are in `StateTables`; the state and the cache record requests and are not. The AniDB password is in `settings` under the key `anidb`, in clear.

## Journal and owned manifest

`st.Journal(ctx, presentationID)` implements `publish.Journal` on `publish_journal`. Each call takes a batch and is one transaction. `Begin` inserts one pending row per operation; the stored operation has no ID, which `Pending` takes from the row. `Commit` marks the operations committed and mirrors `publish.Owned.Record` into `published_links`, `published_files` and `published_dirs`, all or none; it records the operations it is given and does not read them back. `Discard` deletes pending rows that were begun ahead and never attempted. `Commit`, `Discard` and `Fail` run on the journal's context without its cancellation: they record what is already on disk. `st.Owned` loads the manifest. `published_dirs` was added to the tables named in the design because `publish.Owned` tracks directories too.

## Jobs

`Enqueue(kind, dedupeKey, payload)` adds a job unless a queued or running one has the same key (a partial unique index enforces it). `LeaseJob` claims the oldest runnable job of a kind, or a running one whose lease expired, and increments `lease_epoch`. `Heartbeat`, `CompleteJob` and `FailJob` match on the epoch; a worker whose lease was taken over gets `ErrStaleLease` and its write is not applied. A job whose lease expires after its last attempt is failed.

`LeaseJobByID` claims one named job under the same conditions; the command line uses it to run exactly the scan it queued.

`EnqueueMerge` keeps one queued job per key that later calls add to: the callback receives the queued job's payload and returns the merged one, and `run_after` is pushed out by the debounce, never beyond `created_at` plus the maximum wait. A running job has taken its payload, so the next call queues a second job under `<key>:2`. `RunQueuedNow` makes the queued jobs of a kind runnable at once.

`PruneJobs` deletes finished jobs older than a cutoff, except the newest job of each key it is told to keep; `io_counters` rows of a deleted job keep their numbers and lose the reference. `FoldIOCounters` then replaces, per storage root, the rows before a cutoff that no job refers to by one row with their sums; `io_counters.snapshots` (migration `0028`) is the number of scans a row stands for, 1 for a row a scan wrote. The rows are only read as totals per root (`SumIOCounters`), so no reader sees a difference. The only old row of a root is left alone, which makes a second fold write nothing.

`SaveJobPayload` replaces the payload of a running job, matched on the lease epoch like the other writes of a lease: a handler records there what it has done, so that a retry starts from what is left. `EnqueueMerge` only ever writes the payload of a queued job, so the two do not meet.

`EnqueueWith` adds a retry budget, a start delay and `FollowRunning`: for a job that reads its state when it starts, a call while the job runs queues one follow-up job under the key plus `FollowUpSuffix` instead of returning the running job, whose view may predate the change the call is about. The kind's handler serialises the two. `RequeueExpired` queues every running job whose lease has expired (a worker calls it at start-up). `FailJobPermanent` fails a job whatever attempts remain. `CancelJob` cancels a queued or running job; a running job's worker then fails its next fenced write. `RetryJob` queues a failed or cancelled job again with a fresh budget, unless an active job holds its dedupe key.

## Accounts

`0020_season_order.sql` adds `presentations.season_order` (`release` or `frozen`) and `presentation_shows.season_order` (`release` or `manual`) and `reordered_at` (ADR 0026). `MoveSeasonsOfShowAside` and `SetPresentationSeasonNumber` renumber a show in place in two steps, so that `UNIQUE (show_id, season)` never meets a row not yet moved.

`0019_arr_sources.sql` adds `arr_sources` (a Sonarr instance: name, kind, URL, sealed API key, default profile) and `quality_profile_arr` (which Kura profile is synced from which instance and profile, and how the last sync went). The synced content is not here: it is the `arr` section of the profile's document.

`0018_anizip_file_lookups.sql` adds ani.zip's side of a file lookup to `anidb_file_lookups` (`anizip_state`, `anizip_attempts`, `anizip_last_attempt_at`, `anizip_next_attempt_at`, `anizip_record`, `anizip_note`) and `source`, who supplied the record of a found row; existing found rows get `anidb-udp`. The limiter state of ani.zip's file API is the row `anizip_files` of `anidb_state`. `ListDueAniDBFileLookups` takes `anizip_first`: set, AniDB is offered only the rows ani.zip holds no record for.

`0017_system_api_keys.sql` rebuilds `api_keys` so that `user_id` may be NULL: a system key, owned by no user, which `kura apikey create` makes. `apikeys.go` is the one place a key is made, listed and revoked (`CreateAPIKey`, `ListAPIKeys`, `ListAllAPIKeys`, `RevokeAPIKey`, `RevokeAnyAPIKey`, `HashToken`, `NewToken`, the scope names); the HTTP API and the command line both call it.

`0016_show_ids_and_key_scopes.sql` adds `presentations.show_id_mode`, `presentation_shows.show_id_mode` and `presentation_shows.synthetic_imdb` (ADR 0022), and `api_keys.scopes`. All four are added columns with defaults that keep an existing database behaving as before.

`0003_auth.sql` adds `users` (argon2id PHC string), `sessions` and `api_keys`. A session token and an API key are stored as the SHA-256 of a 256-bit random value; the value itself is never stored.

`ReadDB()` exposes the read pool for hand-written list queries whose filters and ordering are chosen per request. It cannot write (`query_only`).

## Events

`Emit` appends to `events`. A trigger refuses `UPDATE`. `DELETE` is refused for every row at or above the retention mark, `events_retention.prune_before_id` (`0005_events_retention.sql`); the mark starts at 0, so nothing can be deleted until a prune raises it, and it only rises. `PruneEvents(cutoff, keepFromID)` raises the mark and deletes below it in one transaction: events written before the cutoff, and never one with an ID at or above `keepFromID`. The mark is the record of how far the log has been cut. Event IDs are `AUTOINCREMENT` and are never reused.

## Notes on the schema

- `identifications.current` marks the one live identification per asset (partial unique index); `superseded_by` links an old row to its replacement. `content_verified` has `CHECK (content_verified = 0)`.
- `media_assets.last_seen_at` is written when an asset is first seen and when what was observed changes. For an unchanged asset the last sighting is `storage_roots.last_scan_at`. This keeps a repeated scan from rewriting every row.
- `storage_roots.sentinel` and `allow_same_device` configure the mount probe.
- `asset_source_findings` (`0004_source_findings.sql`) holds findings about library links; a partial unique index allows one open finding per link and kind. `anime.episode_count` (`0006_provisional_anime.sql`) is what a person said about the length of a provisional anime.
- `Dump(tables...)` and `StateTables` give a deterministic text of the state tables and the event log; `kura report --state-hash` prints its SHA-256.
