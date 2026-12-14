# 0013. A cache miss is a state; an "uncached" backend instance replaces the second download client

Date: 2026-11-30. Status: Accepted. Implemented in `internal/acquire`.

## Context

Decypharr has no cache check over HTTP. The add is the check: it answers 404 with code `torrent_not_cached` when the debrid cache does not hold the torrent and the entry's `download_uncached` is off (`research/acquisition-and-storage.md`, sections 1 and 2). `download_uncached` cannot be set per request on the qBittorrent route; it comes from the Arr entry of the category or from the debrid's own setting.

The reference deployment works around this with two download clients per Arr: one category that only takes cached torrents and one that downloads. The manager learns "not cached" as a failed download and falls through to the second client by priority.

ADR 0010 decided one fixed Kura category and "adding is the cache check". It did not say what follows a miss.

## Decision

- A 404 `torrent_not_cached` is the acquisition state **`not_cached`**, with its own history row. It is not a failure.
- An acquisition carries an **ordered list of candidate releases**: the one the optimiser chose and the other accepted releases that cover the same episodes. After a miss the engine moves to the next candidate. The missed release goes on the blocklist with an expiry (`acquire.not_cached_block_hours`, default 6), so the next plans leave it out for a while.
- A backend instance has a flag **`uncached`**. Such an instance is configured, at the backend, to download what the cache does not hold. Kura never sends a release to it first.
- The profile's **`uncached` policy** decides whether it is used at all: `never` (default); `fallback`, when every candidate missed the cache, the best one is sent to the uncached instance; `prefer_best`, at the first miss the release that missed is sent there.
- Still one category per instance. No second category, no shim, no priority trick.
- Kura **does not forget the backend job after import**. ADR 0010 said Kura reads the symlinks "then removes the queue entry". The queue entry is kept: it is how a restart finds the job again, and re-adding a hash whose queue entry is gone submits it to the provider a second time. This supersedes that sentence of ADR 0010; nothing else of it changes.
- Removal at the backend is **off by default** (`acquire.remove_replaced`), applies only to `managed` acquisitions that nothing references, is always the backend's API, and is written to an append-only audit table before and after the call.

## Consequences

- A cache probe has the side effect the research describes: on a miss Decypharr has added and removed the torrent at the provider.
- The operator needs a second Decypharr instance, or a second debrid configuration, for uncached downloads. One instance cannot serve both, because the setting is not per request.
- With the default policy an anime whose releases are all uncached is not acquired, and its acquisition ends `failed` with cause `every_candidate_missed_the_cache`.
- Queue entries accumulate at the backend, one per live acquisition.
- Nothing was validated against a live Decypharr. The status codes and the error code are from its source at `v2.7.2`.
