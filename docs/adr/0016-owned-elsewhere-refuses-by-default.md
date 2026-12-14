# 0016. An anime another library already holds is not acquired by default

Date: 2026-12-01. Status: Accepted. Implemented in `internal/app` (`acquire.owned_elsewhere`) and `internal/acquire`. Records a default that was chosen on 2026-12-01 without a record.

## Context

A storage root of kind `reference` is a library another tool owns. Kura lists it and reads the AniDB IDs in its names, nothing else. An anime is "owned elsewhere" when it, or a member of its franchise, is in such a root.

The setting `acquire.owned_elsewhere` says what acquisition does with such an anime. It has three values: `allow`, `warn` and `refuse`. One of them had to be the default.

Acquiring is the one thing Kura does that costs something outside it: an add at the backend is a submission to the debrid provider, and a second copy of a franchise in a second library shows up twice in the media server. Neither is undone by changing a setting afterwards.

## Decision

- The default is **`refuse`**.
- Under `refuse`, a monitor skips the anime and records why (`monitor.skipped`, reason `owned_elsewhere`), RSS never grabs it, and an interactive grab is answered `409 owned_elsewhere` unless the request carries `override_owned_elsewhere: true`.
- The guard applies to acquisition only. Importing an existing library is never refused: the conflict is recorded and reported (`ownership_conflicts`, the events `ownership.conflict` and `ownership.resolved`) under every value.
- `warn` grabs and records the grab as a warning; `allow` holds nothing back. Both are one setting away.

## Consequences

- An operator who defines a reference root and then monitors an anime of a franchise that root holds sees nothing arrive until they read the reason on the monitor or change the setting. The reason is in the monitor's report, the event log and `GET /ownership`.
- The check is as wide as the franchise membership Kura knows. An anime without stored relations is matched only by its own AniDB ID, so the default refuses less than it could, never more.
- Without a reference root the setting has no effect: nothing is owned elsewhere.
- A person can always override one grab; no automatic path can.
- Not run against the owner's second library (`docs/development-status.md`, "Backend improvements added on 2026-12-01", item 1).
