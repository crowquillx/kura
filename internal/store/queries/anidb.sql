-- name: GetAniDBState :one
SELECT value FROM anidb_state WHERE channel = ?;

-- name: UpsertAniDBState :exec
INSERT INTO anidb_state (channel, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT (channel) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;

-- name: GetAniDBHTTPCache :one
SELECT * FROM anidb_http_cache WHERE aid = ?;

-- name: UpsertAniDBHTTPCache :exec
INSERT INTO anidb_http_cache (aid, fetched_at, not_found, finished, body) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (aid) DO UPDATE SET fetched_at = excluded.fetched_at, not_found = excluded.not_found, finished = excluded.finished, body = excluded.body;

-- name: AniDBHTTPCacheSize :one
SELECT COUNT(*) AS entries, CAST(COALESCE(SUM(length(body)), 0) AS INTEGER) AS bytes FROM anidb_http_cache;

-- name: GetAniDBAnime :one
SELECT * FROM anidb_anime WHERE aid = ?;

-- name: ListAniDBAnime :many
SELECT * FROM anidb_anime ORDER BY aid;

-- name: ListAniDBAnimeIn :many
-- The metadata of some anime; aids is a JSON list.
SELECT * FROM anidb_anime WHERE aid IN (SELECT value FROM json_each(CAST(sqlc.arg(aids) AS TEXT))) ORDER BY aid;

-- name: UpsertAniDBAnime :exec
INSERT INTO anidb_anime (aid, type, episode_count, start_date, end_date, description, picture, restricted, ratings, tags, source, fetched_at, content_hash, changed_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (aid) DO UPDATE SET type = excluded.type, episode_count = excluded.episode_count, start_date = excluded.start_date,
    end_date = excluded.end_date, description = excluded.description, picture = excluded.picture, restricted = excluded.restricted,
    ratings = excluded.ratings, tags = excluded.tags, source = excluded.source, fetched_at = excluded.fetched_at,
    content_hash = excluded.content_hash, changed_at = excluded.changed_at;

-- name: TouchAniDBAnime :exec
UPDATE anidb_anime SET fetched_at = ? WHERE aid = ?;

-- name: DeleteAniDBTitles :exec
DELETE FROM anidb_titles WHERE aid = ?;

-- name: InsertAniDBTitle :exec
INSERT INTO anidb_titles (aid, lang, type, value) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: ListAniDBTitles :many
SELECT * FROM anidb_titles ORDER BY aid, type, lang, value;

-- name: ListAniDBTitlesIn :many
-- The titles of some anime; aids is a JSON list.
SELECT * FROM anidb_titles WHERE aid IN (SELECT value FROM json_each(CAST(sqlc.arg(aids) AS TEXT))) ORDER BY aid, type, lang, value;

-- name: ListAniDBTitlesOf :many
SELECT * FROM anidb_titles WHERE aid = ? ORDER BY type, lang, value;

-- name: DeleteAniDBRelations :exec
DELETE FROM anidb_relations WHERE aid = ?;

-- name: InsertAniDBRelation :exec
INSERT INTO anidb_relations (aid, related_aid, type, title) VALUES (?, ?, ?, ?)
ON CONFLICT (aid, related_aid) DO UPDATE SET type = excluded.type, title = excluded.title;

-- name: ListAniDBRelations :many
SELECT * FROM anidb_relations ORDER BY aid, related_aid;

-- name: DeleteAniDBEpisodes :exec
DELETE FROM anidb_episodes WHERE aid = ?;

-- name: InsertAniDBEpisode :exec
INSERT INTO anidb_episodes (eid, aid, kind, number, length_minutes, air_date, summary, source, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListAniDBEpisodesOf :many
SELECT * FROM anidb_episodes WHERE aid = ? ORDER BY kind, number;

-- name: ListAniDBEpisodes :many
SELECT * FROM anidb_episodes ORDER BY aid, kind, number;

-- name: ListAniDBEpisodesIn :many
-- The episodes of some anime; aids is a JSON list.
SELECT * FROM anidb_episodes WHERE aid IN (SELECT value FROM json_each(CAST(sqlc.arg(aids) AS TEXT))) ORDER BY aid, kind, number;

-- name: GetAniDBEpisode :one
SELECT * FROM anidb_episodes WHERE eid = ?;

-- name: InsertAniDBEpisodeTitle :exec
INSERT INTO anidb_episode_titles (eid, lang, value) VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: ListAniDBEpisodeTitles :many
SELECT t.eid, t.lang, t.value, e.aid FROM anidb_episode_titles t JOIN anidb_episodes e ON e.eid = t.eid ORDER BY t.eid, t.lang, t.value;

-- name: ListAniDBEpisodeTitlesIn :many
-- The episode titles of some anime; aids is a JSON list.
SELECT t.eid, t.lang, t.value, e.aid FROM anidb_episode_titles t JOIN anidb_episodes e ON e.eid = t.eid
WHERE e.aid IN (SELECT value FROM json_each(CAST(sqlc.arg(aids) AS TEXT))) ORDER BY t.eid, t.lang, t.value;

-- name: ListAniDBEpisodeTitlesOf :many
SELECT t.eid, t.lang, t.value FROM anidb_episode_titles t JOIN anidb_episodes e ON e.eid = t.eid WHERE e.aid = ? ORDER BY t.eid, t.lang, t.value;

-- name: ClearEpisodeEID :exec
UPDATE episodes SET anidb_eid = NULL WHERE anidb_eid = sqlc.arg(eid) AND id <> sqlc.arg(id);

-- name: SetEpisodeMetadata :exec
UPDATE episodes SET anidb_eid = ?, title = ?, title_romaji = ?, title_native = ? WHERE id = ?;

-- name: GetEpisodeByEID :one
SELECT e.id, e.kind, e.number, a.anidb_aid FROM episodes e JOIN anime a ON a.id = e.anime_id WHERE e.anidb_eid = ?;

-- name: ListFranchiseOverrides :many
SELECT * FROM franchise_overrides ORDER BY aid;

-- name: UpsertFranchiseOverride :exec
INSERT INTO franchise_overrides (aid, franchise_id, note, created_at) VALUES (?, ?, ?, ?)
ON CONFLICT (aid) DO UPDATE SET franchise_id = excluded.franchise_id, note = excluded.note;

-- name: DeleteFranchiseOverride :execrows
DELETE FROM franchise_overrides WHERE aid = ?;

-- name: InsertAniDBFileLookup :execrows
INSERT INTO anidb_file_lookups (ed2k, size, state, created_at, updated_at) VALUES (?, ?, 'pending', ?, ?)
ON CONFLICT (ed2k, size) DO NOTHING;

-- name: GetAniDBFileLookup :one
SELECT * FROM anidb_file_lookups WHERE ed2k = ? AND size = ?;

-- name: ListDueAniDBFileLookups :many
-- The lookups AniDB's UDP API may be asked about now. With anizip_first set,
-- a row waits until ani.zip has said it holds no usable record.
SELECT * FROM anidb_file_lookups
WHERE (state = 'pending' OR (state = 'not_found' AND next_attempt_at IS NOT NULL AND next_attempt_at <= sqlc.arg(now)))
  AND (CAST(sqlc.arg(anizip_first) AS INTEGER) = 0 OR anizip_state IN ('not_found', 'no_record', 'mismatch'))
ORDER BY CASE state WHEN 'pending' THEN 0 ELSE 1 END, created_at, ed2k
LIMIT sqlc.arg(max);

-- name: CountDueAniDBFileLookups :one
SELECT COUNT(*) FROM anidb_file_lookups
WHERE (state = 'pending' OR (state = 'not_found' AND next_attempt_at IS NOT NULL AND next_attempt_at <= sqlc.arg(now)))
  AND (CAST(sqlc.arg(anizip_first) AS INTEGER) = 0 OR anizip_state IN ('not_found', 'no_record', 'mismatch'));

-- name: ListDueAniZipFileLookups :many
-- The lookups ani.zip's file API may be asked about now, and the kept
-- records whose episodes are to be translated again.
SELECT * FROM anidb_file_lookups
WHERE state <> 'found'
  AND (anizip_state = 'pending'
    OR (anizip_state IN ('not_found', 'unresolved') AND anizip_next_attempt_at IS NOT NULL AND anizip_next_attempt_at <= sqlc.arg(now)))
ORDER BY CASE anizip_state WHEN 'unresolved' THEN 0 WHEN 'pending' THEN 1 ELSE 2 END, created_at, ed2k
LIMIT sqlc.arg(max);

-- name: CountDueAniZipFileLookups :one
SELECT COUNT(*) FROM anidb_file_lookups
WHERE state <> 'found'
  AND (anizip_state = 'pending'
    OR (anizip_state IN ('not_found', 'unresolved') AND anizip_next_attempt_at IS NOT NULL AND anizip_next_attempt_at <= sqlc.arg(now)));

-- name: CountAniZipFileLookupsByState :many
SELECT anizip_state, COUNT(*) AS n FROM anidb_file_lookups GROUP BY anizip_state ORDER BY anizip_state;

-- name: CountFoundAniDBFileLookupsBySource :many
SELECT source, COUNT(*) AS n FROM anidb_file_lookups WHERE state = 'found' GROUP BY source ORDER BY source;

-- name: SetAniZipFileLookupFound :exec
UPDATE anidb_file_lookups SET state = 'found', source = 'anizip-files', next_attempt_at = NULL,
    fid = sqlc.arg(fid), deprecated = 0, match = sqlc.arg(match),
    anizip_state = 'found', anizip_attempts = anizip_attempts + sqlc.arg(asked), anizip_last_attempt_at = sqlc.arg(now), anizip_next_attempt_at = NULL,
    anizip_record = sqlc.arg(record), anizip_note = '', updated_at = sqlc.arg(now)
WHERE ed2k = sqlc.arg(ed2k) AND size = sqlc.arg(size) AND state <> 'found';

-- name: SetAniZipFileLookupOutcome :exec
UPDATE anidb_file_lookups SET anizip_state = sqlc.arg(state), anizip_attempts = anizip_attempts + sqlc.arg(asked), anizip_last_attempt_at = sqlc.arg(now),
    anizip_next_attempt_at = sqlc.arg(next_attempt_at), anizip_record = sqlc.arg(record), anizip_note = sqlc.arg(note), updated_at = sqlc.arg(now)
WHERE ed2k = sqlc.arg(ed2k) AND size = sqlc.arg(size) AND state <> 'found';

-- name: CountAniDBFileLookupsByState :many
SELECT state, COUNT(*) AS n FROM anidb_file_lookups GROUP BY state ORDER BY state;

-- name: ListFoundAniDBFileLookups :many
SELECT ed2k, size, fid, deprecated, match FROM anidb_file_lookups WHERE state = 'found' ORDER BY ed2k, size;

-- name: SetAniDBFileLookupFound :exec
UPDATE anidb_file_lookups SET state = 'found', source = 'anidb-udp', attempts = attempts + 1, last_attempt_at = sqlc.arg(now), next_attempt_at = NULL,
    fid = sqlc.arg(fid), deprecated = sqlc.arg(deprecated), record = sqlc.arg(record), match = sqlc.arg(match), updated_at = sqlc.arg(now)
WHERE ed2k = sqlc.arg(ed2k) AND size = sqlc.arg(size);

-- name: SetAniDBFileLookupMissed :exec
UPDATE anidb_file_lookups SET state = sqlc.arg(state), attempts = attempts + 1, last_attempt_at = sqlc.arg(now),
    next_attempt_at = sqlc.arg(next_attempt_at), updated_at = sqlc.arg(now)
WHERE ed2k = sqlc.arg(ed2k) AND size = sqlc.arg(size);

-- name: SetAnimeMainTitle :exec
UPDATE anime SET main_title = ?, updated_at = ? WHERE id = ?;

-- name: ListAssetsWithHints :many
SELECT a.id, a.size, a.ident_hints, CAST(COALESCE(i.manual, 0) AS INTEGER) AS manual
FROM media_assets a LEFT JOIN identifications i ON i.asset_id = a.id AND i.current = 1
WHERE a.ident_hints <> '{}' AND a.state <> 'retired'
ORDER BY a.id;

-- name: ListAniDBMetadataCandidates :many
SELECT a.id AS anime_id, a.anidb_aid AS aid, c.fetched_at, c.finished, c.not_found
FROM anime a LEFT JOIN anidb_http_cache c ON c.aid = a.anidb_aid
WHERE a.anidb_aid IS NOT NULL
ORDER BY c.fetched_at IS NOT NULL, c.fetched_at, a.id;

-- name: ListMonitoredAIDsOutsideLibrary :many
SELECT m.anidb_aid FROM monitors m
WHERE m.enabled = 1 AND NOT EXISTS (SELECT 1 FROM anime a WHERE a.anidb_aid = m.anidb_aid)
ORDER BY m.id;

-- name: CountAniDBAnime :one
SELECT COUNT(*) FROM anidb_anime;

-- name: SetAniDBFileLookupRecord :exec
UPDATE anidb_file_lookups SET record = ?, updated_at = ? WHERE ed2k = ? AND size = ? AND state <> 'found';
