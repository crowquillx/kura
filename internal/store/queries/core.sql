-- name: GetSetting :one
SELECT value FROM settings WHERE key = ?;

-- name: UpsertSetting :exec
INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;

-- name: InsertDatasetImport :one
INSERT INTO dataset_imports (source, upstream_ref, etag, sha256, size, fetched_at, row_counts, status, reject_reason)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetActiveDatasetImport :one
SELECT * FROM dataset_imports WHERE source = ? AND status = 'active';

-- name: ListDatasetImports :many
SELECT * FROM dataset_imports ORDER BY source, id;

-- name: ListActiveDatasetImports :many
SELECT * FROM dataset_imports WHERE status = 'active' ORDER BY source;

-- name: SupersedeActiveDatasetImport :exec
UPDATE dataset_imports SET status = 'superseded' WHERE source = ? AND status = 'active';

-- name: ActivateDatasetImport :exec
UPDATE dataset_imports SET status = 'active', activated_at = ?, row_counts = ? WHERE id = ? AND status = 'staged';

-- name: RejectDatasetImport :exec
UPDATE dataset_imports SET status = 'rejected', reject_reason = ?, row_counts = ? WHERE id = ? AND status = 'staged';

-- name: TouchDatasetImport :exec
UPDATE dataset_imports SET etag = ?, fetched_at = ? WHERE id = ?;

-- name: ListMappingOverrides :many
SELECT * FROM mapping_overrides WHERE enabled = 1 ORDER BY id;

