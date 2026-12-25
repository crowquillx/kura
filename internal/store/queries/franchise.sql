-- name: SetPresentationMode :exec
UPDATE presentations SET mode = ? WHERE id = ?;

-- name: SetPresentationShowIDMode :exec
UPDATE presentations SET show_id_mode = ? WHERE id = ?;

-- name: SetShowIDModeOfShow :exec
UPDATE presentation_shows SET show_id_mode = ?, updated_at = ? WHERE id = ?;

-- name: SetShowSyntheticIMDb :execrows
-- Written once: a show that has an ID keeps it.
UPDATE presentation_shows SET synthetic_imdb = ?, updated_at = ? WHERE id = ? AND synthetic_imdb = '';

-- name: GetPresentationShowBySyntheticIMDb :one
-- No row for an empty ID. The second condition is the one of the partial
-- index presentation_shows_synthetic_imdb, which is not used without it.
SELECT * FROM presentation_shows WHERE synthetic_imdb = ? AND synthetic_imdb <> '';

-- name: ListSeasonsOfShow :many
SELECT * FROM presentation_seasons WHERE show_id = ? ORDER BY season;

-- name: ListPresentationShows :many
SELECT * FROM presentation_shows WHERE presentation_id = ? ORDER BY id;

-- name: GetPresentationShow :one
SELECT * FROM presentation_shows WHERE id = ? AND presentation_id = ?;

