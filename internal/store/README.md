# internal/store

Kura's SQLite database (`modernc.org/sqlite`, pure Go): migrations, the sqlc-generated queries in `db/`, the publisher's journal, the job queue and the event log.

```go
st, _ := store.Open(ctx, "data/kura.db")   // applies pending migrations
st.Q()                                      // *db.Queries on the single writer connection
st.R()                                      // *db.Queries on the read pool
st.Tx(ctx, func(q *db.Queries) error { … }) // one write transaction
```

- **Connections.** WAL, `foreign_keys=ON`, `busy_timeout` 10 s, `synchronous=NORMAL`. One writer connection (`BEGIN IMMEDIATE`) with every statement prepared once, and a read pool of four with `query_only`.
- **Migrations.** `migrations/NNNN_name.sql`, embedded, numbered 1..N without gaps, each applied in its own transaction and recorded in `schema_migrations`. `Migrate` is idempotent. A database newer than the binary is refused.
- **Timestamps** are `store.TimeLayout`: RFC 3339 UTC with fixed millisecond width, so text comparison orders by time.
- **sqlc.** Schema from `migrations/`, queries from `queries/`, output committed in `db/`. Regenerate with `make generate`.

## Journal and owned manifest

`st.Journal(ctx, presentationID)` implements `publish.Journal` on `publish_journal`. `Commit` marks the operation committed and mirrors `publish.Owned.Record` into `published_links`, `published_files` and `published_dirs` in one transaction. `st.Owned` loads the manifest. `published_dirs` was added to the tables named in the design because `publish.Owned` tracks directories too.

## Jobs

`Enqueue(kind, dedupeKey, payload)` adds a job unless a queued or running one has the same key (a partial unique index enforces it). `LeaseJob` claims the oldest runnable job of a kind, or a running one whose lease expired, and increments `lease_epoch`. `Heartbeat`, `CompleteJob` and `FailJob` match on the epoch; a worker whose lease was taken over gets `ErrStaleLease` and its write is not applied. A job whose lease expires after its last attempt is failed.

`EnqueueWith` adds a retry budget and a start delay. `RequeueExpired` queues every running job whose lease has expired (a worker calls it at start-up). `FailJobPermanent` fails a job whatever attempts remain. `CancelJob` cancels a queued or running job; a running job's worker then fails its next fenced write. `RetryJob` queues a failed or cancelled job again with a fresh budget, unless an active job holds its dedupe key.

## Accounts

`0003_auth.sql` adds `users` (argon2id PHC string), `sessions` and `api_keys`. A session token and an API key are stored as the SHA-256 of a 256-bit random value; the value itself is never stored.

`ReadDB()` exposes the read pool for hand-written list queries whose filters and ordering are chosen per request. It cannot write (`query_only`).

## Events

`Emit` appends to `events`. Triggers refuse `UPDATE` and `DELETE` on the table.

## Notes on the schema

- `identifications.current` marks the one live identification per asset (partial unique index); `superseded_by` links an old row to its replacement. `content_verified` has `CHECK (content_verified = 0)`.
- `media_assets.last_seen_at` is written when an asset is first seen and when what was observed changes. For an unchanged asset the last sighting is `storage_roots.last_scan_at`. This keeps a repeated scan from rewriting every row.
- `storage_roots.sentinel` and `allow_same_device` configure the mount probe.
- `Dump(tables...)` and `StateTables` give a deterministic text of the state tables and the event log; `kura report --state-hash` prints its SHA-256.
