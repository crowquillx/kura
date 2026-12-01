# 0010. Decypharr integration: one category, own reference counting

Date: 2026-11-30. Status: Accepted. Implementation is Phase 3.

## Context

Decypharr emulates qBittorrent and SABnzbd so that existing managers can drive it. From its source at `v2.7.2` (`research/acquisition-and-storage.md`, sections 1 to 5):

- A category is mandatory and selects routing. There is no cache check over HTTP: the synchronous response to an add is the verdict, with a typed error for "not cached".
- Its queue and library are keyed by info hash alone. Two categories cannot each hold the same hash, and deleting an entry removes it for every user. Nothing counts references.
- It builds its own symlink folder per entry, pointing at `<mount>/__all__/<folder>/<basename>`.
- `rmdir` and `unlink` inside the mount delete the content at the provider.
- Its manifest has basenames only and is filtered by extension and size.

The reference deployment works around the missing cache check with separate categories for cached and uncached adds.

## Decision

- Kura talks to Decypharr through its qBittorrent-compatible API for torrents and its SABnzbd-compatible API for usenet, with **one fixed Kura category**.
- **Adding is the cache check.** The adapter maps the response to typed results: accepted, not cached, blocked, invalid, provider error.
- Kura reads Decypharr's symlinks with `readlink` to learn each target, verifies the target by `Lstat` and size, and **publishes its own links**. It does not use Decypharr's link tree as the library.
- **Kura keeps reference counts itself.** Backend content is removed, through the backend's API, only when no Kura library item references it.
- Kura never calls `rmdir` or `unlink` inside the mount, and never calls the content-streaming routes.
- Prowlarr is queried through its JSON `/api/v1/search`, which carries the info hash and magnet, plus per-indexer Torznab and Newznab.
- The adapter is one of several behind two narrow interfaces: a job-level backend and a filesystem-level mount, with capabilities as data.

Related decisions for the same phases: SeaDex (now at `seadex.moe`) as a release-preference source keyed through AniList IDs; an anime-native quality model with typed attributes carrying provenance (`confirmed`, `declared`, `parsed`, `inferred`), typed hard rejections and stored score contributions; TRaSH anime group tiers (MIT) as default tier data.

## Consequences

- No second category and no shim are needed to tell cached from uncached.
- A cache probe has a side effect: on a miss Decypharr has already added and removed the torrent at the provider, at a cost of a few provider calls.
- Kura must deduplicate before submitting. Decypharr's duplicate check covers its queue only, and it does not deduplicate NZBs at all.
- Reference counting is Kura's responsibility and must be crash-safe and tested with shared references.
- Kura depends on details of one Decypharr version. The adapter checks the version, and contract tests pin the behaviour it relies on.
- Recommended Decypharr settings (`folder_naming: infohash`, `skip_multi_season: true`, `use_auth` on) become part of the setup guide.
- File selection inside a torrent is not available through this API.
