-- name: ListReferenceEntries :many
SELECT e.id, e.storage_root_id, e.anidb_aid, e.show_folder, e.season_folder, e.first_seen_at, r.name AS root_name
FROM reference_entries e JOIN storage_roots r ON r.id = e.storage_root_id
ORDER BY r.name, e.show_folder, e.season_folder, e.anidb_aid;

-- name: ListReferenceEntriesOfRoot :many
SELECT * FROM reference_entries WHERE storage_root_id = ? ORDER BY show_folder, season_folder, anidb_aid;

-- name: InsertReferenceEntry :exec
INSERT INTO reference_entries (storage_root_id, anidb_aid, show_folder, season_folder, first_seen_at) VALUES (?, ?, ?, ?, ?);

-- name: DeleteReferenceEntry :exec
DELETE FROM reference_entries WHERE id = ?;

-- name: CountReferenceEntriesOfRoot :one
SELECT COUNT(*) FROM reference_entries WHERE storage_root_id = ?;

-- name: ListLibraryAnime :many
-- The anime the library holds: an AniDB anime with at least one episode
-- that a file which is not retired is identified as.
SELECT a.id, a.anidb_aid, a.main_title, COUNT(DISTINCT ae.asset_id) AS assets
FROM anime a
JOIN episodes ep ON ep.anime_id = a.id
JOIN asset_episodes ae ON ae.episode_id = ep.id
JOIN media_assets m ON m.id = ae.asset_id AND m.state <> 'retired'
WHERE a.anidb_aid IS NOT NULL
GROUP BY a.id ORDER BY a.id;

-- name: CountLibraryAssets :many
-- The files ListLibraryAnime counts, for the named anime only. An anime
-- without one has no row.
SELECT a.id, COUNT(DISTINCT ae.asset_id) AS assets
FROM anime a
JOIN episodes ep ON ep.anime_id = a.id
JOIN asset_episodes ae ON ae.episode_id = ep.id
JOIN media_assets m ON m.id = ae.asset_id AND m.state <> 'retired'
WHERE a.anidb_aid IS NOT NULL AND a.id IN (sqlc.slice('anime_ids'))
GROUP BY a.id;

-- name: ListOwnershipConflicts :many
SELECT c.anime_id, c.anidb_aid, c.storage_root_id, c.show_folder, c.season_folder, c.via_aid, c.relation, c.detected_at,
       r.name AS root_name, a.main_title
FROM ownership_conflicts c JOIN storage_roots r ON r.id = c.storage_root_id JOIN anime a ON a.id = c.anime_id
ORDER BY a.main_title, c.anime_id;

-- name: UpsertOwnershipConflict :exec
INSERT INTO ownership_conflicts (anime_id, anidb_aid, storage_root_id, show_folder, season_folder, via_aid, relation, detected_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (anime_id) DO UPDATE SET anidb_aid = excluded.anidb_aid, storage_root_id = excluded.storage_root_id, show_folder = excluded.show_folder,
    season_folder = excluded.season_folder, via_aid = excluded.via_aid, relation = excluded.relation;

-- name: DeleteOwnershipConflict :exec
DELETE FROM ownership_conflicts WHERE anime_id = ?;

-- name: CountOwnershipConflicts :one
SELECT COUNT(*) FROM ownership_conflicts;
