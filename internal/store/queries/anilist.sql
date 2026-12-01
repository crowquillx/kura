-- name: ListAniListEntries :many
SELECT * FROM anilist_entries ORDER BY list, title, media_id;

-- name: DeleteAniListEntries :exec
DELETE FROM anilist_entries;

-- name: InsertAniListEntry :exec
INSERT INTO anilist_entries (media_id, list, status, progress, title, format, media_status, episodes, start_date, aids, mapped_by, synced_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListAniListRuleMonitors :many
SELECT r.monitor_id, r.anidb_aid, r.media_id, r.list, r.created_at, r.stopped_at, m.enabled, m.mode, m.profile_id
FROM anilist_rule_monitors r JOIN monitors m ON m.id = r.monitor_id ORDER BY r.monitor_id;

-- name: InsertAniListRuleMonitor :exec
INSERT INTO anilist_rule_monitors (monitor_id, anidb_aid, media_id, list, created_at) VALUES (?, ?, ?, ?, ?);

-- name: SetAniListRuleMonitorStopped :exec
UPDATE anilist_rule_monitors SET stopped_at = ? WHERE monitor_id = ?;

-- name: SetMonitorEnabled :exec
UPDATE monitors SET enabled = ?, updated_at = ? WHERE id = ?;

-- name: CountAcquisitionsOfAIDSince :one
SELECT COUNT(*) FROM acquisitions WHERE anidb_aid = ? AND created_at >= ?;

-- name: ListQualityProfileIDs :many
SELECT id FROM quality_profiles ORDER BY id;
