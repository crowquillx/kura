# 0029. TMDB supplies season posters, with the operator's own key

Date: 2026-12-05. Status: Accepted. Adds a source to [0023](0023-anizip-first-anidb-gap-filler.md); keeps the show ID rules of [0022](0022-show-id-modes.md) and invariant 6 as they are.

## Context

In Silo, a show's season folders and its Season 00 showed the same image as the show. That is what Kura publishes. In mode `franchise`, `Season NN/poster.<ext>` is the poster of the AniDB anime placed in that season, and `Season 00/poster.<ext>` is the show's own poster (`internal/library/franchise.go`). A show made of one AniDB anime, which is common, therefore shows one image three times. Kura's sources have no other art to offer. ani.zip relays TheTVDB's show-level images; AniList has a cover and a banner; AniDB has one picture per anime. None of them has a poster per season or for the specials.

TMDB has both. Its series record (`GET /3/tv/{series_id}`) lists every season with a `poster_path`, season 0 ("Specials") included, in one reply (`research.md`, "TMDB"). Kura already knows where each AniDB anime sits there: Anime-Lists gives `tmdbtv` and `tmdbseason` per anime, and the mapping index holds the segments (`mapping.Index.TMDBSeason`). `image.tmdb.org` has been on the image allow-list since the image cache was written.

What stands against it:

- TMDB needs an API key, and its terms forbid commercial use without an agreement, ask for attribution, and allow no cache of its data for longer than six months.
- TMDB groups episodes into seasons its own way. Where it puts two AniDB anime (two cours, or a sequel) into one season, that season's poster belongs to neither of them alone.
- A TMDB ID in an NFO makes Silo merge shows across libraries (ADR 0022). Posters carry no ID.

## Decision

1. **TMDB supplies season posters and nothing else.** No title, description, date or ID is read from it. `internal/tmdb` sends one kind of request, `GET /3/tv/{series_id}`, and is the only package that talks to TMDB.
2. **The operator's own key, off without one.** Kura ships no TMDB key. The key (a v3 API key, sent as `api_key`, or a v4 read access token, sent as a bearer token; TMDB documents both as equivalent) is stored sealed under the key file like every other secret (`tmdb.api_key`, `PUT /settings/tmdb`), and never returned, logged or put into an event. TMDB is asked only while a key is stored, `enabled` is on, and `metadata.images` is on. A key that starts to apply queues a metadata refresh of the library, so the posters do not wait for each anime's monthly refresh; the other sources answer it from their caches.
3. **Which poster.** For an AniDB anime, Kura takes the TMDB season that holds its first regular episode in TMDB's aired order. That season's poster becomes the anime's season poster only when no regular episode of another AniDB anime is placed in the same TMDB season, and only when the first episode is placed in one season and not season 0. The specials poster is season 0's poster of the same series. Both are optional: without them everything is as before.
4. **Where it goes.** Mode `franchise`: `Season NN/poster.<ext>` is the anime's TMDB season poster, else its own poster as before; `Season 00/poster.<ext>` is TMDB's specials poster of the show's first member, else the show's poster as before. Mode `anidb`: `Season 01` and `Season 00` get a poster only from TMDB; without one Silo shows the show's poster as before. The show's own poster, backdrop, banner and logo are not affected.
5. **Politeness and retention.** A series reply is used for 30 days, never fetched twice within 12 hours, and a series TMDB does not know is remembered as long. Four requests a second at most (TMDB's documented ceiling is about forty); one retry after a `429` or `5xx`. A refused key (`401`) is not cached and does not count as a failed metadata refresh. The stored replies (`tmdb_series`, migration `0024`) are deleted by the prune job once they are 180 days old. Images are `w780` JPEG or PNG files on `image.tmdb.org`, through the existing image cache and its rules; a path in a reply is used only if it is one segment ending in `.jpg`, `.jpeg` or `.png`.
6. **Attribution.** The settings page says "This product uses the TMDB API but is not endorsed or certified by TMDB." So do this record and `docs/deployment.md`.

## Consequences

- With a key, a show's seasons and specials get their own posters where TMDB has them. A season TMDB shares between AniDB anime keeps the anime's own poster, and so does every season of a franchise whose members the datasets do not place at TMDB.
- A new outbound host, `api.themoviedb.org`, which learns the TMDB series IDs of the library's anime, tied to the installation's address and the operator's key.
- TMDB's terms make the feature non-commercial. Kura is self-hosted and non-commercial; an operator who runs it otherwise needs their own agreement with TMDB.
- Images are kept in the image cache as long as the library uses them. The six-month rule is applied to the stored replies; whether it also covers a downloaded poster that is still shown was not settled, and the cache is not pruned for it.
- The client is tested against a fake written from TMDB's published API reference. **It was never run against TMDB.** Whether a real reply for an anime series has the season posters this assumes was not checked.
