# 0017. Scheduled backups are on by default

Date: 2026-12-01. Status: Accepted. Implemented in `internal/app` (`backup.schedule_hours`, `backup.keep`, job `backup`). Records a default that was chosen on 2026-12-01 without a record.

## Context

Kura's database holds what cannot be derived again: decisions a person made in review, overrides, the names a franchise presentation assigned once (ADR 0015), acquisition history and the reference counts. The published tree can be rebuilt from it (`kura library rebuild`); the reverse is not true.

`kura backup` and the `backup` job write an archive of the database (taken online) and the dataset files. The server can run that job on a schedule. Whether it does so without being asked had to be decided.

A backup that must be switched on is one most installations do not have on the day they need it. Against that: a default that writes files nobody asked for uses disk and adds a directory to the data directory.

## Decision

- `backup.schedule_hours` defaults to **24**: `kura serve` writes one archive a day into `<data>/backups`.
- `backup.keep` defaults to **7**: after a new archive is written, older scheduled ones are deleted.
- `0` for `backup.schedule_hours` turns the schedule off. Backups on request are unaffected.
- A scheduled archive holds the database and the dataset files. It does **not** hold the image cache, which can be downloaded again, and it does **not** hold `secret.key`: stored secrets are in it as ciphertext only. The key enters an archive only when an operator asks for it (`kura backup --with-key`).

## Consequences

- A `backups` directory appears in the data directory of every server, and holds up to seven archives of the database and the datasets. The operator of a small disk must know the setting.
- The archives are on the same volume as the database. They protect against a damaged database, a bad migration and a mistake; they do not protect against the loss of the volume. Copying them elsewhere is the operator's job, and `GET /backups/{name}` exists for it.
- A restore from a scheduled archive needs the original `secret.key`; without it the stored secrets must be entered again (`kura secrets reset`). This is the price of never writing the key where it was not asked for.
- No scheduled backup of a real deployment has been restored (`docs/development-status.md`, "Backend improvements added on 2026-12-01").
