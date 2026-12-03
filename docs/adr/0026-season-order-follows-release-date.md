# 0026. A franchise show's seasons follow release date

Date: 2026-12-03. Status: Accepted. Amends [0015](0015-franchise-presentation-and-frozen-names.md) in one point: season numbers are no longer assigned once by default. Show folders and file-name titles stay assigned once.

## Context

The owner, on the published library in Silo: "we aren't ordering by year. We should be able to re-order in Kura and have that transfer to Silo, but everything should be ordered by release date by default."

Silo orders the seasons of a series by season number and by nothing else (`internal/catalog/season_repo.go`, `ListBySeries`, `ORDER BY season_number`, read from source at commit `cf67b46d5`; [silo-integration.md](../silo-integration.md#season-order-and-dates)). A season's premiere date is stored and never used for order. So the only way to put a franchise's seasons in order of release in Silo is to give them season numbers in that order, which moves their links.

ADR 0015 assigned a season number once. Two things then leave a show out of order with nothing to fix it but a person:

- A member that aired earlier arrives later (the library acquires the first series after the second). It was appended and the show was reported `out_of_order`.
- The dates arrive after the first publish. The order of first airing reads the start date; an anime without one sorted last, then by AniDB ID. A show published before its metadata was fetched was therefore in AniDB ID order, and the dates that arrived later changed nothing.

Both were visible in the owner's library as seasons out of order.

## Decision

- **The order of release.** A franchise's members are ordered by their best known start date (`library.ReleaseDate`): the merged start date, which follows `metadata.source_order` (ADR 0023); when that is only a year or a year and month, or missing, the air date of the anime's earliest regular episode refines or replaces it (a film's one episode is its release date); then the dataset year. Then AniDB ID, then row ID.
- **A presentation's season order** is `release` (the default, also for every existing presentation) or `frozen` (ADR 0015 unchanged: only the explicit renumber moves a season).
- **A show's season order** is `release` (the default) or `manual`.
- **Automatic renumber.** When a plan finds a stored show in mode `release`, in a presentation in mode `release`, whose season numbers are not in the order of release (a new earlier member, or start dates that arrived or changed), it numbers the show's seasons 1 to n in that order, as the explicit renumber does: the links move with one rename each, the `Season 00` numbers of each moved member follow it, and a season whose anime no longer exists gets a number after the others. The new numbers are stored before the plan is applied, in the same transaction as the plan's new shows and seasons, and the publisher journals the moves like any other. Each renumbered show gets an event `presentation.seasons_reordered` and its folder is reported to the media server.
- **Only when healthy.** A show is not renumbered while any of its links points at a storage root whose probe is not healthy (or an asset in state `mount_unavailable`): the publisher holds back the operations of such a link, and the show would be half moved. The plan reports it under `order_held` and `out_of_order_seasons`, and the next plan after the mount recovers renumbers it.
- **Manual order.** `PUT /presentations/{id}/shows/{show_id}/season-order` with `anime_ids` (every season of the show, in the order wanted) numbers the seasons 1 to n in that order and sets the show to `manual`. No plan changes a manual order, and it is not reported as out of order. A placement that gives a season number (`PUT …/seasons/{anime_id}` with `season`) also sets its show to `manual`; otherwise the next plan would undo it. `DELETE …/season-order`, `{"mode": "release"}` and the old `POST …/renumber` return a show to `release` and renumber it. Each has a dry run that shows the moves.
- **What stays frozen.** The show folder, the show's stored title and year, and the title in each member's file names. A plan still only reports a title that changed (`title_changes`); renaming stays an explicit action.

## Consequences

- A show is in order of release in Silo without anyone acting, as soon as any source knows the dates.
- **A path now moves by itself.** A season that is renumbered automatically moves every link of it, and what Silo does with an item, its episode rows and its watch state when the paths of one season move **has not been tested** against a running Silo (see [silo-integration.md](../silo-integration.md)). ADR 0015 kept this cost behind an explicit action; this ADR makes it the default because the owner asked for the order over the stability. An operator who prefers the old rule sets the presentation's season order to `frozen`, or a show's to `manual`.
- A metadata refresh never moves a link itself: it rewrites sidecars for the layout as stored, and when the new dates put a show out of release order it queues a publish (with `publish.auto` on) that renumbers it. With `publish.auto` off the renumber waits for the next publish a person runs; the plan preview shows it.
- Renumbering happens when the dates say so, and dates can change: a source that corrects a start date can reorder a show again. Each time is an event, and the show's `reordered_at` records the last one.
- The invariant "a plan never changes a stored season number" (AGENTS.md, invariant 6 and the Never list) becomes "a plan changes a stored season number only to put a show in mode `release` into the order of release, and only while every mount its links point at is healthy".
- Stored season numbers a person set before this ADR by placement are not marked manual (the `manual` flag of a season row also marks a move between shows, which says nothing about order). The first publish after the upgrade puts such a show into release order; the person sets the manual order again.
- One more column on each of `presentations` and `presentation_shows`, and one for `reordered_at` (migration `0020`).