-- name: InsertPresentationShow :one
INSERT INTO presentation_shows (presentation_id, folder_name, title, year, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdatePresentationShow :exec
UPDATE presentation_shows SET folder_name = ?, title = ?, year = ?, updated_at = ? WHERE id = ?;

-- name: DeletePresentationShow :exec
DELETE FROM presentation_shows WHERE id = ?;

-- name: DeleteEmptyPresentationShows :exec
DELETE FROM presentation_shows
WHERE presentation_shows.presentation_id = ? AND NOT EXISTS (SELECT 1 FROM presentation_seasons s WHERE s.show_id = presentation_shows.id);

-- name: ListPresentationSeasons :many
SELECT * FROM presentation_seasons WHERE presentation_id = ? ORDER BY show_id, season;

-- name: GetPresentationSeason :one
SELECT * FROM presentation_seasons WHERE presentation_id = ? AND anime_id = ?;

-- name: InsertPresentationSeason :exec
INSERT INTO presentation_seasons (presentation_id, anime_id, show_id, season, title, manual, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeletePresentationSeason :exec
DELETE FROM presentation_seasons WHERE presentation_id = ? AND anime_id = ?;

-- name: DeletePresentationSeasonsOfShow :exec
DELETE FROM presentation_seasons WHERE show_id = ?;

-- name: SetPresentationSeasonTitle :exec
UPDATE presentation_seasons SET title = ?, updated_at = ? WHERE presentation_id = ? AND anime_id = ?;

-- name: GetAniListMedia :one
SELECT * FROM anilist_media WHERE id = ?;

-- name: ListAniListMedia :many
SELECT * FROM anilist_media WHERE not_found = 0 ORDER BY id;

-- name: ListAniListMediaIn :many
-- The records of some anime; ids is a JSON list.
SELECT * FROM anilist_media WHERE not_found = 0 AND id IN (SELECT value FROM json_each(CAST(sqlc.arg(ids) AS TEXT))) ORDER BY id;

-- name: UpsertAniListMedia :exec
INSERT INTO anilist_media (id, fetched_at, not_found, body) VALUES (?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET fetched_at = excluded.fetched_at, not_found = excluded.not_found, body = excluded.body;

-- name: GetAniZipCache :one
SELECT * FROM anizip_cache WHERE aid = ?;

-- name: ListAniZipCache :many
SELECT * FROM anizip_cache WHERE not_found = 0 ORDER BY aid;

-- name: ListAniZipAIDs :many
SELECT aid FROM anizip_cache WHERE not_found = 0 ORDER BY aid;

-- name: ListAniZipCacheIn :many
-- The replies for some anime; aids is a JSON list.
SELECT * FROM anizip_cache WHERE not_found = 0 AND aid IN (SELECT value FROM json_each(CAST(sqlc.arg(aids) AS TEXT))) ORDER BY aid;

-- name: UpsertAniZipCache :exec
INSERT INTO anizip_cache (aid, fetched_at, not_found, finished, body) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (aid) DO UPDATE SET fetched_at = excluded.fetched_at, not_found = excluded.not_found, finished = excluded.finished, body = excluded.body;

-- name: GetMetadataState :one
SELECT * FROM metadata_state WHERE aid = ?;

-- name: ListMetadataState :many
SELECT * FROM metadata_state ORDER BY aid;

-- name: ListMetadataStateIn :many
-- The state of some anime; aids is a JSON list.
SELECT * FROM metadata_state WHERE aid IN (SELECT value FROM json_each(CAST(sqlc.arg(aids) AS TEXT))) ORDER BY aid;

-- name: UpsertMetadataState :exec
INSERT INTO metadata_state (aid, anilist_ids, link_source, airing, refreshed_at, next_at, content_hash, changed_at, error) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (aid) DO UPDATE SET anilist_ids = excluded.anilist_ids, link_source = excluded.link_source, airing = excluded.airing,
    refreshed_at = excluded.refreshed_at, next_at = excluded.next_at, content_hash = excluded.content_hash,
    changed_at = excluded.changed_at, error = excluded.error;

-- name: GetMetadataImage :one
SELECT * FROM metadata_images WHERE url = ?;

-- name: ListMetadataImages :many
SELECT * FROM metadata_images ORDER BY url;

-- name: ListCachedImageURLsIn :many
-- Which of some URLs are in the image cache; urls is a JSON list.
SELECT url FROM metadata_images WHERE state = 'ok' AND url IN (SELECT value FROM json_each(CAST(sqlc.arg(urls) AS TEXT)));

-- name: ListPendingMetadataImages :many
SELECT * FROM metadata_images WHERE state = 'pending' ORDER BY CASE kind WHEN 'thumb' THEN 1 ELSE 0 END, aid, url LIMIT ?;

-- name: CountPendingMetadataImages :one
SELECT COUNT(*) FROM metadata_images WHERE state = 'pending';

-- name: InsertMetadataImage :exec
INSERT INTO metadata_images (url, aid, kind, state, created_at, updated_at) VALUES (?, ?, ?, 'pending', ?, ?)
ON CONFLICT (url) DO NOTHING;

-- name: SetMetadataImage :exec
UPDATE metadata_images SET state = ?, ext = ?, size = ?, attempts = attempts + 1, error = ?, updated_at = ? WHERE url = ?;

-- name: ListLibraryAIDs :many
-- The anime the library holds a publishable file of. EXISTS stops at the
-- first such file of an anime; a join over asset_episodes read every row
-- of the library to say the same.
SELECT an.anidb_aid
FROM anime an
WHERE an.anidb_aid IS NOT NULL AND EXISTS (
    SELECT 1
    FROM episodes e
    JOIN asset_episodes ae ON ae.episode_id = e.id
    JOIN media_assets a ON a.id = ae.asset_id
    JOIN identifications i ON i.id = ae.identification_id
    WHERE e.anime_id = an.id AND a.state <> 'retired' AND i.current = 1 AND i.status IN ('auto', 'confirmed'))
ORDER BY an.anidb_aid;

-- name: ListPublishableEpisodesOfAID :many
SELECT DISTINCT e.kind, e.number
FROM asset_episodes ae
JOIN media_assets a ON a.id = ae.asset_id
JOIN identifications i ON i.id = ae.identification_id
JOIN episodes e ON e.id = ae.episode_id
JOIN anime an ON an.id = e.anime_id
WHERE a.state <> 'retired' AND i.current = 1 AND i.status IN ('auto', 'confirmed') AND an.anidb_aid = ?
ORDER BY e.kind, e.number;

-- name: SetPresentationSeasonOrder :exec
UPDATE presentations SET season_order = ? WHERE id = ?;

-- name: SetShowSeasonOrder :exec
UPDATE presentation_shows SET season_order = ?, updated_at = ? WHERE id = ?;

-- name: MarkShowReordered :exec
UPDATE presentation_shows SET reordered_at = ?, updated_at = ? WHERE id = ?;

-- name: MoveSeasonsOfShowAside :exec
-- The first half of a renumber in place: every season of the show gets a
-- number above any real one, so that the second half never meets the
-- UNIQUE (show_id, season) of a row not yet moved.
UPDATE presentation_seasons SET season = season + 100000 WHERE show_id = ?;

-- name: SetPresentationSeasonNumber :exec
UPDATE presentation_seasons SET season = ?, updated_at = ? WHERE presentation_id = ? AND anime_id = ?;

-- name: GetTMDBSeries :one
SELECT * FROM tmdb_series WHERE id = ?;

-- name: ListTMDBSeries :many
SELECT * FROM tmdb_series WHERE not_found = 0 ORDER BY id;

-- name: ListTMDBSeriesIn :many
-- Some series; ids is a JSON list.
SELECT * FROM tmdb_series WHERE not_found = 0 AND id IN (SELECT value FROM json_each(CAST(sqlc.arg(ids) AS TEXT))) ORDER BY id;

-- name: UpsertTMDBSeries :exec
INSERT INTO tmdb_series (id, fetched_at, not_found, body) VALUES (?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET fetched_at = excluded.fetched_at, not_found = excluded.not_found, body = excluded.body;

-- name: DeleteTMDBSeriesBefore :execrows
DELETE FROM tmdb_series WHERE fetched_at < ?;
