# AniList account

Kura can connect one AniList account and act on its lists: a rule per list says whether the anime on it are monitored. It also lists sequels and prequels of what is monitored. The decision record is [ADR 0020](adr/0020-anilist-lists-never-delete.md); the code is `internal/anilist/account.go` (the requests) and `internal/app/anilist.go` (rules, sync).

**Never run against AniList.** The OAuth flow and the authenticated queries were written from AniList's published documentation as recalled, and tested against a fake (`internal/testfakes`). The first live connection is where the endpoint addresses, the `state` parameter and the shape of `MediaListCollection` get checked. The anonymous metadata client is a different matter: it was run once against the live API ([development-status.md](development-status.md)).

## Connecting

1. Start Kura with `--base-url https://kura.example` (or `KURA_BASE_URL`). AniList sends the browser back to an address built from it; without it nothing can be connected.
2. At AniList, under Settings → Developer, create an API client. Its redirect URL is exactly the one Kura shows under Settings → AniList:

   ```
   <base-url>/api/v1/anilist/oauth/callback
   ```
3. Enter the client ID and the client secret under Settings → AniList and press Connect. The browser goes to AniList, you approve, and it comes back to Settings → AniList.

Kura uses the authorization-code grant. What protects the round trip:

- Kura issues a random `state` (256 bits) per attempt, keeps only its SHA-256, and accepts it once within ten minutes. A callback with another state changes nothing and reaches no AniList endpoint.
- The callback also needs the administrator's session. It is a top-level navigation, which carries the session cookie (`SameSite=Lax`).
- The code is traded for a token in a server-to-server request; the page never sees the code, and the answer to the browser is a redirect to `/settings/anilist?anilist=<outcome>`.
- The client secret and the token are stored encrypted with the key file and are never returned by the API. AniList issues a token for a year and Kura uses no refresh grant: when the token ends or is revoked, the sync stops, the screen says so (`token_refused`), and you connect again.

Disconnect removes the token and the account. The rules, the last-read lists and every monitor stay.

## Who owns which field

| Field | Source of truth | Direction | What Kura does |
|---|---|---|---|
| Which anime are on which list (status lists and custom lists) | AniList | in | Reads them at every sync and keeps the last reading (`anilist_entries`) |
| An entry's status and progress | AniList | in | Stored with the entry, shown, used for nothing else. Never written back |
| The rule of a list (ignore, add unmonitored, monitor with profile and mode) | Kura | — | Settings; AniList knows nothing of it |
| That a monitor exists for an anime on a list | Kura, created from AniList | in | A rule creates it once. From then on it is an ordinary monitor |
| A monitor's mode, profile and enabled switch | Kura | — | A sync never changes them, with the one exception below |
| Enabled switch of a monitor **a rule created**, when its entry left the lists | AniList, narrowly | in | Switched off only if nothing was grabbed for the anime since the monitor was created; switched on again if the entry returns and nobody touched it meanwhile |
| Files, library entries, acquisitions, identifications | Kura | — | Never touched by a sync |
| AniList ↔ AniDB mapping | The mapping datasets | — | Unmapped entries are reported, not guessed |
| Show metadata, relations | AniList (anonymous API) | in | As before: [deployment.md](deployment.md#outbound-services) |
| Watch progress | Nobody yet | out | **Nothing is sent.** See "Outbound" |

## Inbound: lists and rules

Inbound sync is on once an account is connected (`inbound_enabled`). A new account starts with `CURRENT` and `PLANNING` set to **add unmonitored** and every other list ignored, so connecting an account by itself acquires nothing.

A list is a status list (`CURRENT`, `PLANNING`, `COMPLETED`, `PAUSED`, `DROPPED`, `REPEATING`) or a custom list (`custom:<name>`). Each has one rule:

| Rule | Effect on an anime of the list that has no monitor yet |
|---|---|
| `ignore` | Nothing |
| `add_unmonitored` | A monitor in mode `none`: the anime is in Kura's Wanted view and wants nothing. It needs a quality profile (the rule's, or the first one) because every monitor has one |
| `monitor` with profile P in mode M | A monitor in mode M (`all`, `future`, `missing`, `existing_upgrades`, `specials`) with profile P |

