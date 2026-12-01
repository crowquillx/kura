# 0020. An AniList list creates monitors and never deletes anything

Date: 2026-12-01. Status: Accepted. Implemented in `internal/app/anilist.go`; migration `0013`. Described for operators in [anilist.md](../anilist.md).

## Context

Specification section 16 asks for AniList authentication and list sync "with a stated source of truth per field and outbound changes separately switchable". A list sync that mirrors a list in both directions makes AniList an owner of Kura's library: an entry removed by mistake, an account connected to the wrong instance, or an empty answer from the API would then remove monitors, or worse.

## Decision

- **AniList owns list membership; Kura owns everything it does about it.** The table in [anilist.md](../anilist.md#who-owns-which-field) is the statement per field.
- **A rule per list** (`ignore`, `add_unmonitored`, `monitor` with a profile and a mode) creates a monitor for an anime that has none. A sync never changes a monitor that exists, whoever made it.
- **Removal never deletes.** When an anime is on no list with a rule any more, the one thing a sync may do is switch off a monitor that a rule created, and only if no acquisition of that anime was created since the monitor was. It switches the monitor on again if the entry returns and nobody touched it. A monitor a person made is never touched.
- **An empty answer stops nothing.**
- **The ownership guard holds**: an anime a reference library holds is reported as owned elsewhere and gets no monitor from a rule, whatever `acquire.owned_elsewhere` says.
- **A new account acquires nothing by default**: `CURRENT` and `PLANNING` are `add_unmonitored`, the rest `ignore`.
- **Outbound is a separate switch that cannot be switched on** until Kura has watch data. The mutation exists in the client and is tested against the fake; the application feeds it an empty source.
- **Sequels and prequels are suggestions.** `anilist.auto_monitor_sequels` is off by default and, when on, covers direct sequels only.
- **OAuth**: authorization-code grant; a random `state` stored as a hash, valid once for ten minutes; the callback needs the administrator's session as well; the client secret and the token are sealed. The redirect URI is built from `--base-url`, without which nothing can be connected.
- **`add_unmonitored` is a monitor in mode `none`**, because Kura has no other record of "an anime the operator cares about and does not want acquired".

## Consequences

- Disconnecting, switching inbound off, a revoked token or an AniList outage leave every monitor as it is.
- A changed rule does not reach monitors that exist. That is deliberate and can surprise: the screen says so.
- The stop rule needs to know which monitors a rule made (`anilist_rule_monitors`) and when.
- Nothing here was run against AniList. The endpoint addresses, the echo of `state` and the shape of the list query are from recollection of the documentation.
