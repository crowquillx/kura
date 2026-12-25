-- name: InsertIndexer :one
INSERT INTO indexers (name, kind, base_url, api_key, enabled, rss, priority, categories, rate_per_minute, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateIndexer :execrows
UPDATE indexers SET name = ?, kind = ?, base_url = ?, api_key = ?, enabled = ?, rss = ?, priority = ?, categories = ?, rate_per_minute = ?, updated_at = ?
WHERE id = ?;

-- name: GetIndexer :one
SELECT * FROM indexers WHERE id = ?;

-- name: ListIndexers :many
SELECT * FROM indexers ORDER BY priority DESC, id;

-- name: DeleteIndexer :execrows
DELETE FROM indexers WHERE id = ?;

-- name: SetIndexerRSS :exec
UPDATE indexers SET rss_last_at = ?, rss_last_error = ?, rss_last_items = ?, rss_last_matched = ?, rss_last_grabbed = ? WHERE id = ?;

-- name: InsertBackend :one
INSERT INTO backends (name, kind, base_url, username, secret, category, download_dir, enabled, uncached, priority, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateBackend :execrows
UPDATE backends SET name = ?, kind = ?, base_url = ?, username = ?, secret = ?, category = ?, download_dir = ?, enabled = ?, uncached = ?, priority = ?, updated_at = ?
WHERE id = ?;

-- name: GetBackend :one
SELECT * FROM backends WHERE id = ?;

-- name: ListBackends :many
SELECT * FROM backends ORDER BY priority DESC, id;

-- name: DeleteBackend :execrows
DELETE FROM backends WHERE id = ?;

-- name: CountAcquisitionsOfBackend :one
SELECT COUNT(*) FROM acquisitions WHERE backend_id = ?;

-- name: InsertQualityProfile :one
INSERT INTO quality_profiles (name, schema_version, document, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateQualityProfile :execrows
UPDATE quality_profiles SET name = ?, schema_version = ?, document = ?, updated_at = ? WHERE id = ?;

-- name: GetQualityProfile :one
SELECT * FROM quality_profiles WHERE id = ?;

-- name: ListQualityProfiles :many
SELECT * FROM quality_profiles ORDER BY id;

-- name: DeleteQualityProfile :execrows
DELETE FROM quality_profiles WHERE id = ?;

-- name: CountMonitorsOfProfile :one
SELECT COUNT(*) FROM monitors WHERE profile_id = ?;

-- name: InsertMonitor :one
INSERT INTO monitors (anidb_aid, mode, profile_id, episodes, baseline, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateMonitor :execrows
UPDATE monitors SET mode = ?, profile_id = ?, episodes = ?, enabled = ?, updated_at = ? WHERE id = ?;

-- name: GetMonitor :one
SELECT * FROM monitors WHERE id = ?;

-- name: GetMonitorByAID :one
SELECT * FROM monitors WHERE anidb_aid = ?;

-- name: ListMonitors :many
SELECT * FROM monitors ORDER BY id;

-- name: SetMonitorOrigin :exec
UPDATE monitors SET origin = ?, origin_ref = ? WHERE id = ?;

-- name: ListMonitorsByOrigin :many
SELECT * FROM monitors WHERE origin = ? AND origin_ref = ? ORDER BY id;

-- name: DeleteMonitor :execrows
DELETE FROM monitors WHERE id = ?;

-- name: SetMonitorSearched :exec
UPDATE monitors SET last_search_at = ?, last_search = ? WHERE id = ?;

-- name: InsertAcquisition :one
INSERT INTO acquisitions (anidb_aid, monitor_id, profile_id, backend_id, ownership, state, protocol, info_hash, job_id, title, candidates, score, action, content_path, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetAcquisition :one
SELECT * FROM acquisitions WHERE id = ?;

-- name: ListAcquisitions :many
SELECT * FROM acquisitions ORDER BY id DESC;

-- name: ListAcquisitionsByState :many
SELECT * FROM acquisitions WHERE state = ? ORDER BY id;

-- name: ListAcquisitionsOfAnime :many
SELECT * FROM acquisitions WHERE anidb_aid = ? ORDER BY id;

-- name: ListAcquisitionsByHash :many
SELECT * FROM acquisitions WHERE info_hash = ? ORDER BY id;

-- name: GetLiveAcquisitionByHash :one
-- No row for an empty hash. The condition that says so repeats the one of
-- the partial index acquisitions_live_hash: SQLite uses the index only when
-- the query implies it, and reads every acquisition otherwise.
SELECT * FROM acquisitions WHERE info_hash = ? AND info_hash <> '' AND state NOT IN ('failed', 'retired', 'permanently_removed');

-- name: CasAcquisitionState :execrows
-- A transition that is not a failure starts the error count again: the
-- count bounds the errors of one step, not of the acquisition's life.
UPDATE acquisitions SET state = sqlc.arg(to_state), resume_state = sqlc.arg(resume_state), last_error = sqlc.arg(last_error),
    errors = CASE WHEN sqlc.arg(last_error) = '' THEN 0 ELSE errors END, gone_at = '', updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state = sqlc.arg(from_state);

-- name: SetAcquisitionCandidate :exec
-- Another candidate: its errors are its own. Selecting the same candidate
-- again keeps the count.
UPDATE acquisitions SET errors = CASE WHEN candidate_index = sqlc.arg(candidate_index) THEN errors ELSE 0 END, candidate_index = sqlc.arg(candidate_index),
    uncached_tried = sqlc.arg(uncached_tried), info_hash = sqlc.arg(info_hash), title = sqlc.arg(title), score = sqlc.arg(score), backend_id = sqlc.arg(backend_id),
    job_id = sqlc.arg(job_id), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id);

-- name: SetAcquisitionJob :exec
-- A new job (or none): the progress, the stall clock and the completion
-- time start again.
UPDATE acquisitions SET backend_id = ?, job_id = ?, uncached_tried = ?, progress = -1, progress_at = sqlc.arg(updated_at), complete_at = '',
    gone_at = '', updated_at = sqlc.arg(updated_at) WHERE id = sqlc.arg(id);

-- name: SetAcquisitionProgress :exec
UPDATE acquisitions SET progress = ?, progress_at = ? WHERE id = ?;

-- name: SetAcquisitionCompleteAt :exec
UPDATE acquisitions SET complete_at = ? WHERE id = ? AND complete_at = '';

-- name: SetAcquisitionBrokenStep :exec
UPDATE acquisitions SET broken_step = ?, broken_step_at = ? WHERE id = ?;

-- name: ListBrokenReplacedAssets :many
-- The assets of acquisitions their backend still reports broken after a
-- recheck and a re-add: a replacement is wanted, and takes the link over.
SELECT m.id AS asset_id, m.acquisition_id
FROM media_assets m
JOIN acquisitions a ON a.id = m.acquisition_id
WHERE a.broken_step = 'replace' AND a.state IN ('temporarily_unavailable', 'replacement_pending') AND m.state <> 'retired'
ORDER BY m.id;

-- name: SetAcquisitionContent :exec
UPDATE acquisitions SET content_path = ?, content_dirs = ?, updated_at = ? WHERE id = ?;

-- name: SetAcquisitionWaitReason :exec
-- Why a job the backend reports complete is not resolved yet. It is shown
-- with the acquisition and cleared by its next transition; it is not an
-- error and does not count towards the error limit.
UPDATE acquisitions SET last_error = sqlc.arg(reason) WHERE id = sqlc.arg(id) AND last_error <> sqlc.arg(reason);

-- name: SetAcquisitionImportStep :exec
UPDATE acquisitions SET import_step = ?, updated_at = ? WHERE id = ?;

-- name: SetAcquisitionMissingChecks :exec
UPDATE acquisitions SET missing_checks = ?, updated_at = ? WHERE id = ?;

-- name: ResetAcquisition :exec
UPDATE acquisitions SET candidate_index = 0, uncached_tried = 0, job_id = '', import_step = '', missing_checks = 0, errors = 0, last_error = '',
    progress = -1, progress_at = '', complete_at = '', last_resort = 0, gone_at = '', updated_at = ? WHERE id = ?;

-- name: SetAcquisitionNZB :exec
-- The file list of the NZB the current candidate is submitted with ('[]'
-- when it goes by its link), and whether it is an obfuscated pack.
UPDATE acquisitions SET nzb_files = ?, nzb_obfuscated = ? WHERE id = ?;

-- name: SetAcquisitionLastResort :exec
UPDATE acquisitions SET last_resort = ? WHERE id = ?;

-- name: SetAcquisitionGoneAt :exec
UPDATE acquisitions SET gone_at = ? WHERE id = ?;

-- name: SetAcquisitionOwnership :exec
UPDATE acquisitions SET ownership = ? WHERE id = ?;

-- name: NoteAcquisitionError :one
UPDATE acquisitions SET errors = errors + 1, last_error = ?, updated_at = ? WHERE id = ?
RETURNING errors;

-- name: InsertAcquisitionEpisode :exec
INSERT INTO acquisition_episodes (acquisition_id, anidb_aid, kind, number, in_flight) VALUES (?, ?, ?, ?, ?);

-- name: SetAcquisitionEpisodesInFlight :exec
UPDATE acquisition_episodes SET in_flight = ? WHERE acquisition_id = ?;

-- name: ListAcquisitionEpisodes :many
SELECT * FROM acquisition_episodes WHERE acquisition_id = ? ORDER BY anidb_aid, kind, number;

-- name: ListInFlightEpisodes :many
SELECT * FROM acquisition_episodes WHERE anidb_aid = ? AND in_flight = 1 ORDER BY kind, number;

-- name: InsertAcquisitionHistory :exec
INSERT INTO acquisition_history (acquisition_id, ts, from_state, to_state, cause, detail) VALUES (?, ?, ?, ?, ?, ?);

-- name: ListAcquisitionHistory :many
SELECT * FROM acquisition_history WHERE acquisition_id = ? ORDER BY id;

-- name: InsertBlock :one
INSERT INTO blocklist (key, title, reason, detail, acquisition_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListBlocklist :many
SELECT * FROM blocklist ORDER BY id DESC;

-- name: ListActiveBlocks :many
SELECT * FROM blocklist WHERE expires_at IS NULL OR expires_at > sqlc.arg(now) ORDER BY id;

-- name: DeleteBlock :execrows
DELETE FROM blocklist WHERE id = ?;

-- name: InsertBackendAudit :exec
INSERT INTO backend_audit (ts, backend_id, backend, acquisition_id, action, job_id, info_hash, reason, outcome, error) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListBackendAudit :many
SELECT * FROM backend_audit ORDER BY id DESC LIMIT ?;

-- name: ListAssetsOfAcquisition :many
SELECT * FROM media_assets WHERE acquisition_id = ? ORDER BY id;

-- name: SetAssetAcquired :exec
UPDATE media_assets SET info_hash = ?, acquisition_id = ?, quality_score = ?, ident_hints = ?, unreferenced = 0 WHERE id = ?;

-- name: SetAssetQualityScore :exec
UPDATE media_assets SET quality_score = ? WHERE id = ?;

-- name: SetAssetState :exec
UPDATE media_assets SET state = ?, missing_since = ?, last_seen_at = ? WHERE id = ?;

-- name: GetAssetByPath :one
SELECT * FROM media_assets WHERE storage_root_id = ? AND rel_path = ?;

-- name: ListEpisodeAssets :many
-- published says whether a link points at the media path and the relative
-- path joined by a slash. That is importer.MediaPath for a clean path only.
SELECT a.id AS asset_id, a.storage_root_id, a.rel_path, a.state, a.size, a.release, a.quality_score, a.acquisition_id, a.info_hash, a.ident_hints,
       i.manual, an.anidb_aid, e.kind, e.number,
       EXISTS (SELECT 1 FROM published_links pl WHERE pl.target = r.media_path || '/' || a.rel_path) AS published
FROM asset_episodes ae
JOIN media_assets a ON a.id = ae.asset_id
JOIN storage_roots r ON r.id = a.storage_root_id
JOIN identifications i ON i.id = ae.identification_id
JOIN episodes e ON e.id = ae.episode_id
JOIN anime an ON an.id = e.anime_id
WHERE an.anidb_aid = ? AND a.state <> 'retired' AND i.current = 1 AND i.status IN ('auto', 'confirmed')
ORDER BY e.kind, e.number, a.id;

-- name: CountPublishedLinksTo :one
SELECT COUNT(*) FROM published_links WHERE target = ?;

-- name: ListPendingBackendAudit :many
SELECT a.* FROM backend_audit a
WHERE a.outcome = 'requested' AND NOT EXISTS (
    SELECT 1 FROM backend_audit b
    WHERE b.acquisition_id IS a.acquisition_id AND b.action = a.action AND b.id > a.id AND b.outcome <> 'requested')
ORDER BY a.id;

-- name: ListPublishedLinksTo :many
SELECT presentation_id, rel_path FROM published_links WHERE target = ?;

-- name: ListAssetEpisodesOf :many
SELECT ae.asset_id, an.anidb_aid, e.kind, e.number
FROM asset_episodes ae JOIN episodes e ON e.id = ae.episode_id JOIN anime an ON an.id = e.anime_id
JOIN identifications i ON i.id = ae.identification_id
WHERE ae.asset_id = ? AND i.current = 1 AND i.status IN ('auto', 'confirmed') AND an.anidb_aid IS NOT NULL;

-- name: ListActiveAcquisitions :many
SELECT * FROM acquisitions
WHERE state IN ('pending', 'searching', 'submitted', 'processing', 'not_cached')
   OR (state = 'available' AND import_step <> 'settled')
ORDER BY id;

-- name: SetIndexerAPIKey :exec
UPDATE indexers SET api_key = ? WHERE id = ?;

-- name: SetBackendSecret :exec
UPDATE backends SET secret = ? WHERE id = ?;

-- name: SetAcquisitionCandidates :exec
UPDATE acquisitions SET candidates = ? WHERE id = ?;

-- name: ListAcquisitionCandidates :many
SELECT id, candidates FROM acquisitions WHERE candidates <> '[]' ORDER BY id;

-- name: ListBackendAuditOfAcquisition :many
SELECT * FROM backend_audit WHERE acquisition_id = ? ORDER BY id;

-- name: CountOtherAssetsWithHash :one
-- Library items that hold the same release and are not of the acquisition.
SELECT COUNT(*) FROM media_assets
WHERE info_hash = sqlc.arg(info_hash) AND state <> 'retired'
  AND (acquisition_id IS NULL OR acquisition_id <> sqlc.arg(acquisition_id));

-- name: InsertArrSource :one
INSERT INTO arr_sources (name, kind, base_url, api_key, profile, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateArrSource :execrows
UPDATE arr_sources SET name = ?, kind = ?, base_url = ?, api_key = ?, profile = ?, updated_at = ? WHERE id = ?;

-- name: GetArrSource :one
SELECT * FROM arr_sources WHERE id = ?;

-- name: GetArrSourceByName :one
SELECT * FROM arr_sources WHERE name = ?;

-- name: ListArrSources :many
SELECT * FROM arr_sources ORDER BY name;

-- name: DeleteArrSource :execrows
DELETE FROM arr_sources WHERE id = ?;

-- name: SetArrSourceAPIKey :exec
UPDATE arr_sources SET api_key = ? WHERE id = ?;

-- name: CountArrLinksOfSource :one
SELECT COUNT(*) FROM quality_profile_arr WHERE source_id = ?;

-- name: UpsertArrLink :exec
INSERT INTO quality_profile_arr (profile_id, source_id, arr_profile) VALUES (?, ?, ?)
ON CONFLICT (profile_id) DO UPDATE SET source_id = excluded.source_id, arr_profile = excluded.arr_profile;

-- name: GetArrLink :one
SELECT * FROM quality_profile_arr WHERE profile_id = ?;

-- name: ListArrLinks :many
SELECT * FROM quality_profile_arr ORDER BY profile_id;

-- name: DeleteArrLink :execrows
DELETE FROM quality_profile_arr WHERE profile_id = ?;

-- name: SetArrLinkResult :exec
UPDATE quality_profile_arr SET last_attempt_at = sqlc.arg(last_attempt_at),
    last_success_at = COALESCE(sqlc.narg(last_success_at), last_success_at),
    last_changed_at = COALESCE(sqlc.narg(last_changed_at), last_changed_at),
    last_error = sqlc.arg(last_error)
WHERE profile_id = sqlc.arg(profile_id);
