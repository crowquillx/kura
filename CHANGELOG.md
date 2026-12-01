# Changelog

All notable changes to Kura are recorded here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Kura has no releases yet; once it has, it will follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Research reports on Silo, AniDB identification, mappings and parsing, acquisition and storage, and prior art (`docs/research/`).
- `internal/domain`: AniDB episode coordinates, mapping segments and identification tiers.
- `internal/parse`: a deterministic release-name and path parser with a golden corpus of 346 cases and a fuzz test.
- `internal/mapping`: parsers for Anime-Lists and Animap, a merge with per-edge authority ranks and conflict reporting, and a resolver between AniDB and provider coordinates.
- `internal/fsmeta`: a metadata-only filesystem interface, call counters, a path-namespace map, a mount probe, an in-memory test filesystem, and a source lint that rejects content reads.
- `internal/publish`: a planner and applier for the symlink library with atomic retargeting, a journal, crash recovery and a mass-removal gate.
- Project documentation: README, AGENTS, ROADMAP, CONTRIBUTING, design documents under `docs/`, and ADRs 0001 to 0010.
- Development tooling: `flake.nix` dev shell and a `Makefile` that works without Go on `PATH`.