An anime on several lists gets the strongest rule among them: `monitor`, then `add_unmonitored`, then `ignore`.

What a sync leaves alone, and reports:

- **An anime that has a monitor already** (`already_monitored`), whoever made it. To have a changed rule apply, change the monitor or delete it.
- **An anime a reference library holds** (`owned_elsewhere`): it is listed with the library and folder that hold it, and no monitor is created. This is the ownership guard of [ADR 0016](adr/0016-owned-elsewhere-refuses-by-default.md); the list rule does not get around it under any setting.
- **An entry no dataset maps** (`unmapped`): AniList IDs are mapped to AniDB IDs through the datasets' AniList link, then their MyAnimeList link, then what ani.zip answered for an anime Kura already asked about. What is left is listed under Settings → AniList → Unmapped entries.

### Removing an entry on AniList

**Removing an entry from AniList never deletes anything in Kura.** No file, no library entry, no acquisition, no monitor row.

The one thing a sync does: a monitor **that a list rule created** is switched off (not deleted) when its anime is on no list with a rule any more **and nothing was grabbed for that anime since the monitor was created**. "Grabbed" is any acquisition of the anime, in any state, created at or after the monitor.

- A monitor a person made is never touched, even if its anime was on a list and left.
- A rule-made monitor something was grabbed for stays as it is (`kept`, reason `grabbed_since`).
- If the entry comes back while the monitor is still off, the sync switches it on again. If a person switched it on meanwhile, the sync forgets that it ever stopped it.
- If AniList answers with no entries at all while rule-made monitors exist, nothing is stopped (`stops_withheld`): an empty answer is not read as "everything was removed".
- Switching inbound off, or disconnecting, stops nothing.

### Dry run and schedule

"Dry run" (`POST /api/v1/anilist/sync` with `dry_run: true`) reads the lists once and returns the full report: monitors to create, to stop, to resume, kept, skipped with reasons, unmapped. It writes nothing, and the real sync computes its report the same way before applying it.

The job `anilist_sync` runs every `anilist.sync_interval_hours` (6; 0 disables the schedule). Every request goes through the AniList client's limit shared with the metadata refresh: at most 20 requests a minute, 1.5 seconds apart. A list read is one request per 500 entries.

## Outbound

Outbound sync has its own switch, off by default, and **it cannot be switched on**: Kura has no watch data yet, so there is no progress it could send to AniList. The switch is shown disabled with that sentence; the API answers `409 outbound_unavailable`. The plumbing exists (`anilist.Client.SaveProgress`, tested against the fake) and is fed by an empty source.

## Related anime

For every enabled monitor Kura follows AniList's `SEQUEL` and `PREQUEL` relations and lists the anime that the library does not hold and nothing monitors: title, format, air status (`FINISHED`, `RELEASING`, `NOT_YET_RELEASED`, `CANCELLED`, `HIATUS`), start date, and whether it is reached directly or through another entry. One click adds a monitor with the profile and the mode of the anime it was reached from.

The list is read from stored AniList records; the sync job fetches the records it finds missing (no account needed, only `metadata.anilist.enabled`). An entry no dataset maps is listed and cannot be monitored; one a reference library holds is marked and cannot be monitored either.

**Nothing on this list is monitored by itself.** The setting `anilist.auto_monitor_sequels` (default **off**) lets the job create a monitor for a **direct sequel** that can be monitored, like its predecessor's. Such a monitor is not a list rule's: no list sync stops it.

## Limits

- One account. No per-list profile overrides beyond the rule.
- A rule never changes a monitor that exists; there is no "follow the list's rule" mode.
- An AniList entry that maps to several AniDB anime gets a monitor for each.
- `add_unmonitored` is a monitor in mode `none`, not a separate kind of record.
- The suggestion walk stops at 60 records per monitored anime.
- Scores, notes and private lists are not read for any purpose; a private list is read like any other because the token is the account's own.
