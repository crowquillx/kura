-- name: GetPresentationByName :one
SELECT * FROM presentations WHERE name = ?;

-- name: InsertPresentation :one
INSERT INTO presentations (name, root_path, mode, naming_options, created_at) VALUES (?, ?, ?, ?, ?)
RETURNING id;

-- name: ListPresentations :many
SELECT * FROM presentations ORDER BY id;

-- name: ListPublishedLinks :many
SELECT rel_path, key, target FROM published_links WHERE presentation_id = ? ORDER BY rel_path;

-- name: ListPublishedFiles :many
SELECT rel_path, key, checksum, size FROM published_files WHERE presentation_id = ? ORDER BY rel_path;

-- name: ListPublishedDirs :many
SELECT rel_path FROM published_dirs WHERE presentation_id = ? ORDER BY rel_path;

-- name: UpsertPublishedLink :exec
INSERT INTO published_links (presentation_id, rel_path, key, target) VALUES (?, ?, ?, ?)
ON CONFLICT (presentation_id, rel_path) DO UPDATE SET key = excluded.key, target = excluded.target;

-- name: DeletePublishedLink :exec
DELETE FROM published_links WHERE presentation_id = ? AND rel_path = ?;

-- name: UpsertPublishedFile :exec
INSERT INTO published_files (presentation_id, rel_path, key, checksum, size) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (presentation_id, rel_path) DO UPDATE SET key = excluded.key, checksum = excluded.checksum, size = excluded.size;

-- name: DeletePublishedFile :exec
DELETE FROM published_files WHERE presentation_id = ? AND rel_path = ?;

-- name: UpsertPublishedDir :exec
INSERT INTO published_dirs (presentation_id, rel_path) VALUES (?, ?)
ON CONFLICT DO NOTHING;

-- name: DeletePublishedDir :exec
DELETE FROM published_dirs WHERE presentation_id = ? AND rel_path = ?;

-- name: InsertJournalOp :one
INSERT INTO publish_journal (presentation_id, op, state, begun_at) VALUES (?, ?, 'pending', ?)
RETURNING id;

-- name: SetJournalOpJSON :exec
UPDATE publish_journal SET op = ? WHERE id = ?;

-- name: GetPendingJournalOp :one
SELECT op FROM publish_journal WHERE id = ? AND presentation_id = ? AND state = 'pending';

-- name: FinishJournalOp :execrows
UPDATE publish_journal SET state = ?, error = ?, finished_at = ? WHERE id = ? AND presentation_id = ? AND state = 'pending';

-- name: ListPendingJournalOps :many
SELECT id, op FROM publish_journal WHERE presentation_id = ? AND state = 'pending' ORDER BY id;

-- name: GetPresentation :one
SELECT * FROM presentations WHERE id = ?;

-- name: UpdatePresentation :exec
UPDATE presentations SET name = ?, root_path = ?, naming_options = ? WHERE id = ?;

-- name: CountPublishedEntries :one
SELECT (SELECT COUNT(*) FROM published_links l WHERE l.presentation_id = sqlc.arg(id))
     + (SELECT COUNT(*) FROM published_files f WHERE f.presentation_id = sqlc.arg(id))
     + (SELECT COUNT(*) FROM published_dirs d WHERE d.presentation_id = sqlc.arg(id))
     + (SELECT COUNT(*) FROM publish_journal j WHERE j.presentation_id = sqlc.arg(id)) AS n;

-- name: DeletePublishedLinksOf :execrows
DELETE FROM published_links WHERE presentation_id = ?;

-- name: DeletePublishedFilesOf :execrows
DELETE FROM published_files WHERE presentation_id = ?;

-- name: DeletePublishedDirsOf :execrows
DELETE FROM published_dirs WHERE presentation_id = ?;

-- name: DeletePublishJournalOf :execrows
DELETE FROM publish_journal WHERE presentation_id = ?;

-- name: DeletePresentation :execrows
DELETE FROM presentations WHERE id = ?;

-- name: DeletePresentationShowsOf :exec
DELETE FROM presentation_shows WHERE presentation_id = ?;

-- name: DeletePresentationSeasonsOf :exec
DELETE FROM presentation_seasons WHERE presentation_id = ?;