-- name: InsertMappingOverride :one
INSERT INTO mapping_overrides (action, anidb_aid, kind, src_start, src_end, provider, segments, reason, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: InsertAnime :one
INSERT INTO anime (anidb_aid, provisional, type, main_title, year, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListAnime :many
SELECT * FROM anime ORDER BY id;

-- name: SetAnimeFolderName :execrows
UPDATE anime SET folder_name = ?, updated_at = ? WHERE id = ? AND folder_name IS NULL;

-- name: InsertAnimeTitle :exec
INSERT INTO anime_titles (anime_id, lang, type, value) VALUES (?, ?, ?, ?)
ON CONFLICT DO NOTHING;

-- name: ListAnimeTitles :many
SELECT * FROM anime_titles ORDER BY anime_id, id;

-- name: InsertAnimeLink :exec
INSERT INTO anime_links (anime_id, provider, obj_kind, external_id, source) VALUES (?, ?, ?, ?, ?)
ON CONFLICT DO NOTHING;

-- name: InsertEpisode :one
INSERT INTO episodes (anime_id, kind, number, anidb_eid) VALUES (?, ?, ?, ?)
RETURNING id;

-- name: GetEpisodeID :one
SELECT id FROM episodes WHERE anime_id = ? AND kind = ? AND number = ?;

-- name: ListEpisodes :many
SELECT id, anime_id, kind, number, anidb_eid FROM episodes ORDER BY id;

-- name: InsertStorageRoot :one
INSERT INTO storage_roots (name, kind, path, media_path, managed, sentinel, allow_same_device, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateStorageRoot :exec
UPDATE storage_roots SET path = ?, media_path = ?, sentinel = ?, allow_same_device = ? WHERE id = ?;

-- name: GetStorageRootByName :one
SELECT * FROM storage_roots WHERE name = ?;

-- name: ListStorageRoots :many
SELECT * FROM storage_roots ORDER BY id;

-- name: SetStorageRootScanned :exec
UPDATE storage_roots SET last_scan_at = ? WHERE id = ?;

-- name: InsertAsset :one
INSERT INTO media_assets (storage_root_id, rel_path, size, mtime, state, first_seen_at, last_seen_at, missing_since, release, resolution, release_version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateAssetObserved :exec
UPDATE media_assets SET size = ?, mtime = ?, state = ?, missing_since = ?, unreferenced = ?, last_seen_at = ? WHERE id = ?;

-- name: ListAssets :many
SELECT id, storage_root_id, rel_path, size, mtime, state, missing_since, ident_hints, acquisition_id, unreferenced FROM media_assets ORDER BY id;

-- name: GetAsset :one
SELECT * FROM media_assets WHERE id = ?;

-- name: InsertAssetSource :one
INSERT INTO asset_sources (asset_id, storage_root_id, link_path, link_target, parsed, present, first_seen_at, last_seen_at)
VALUES (?, ?, ?, ?, ?, 1, ?, ?)
RETURNING id;

-- name: UpdateAssetSource :exec
UPDATE asset_sources SET asset_id = ?, link_target = ?, parsed = ?, present = ?, last_seen_at = ? WHERE id = ?;

-- name: ListAssetSources :many
SELECT id, asset_id, storage_root_id, link_path, link_target, present FROM asset_sources ORDER BY id;

-- name: InsertIdentification :one
INSERT INTO identifications (asset_id, status, tier, confidence, manual, reason, summary, result_hash, created_at, decided_at, origins)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListCurrentIdentifications :many
SELECT id, asset_id, status, tier, confidence, manual, reason, result_hash FROM identifications WHERE current = 1 ORDER BY asset_id;

-- name: GetCurrentIdentification :one
SELECT * FROM identifications WHERE asset_id = ? AND current = 1;

-- name: RetireIdentification :exec
UPDATE identifications SET current = 0 WHERE id = ?;

-- name: SetIdentificationSuperseded :exec
UPDATE identifications SET superseded_by = ? WHERE id = ?;

-- name: InsertEvidence :exec
INSERT INTO identification_evidence (identification_id, kind, provenance, verdict, weight, detail, candidates)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: ListEvidence :many
SELECT * FROM identification_evidence WHERE identification_id = ? ORDER BY id;

-- name: DeleteAssetEpisodes :exec
DELETE FROM asset_episodes WHERE asset_id = ?;

-- name: InsertAssetEpisode :exec
INSERT INTO asset_episodes (asset_id, episode_id, identification_id, percent_start, percent_end) VALUES (?, ?, ?, ?, ?);

-- name: ListAssetEpisodes :many
SELECT ae.asset_id, ae.episode_id, ae.identification_id, ae.percent_start, ae.percent_end, e.anime_id, e.kind, e.number
FROM asset_episodes ae JOIN episodes e ON e.id = ae.episode_id
ORDER BY ae.asset_id, e.anime_id, e.kind, e.number;

-- name: ListMatchRules :many
SELECT * FROM match_rules WHERE enabled = 1 ORDER BY id;

-- name: UpsertMatchRule :exec
INSERT INTO match_rules (scope_kind, scope_value, action, anidb_aid, episode_offset, note, created_at, season)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (scope_kind, scope_value, action, season) DO UPDATE
SET anidb_aid = excluded.anidb_aid, episode_offset = excluded.episode_offset, note = excluded.note, enabled = 1;

-- name: ListReview :many
SELECT i.id, i.asset_id, i.reason, i.summary, i.confidence, i.tier, a.rel_path, a.state, r.name AS root_name
FROM identifications i
JOIN media_assets a ON a.id = i.asset_id
JOIN storage_roots r ON r.id = a.storage_root_id
WHERE i.current = 1 AND i.status = 'review'
ORDER BY i.reason, a.rel_path;

-- name: ListPublishable :many
SELECT a.id AS asset_id, a.storage_root_id, a.rel_path, a.size, a.state, a.missing_since, a.resolution, a.release_version,
       a.quality_score, a.unreferenced, i.manual, e.anime_id, e.kind, e.number
FROM asset_episodes ae
JOIN media_assets a ON a.id = ae.asset_id
JOIN identifications i ON i.id = ae.identification_id
JOIN episodes e ON e.id = ae.episode_id
WHERE a.state <> 'retired' AND i.current = 1 AND i.status IN ('auto', 'confirmed')
ORDER BY e.anime_id, a.id, e.kind, e.number;

-- name: MaxEpisodeNumbers :many
SELECT anime_id, kind, CAST(MAX(number) AS INTEGER) AS max_number FROM episodes GROUP BY anime_id, kind;

-- name: InsertEvent :exec
INSERT INTO events (ts, kind, payload) VALUES (?, ?, ?);

-- name: CountEvents :one
SELECT COUNT(*) FROM events;

-- name: ListEventsAfter :many
SELECT * FROM events WHERE id > ? ORDER BY id LIMIT ?;

-- name: InsertIOCounters :exec
INSERT INTO io_counters (storage_root_id, job_id, taken_at, readdir_calls, lstat_calls, stat_calls, readlink_calls, errors, not_exist, timeouts, latency_ns, content_opens, content_bytes_read)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: SumIOCounters :many
SELECT r.name AS root_name,
       CAST(COALESCE(SUM(c.snapshots), 0) AS INTEGER) AS snapshots,
       CAST(COALESCE(SUM(c.readdir_calls), 0) AS INTEGER) AS readdir_calls,
       CAST(COALESCE(SUM(c.lstat_calls), 0) AS INTEGER) AS lstat_calls,
       CAST(COALESCE(SUM(c.stat_calls), 0) AS INTEGER) AS stat_calls,
       CAST(COALESCE(SUM(c.readlink_calls), 0) AS INTEGER) AS readlink_calls,
       CAST(COALESCE(SUM(c.errors), 0) AS INTEGER) AS errors,
       CAST(COALESCE(SUM(c.not_exist), 0) AS INTEGER) AS not_exist,
       CAST(COALESCE(SUM(c.timeouts), 0) AS INTEGER) AS timeouts,
       CAST(COALESCE(SUM(c.latency_ns), 0) AS INTEGER) AS latency_ns,
       CAST(COALESCE(SUM(c.content_opens), 0) AS INTEGER) AS content_opens,
       CAST(COALESCE(SUM(c.content_bytes_read), 0) AS INTEGER) AS content_bytes_read
FROM storage_roots r LEFT JOIN io_counters c ON c.storage_root_id = r.id
GROUP BY r.id ORDER BY r.id;

-- name: MaxIOCounterID :one
SELECT CAST(COALESCE(MAX(id), 0) AS INTEGER) AS id FROM io_counters;

-- name: FoldIOCounters :execrows
-- One row per storage root that holds the sums of its rows no job refers to
-- any more, taken before a cutoff. A root with a single such row is left as
-- it is, so a repeated fold writes nothing.
INSERT INTO io_counters (storage_root_id, job_id, taken_at, readdir_calls, lstat_calls, stat_calls, readlink_calls, errors, not_exist, timeouts, latency_ns, content_opens, content_bytes_read, snapshots)
SELECT c.storage_root_id, NULL, MAX(c.taken_at), SUM(c.readdir_calls), SUM(c.lstat_calls), SUM(c.stat_calls), SUM(c.readlink_calls),
       SUM(c.errors), SUM(c.not_exist), SUM(c.timeouts), SUM(c.latency_ns), SUM(c.content_opens), SUM(c.content_bytes_read), SUM(c.snapshots)
FROM io_counters c
WHERE c.job_id IS NULL AND c.taken_at < sqlc.arg(before) AND c.id <= sqlc.arg(max_id)
GROUP BY c.storage_root_id HAVING COUNT(*) > 1;

-- name: DeleteFoldedIOCounters :execrows
-- The rows FoldIOCounters summed: those of the roots that got a new row
-- above max_id.
DELETE FROM io_counters
WHERE io_counters.job_id IS NULL AND io_counters.taken_at < sqlc.arg(before) AND io_counters.id <= sqlc.arg(max_id)
  AND io_counters.storage_root_id IN (SELECT f.storage_root_id FROM io_counters f WHERE f.id > sqlc.arg(max_id));

-- name: CountAnime :one
SELECT COUNT(*) FROM anime;

-- name: CountEpisodes :one
SELECT COUNT(*) FROM episodes;

-- name: CountUnreferencedAssets :one
SELECT COUNT(*) FROM media_assets WHERE unreferenced = 1 AND state = 'available';

-- name: CountAssetsByState :many
SELECT state, COUNT(*) AS n FROM media_assets GROUP BY state ORDER BY state;

-- name: CountIdentificationsByStatusTier :many
-- The inner groups follow the index identifications_status, so SQLite counts
-- them as it reads it, and sorts only the few rows they give.
SELECT status, tier, CAST(SUM(n) AS INTEGER) AS n
FROM (SELECT status, reason, tier, COUNT(*) AS n FROM identifications WHERE current = 1 GROUP BY status, reason, tier)
GROUP BY status, tier ORDER BY status, tier;

-- name: CountReviewReasons :many
SELECT reason, COUNT(*) AS n FROM identifications WHERE current = 1 AND status = 'review' GROUP BY reason ORDER BY n DESC, reason;

-- name: CountAssetSources :one
SELECT COUNT(*) FROM asset_sources WHERE present = 1;

-- name: GetStorageRoot :one
SELECT * FROM storage_roots WHERE id = ?;

-- name: UpdateStorageRootFull :exec
UPDATE storage_roots SET name = ?, path = ?, media_path = ?, sentinel = ?, allow_same_device = ? WHERE id = ?;

-- name: DeleteStorageRoot :execrows
DELETE FROM storage_roots WHERE id = ?;

-- name: CountAssetsInRoot :one
SELECT (SELECT COUNT(*) FROM media_assets m WHERE m.storage_root_id = sqlc.arg(id))
     + (SELECT COUNT(*) FROM asset_sources s WHERE s.storage_root_id = sqlc.arg(id))
     + (SELECT COUNT(*) FROM io_counters c WHERE c.storage_root_id = sqlc.arg(id)) AS n;

-- name: ListAllMappingOverrides :many
SELECT * FROM mapping_overrides ORDER BY id;

-- name: DeleteMappingOverride :execrows
DELETE FROM mapping_overrides WHERE id = ?;

-- name: GetIdentification :one
SELECT * FROM identifications WHERE id = ?;

-- name: SetAssetEpisodePercent :exec
UPDATE asset_episodes SET percent_start = ?, percent_end = ? WHERE asset_id = ? AND episode_id = ?;

-- name: ListAssetSourcesFull :many
SELECT * FROM asset_sources WHERE asset_id = ? ORDER BY id;

-- name: ListAssetsInRoot :many
SELECT id, rel_path, state FROM media_assets WHERE storage_root_id = ? ORDER BY rel_path;

-- name: DeleteSetting :exec
DELETE FROM settings WHERE key = ?;

-- name: MaxEventID :one
SELECT CAST(COALESCE(MAX(id), 0) AS INTEGER) FROM events;

-- name: ListAssetsUnder :many
-- The assets that are not retired whose path lies in a range: "dir/" to
-- "dir0" is everything below dir, because "0" follows "/".
SELECT id, rel_path, size, state, ident_hints FROM media_assets
WHERE storage_root_id = sqlc.arg(storage_root_id) AND rel_path > sqlc.arg(after) AND rel_path < sqlc.arg(before) AND state <> 'retired'
ORDER BY id;

-- name: ListPresentLinksUnder :many
-- The present library links of the assets in such a range. CROSS JOIN keeps
-- the range as the outer loop.
SELECT s.asset_id, s.link_path
FROM media_assets a CROSS JOIN asset_sources s ON s.asset_id = a.id
WHERE a.storage_root_id = sqlc.arg(storage_root_id) AND a.rel_path > sqlc.arg(after) AND a.rel_path < sqlc.arg(before) AND s.present = 1
ORDER BY s.id;

-- name: ListAssetSourcesOfAsset :many
SELECT id, link_path, present FROM asset_sources WHERE asset_id = ? ORDER BY id;

-- name: ListOpenSourceFindingsOfAsset :many
SELECT * FROM asset_source_findings WHERE asset_id = ? AND resolved_at IS NULL ORDER BY id;

-- name: ListOpenSourceFindings :many
SELECT * FROM asset_source_findings WHERE resolved_at IS NULL ORDER BY id;

-- name: InsertSourceFinding :one
INSERT INTO asset_source_findings (asset_source_id, asset_id, kind, claimed, actual, detected_at)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ResolveSourceFinding :exec
UPDATE asset_source_findings SET resolved_at = ? WHERE id = ? AND resolved_at IS NULL;

-- name: CountOpenSourceFindings :many
SELECT kind, COUNT(*) AS n FROM asset_source_findings WHERE resolved_at IS NULL GROUP BY kind ORDER BY kind;

-- name: ListAllMatchRules :many
SELECT * FROM match_rules ORDER BY id;

-- name: GetMatchRule :one
SELECT * FROM match_rules WHERE id = ?;

-- name: DeleteMatchRule :execrows
DELETE FROM match_rules WHERE id = ?;

-- name: GetAnime :one
SELECT * FROM anime WHERE id = ?;

-- name: GetAnimeByAID :one
SELECT * FROM anime WHERE anidb_aid = ?;

-- name: ListProvisionalAnime :many
SELECT * FROM anime WHERE provisional = 1 AND anidb_aid IS NULL ORDER BY id;

-- name: InsertProvisionalAnime :one
INSERT INTO anime (anidb_aid, provisional, type, main_title, year, episode_count, created_at, updated_at)
VALUES (NULL, 1, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: SetProvisionalEpisodeCount :exec
UPDATE anime SET episode_count = ?, updated_at = ? WHERE id = ? AND provisional = 1;

-- name: PromoteAnime :execrows
UPDATE anime SET anidb_aid = ?, provisional = 0, type = ?, main_title = ?, year = ?, updated_at = ?
WHERE id = ? AND anidb_aid IS NULL AND provisional = 1;

-- name: ListEpisodesOfAnime :many
SELECT id, kind, number, anidb_eid FROM episodes WHERE anime_id = ? ORDER BY kind, number;

-- name: SetEpisodeEID :exec
UPDATE episodes SET anidb_eid = ? WHERE id = ?;

-- name: RekeyPublishedLinks :execrows
UPDATE published_links SET key = CAST(sqlc.arg(new_prefix) AS TEXT) || substr(key, length(CAST(sqlc.arg(old_prefix) AS TEXT)) + 1)
WHERE substr(key, 1, length(CAST(sqlc.arg(old_prefix) AS TEXT))) = CAST(sqlc.arg(old_prefix) AS TEXT);

-- name: SetEventsPruneMark :exec
UPDATE events_retention SET prune_before_id = ?, updated_at = ? WHERE id = 1 AND prune_before_id < ?;

-- name: GetEventsPruneMark :one
SELECT prune_before_id FROM events_retention WHERE id = 1;

-- name: DeleteEventsBelow :execrows
DELETE FROM events WHERE id < ?;

-- name: LastEventIDBefore :one
SELECT CAST(COALESCE(MAX(id), 0) AS INTEGER) FROM events WHERE ts < ?;

-- name: SetIdentificationManual :exec
UPDATE identifications SET manual = ? WHERE id = ?;

-- name: UpdateMappingOverride :execrows
UPDATE mapping_overrides SET action = ?, anidb_aid = ?, kind = ?, src_start = ?, src_end = ?, provider = ?, segments = ?, reason = ?, enabled = ? WHERE id = ?;

-- name: GetMappingOverride :one
SELECT * FROM mapping_overrides WHERE id = ?;
