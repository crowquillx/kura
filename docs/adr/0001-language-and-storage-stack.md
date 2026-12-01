# 0001. Language and storage stack

Date: 2026-11-30. Status: Accepted.

## Context

Kura must be easy to self-host: one process, no external services, Linux on `amd64` and `arm64`. The specification prefers Go, SQLite and an embedded web interface unless research finds a reason to change. Research found none. The Silo plugin SDK is Go only (`research/silo.md`, section 1), so a companion plugin can share types with Kura.

## Decision

- Language: Go.
- Storage: SQLite in WAL mode, through `modernc.org/sqlite` (pure Go, no C toolchain, simple cross-compilation).
- Queries: sqlc, with explicit numbered migrations.
- Interface: React, TypeScript, Vite, TanStack and Tailwind, built to static assets and embedded in the binary.
- Shape: a modular monolith. One binary, one database file.
- Logging: `log/slog`. Standard library first; a new dependency needs an ADR.

## Consequences

- One writer at a time. Long work is split into short transactions, and the job queue is a table, not a broker.
- No PostgreSQL, Redis or message broker to run or back up. Backup is the database file plus configuration.
- The pure-Go SQLite driver is slower than the C one. Performance targets are measured before anything is optimised.
- Package boundaries are enforced by import direction and review, not by process boundaries. See `AGENTS.md`.
- The interface needs Node and pnpm at build time only.
