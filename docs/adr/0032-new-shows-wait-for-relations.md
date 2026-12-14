# 0032. A new show waits for its anime's relations

Date: 2026-12-07. Status: Accepted. Amends [0015](0015-franchise-presentation-and-frozen-names.md) and [0026](0026-season-order-follows-release-date.md) in one point each: a publish may leave an anime unpublished for a while, and the Shows page proposes moving a season.

## Context

In mode `franchise` an anime goes into the show of its franchise, and the franchise comes from AniDB's and AniList's relations (`internal/app/franchise.go`). A stored show is never moved by a plan (0015, 0026), so the first publish of an anime decides its show for good unless a person moves it.

An acquisition's import publishes at once, but a metadata refresh for an anime nobody requested waits for the scheduled run. On the owner's installation the Yu Yu Hakusho film (AniDB 753) was published on 2026-12-06 before its relations were read. It had no group, became a show of its own, and stayed one after the refresh tied it to the TV series. It was moved by hand into the series' show as its season 2. Nothing in the interface had said it was in the wrong show.

## Decision

1. In mode `franchise`, a plan does not start a new show for a group whose anime are all *pending*, and does not publish them. It lists them in `Report.Deferred` (`deferred_new_shows`). An anime that joins a stored show is placed as before, and so is a group with one anime that is not pending.
2. An anime is pending when no source has read its relations yet and it arrived less than `publish.new_show_wait_minutes` ago (default 60, 0 to 1440; 0 never waits). Its relations count as read once it has a `metadata_state` row (AniList or ani.zip may be asked), or, when neither may be asked, an `anidb_anime` row with AniDB's HTTP API configured. With no source at all nothing is pending.
3. A publish that defers anime emits `publish.new_show_deferred`, queues a metadata refresh of them that ends with a publish of the presentation, and queues a publish at the end of the wait. After the wait the anime is published as before, whatever the sources said.
4. The Shows page flags a stored season in a show that does not hold the first-released anime of its franchise, when it was not placed by a person (`SeasonView.franchise_show_id`, `franchise_show`), and offers "Move to <show>…", the existing place dialog preset to that show. Nothing moves without that action.

## Consequences

- A new franchise appears in the library up to `publish.new_show_wait_minutes` later when its metadata is slow, normally only as long as one metadata refresh.
- A film, OVA or sequel that arrives before its relations are read joins its franchise's show as a season, instead of starting a show that only a person can merge.
- A show published before this change, or one whose relations changed after the wait, is flagged and needs one action.
- When every source keeps failing for an anime, a refresh writes its `metadata_state` row anyway, so the anime stops waiting. When the refresh itself fails (the database, not a source), the refresh and the publish can follow each other until the wait ends.
