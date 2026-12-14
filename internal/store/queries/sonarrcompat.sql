-- name: ListSonarrCompatTags :many
SELECT * FROM sonarr_compat_tags ORDER BY id;

-- name: GetSonarrCompatTagByLabel :one
SELECT * FROM sonarr_compat_tags WHERE label = ?;

-- name: InsertSonarrCompatTag :one
INSERT INTO sonarr_compat_tags (label, created_at) VALUES (?, ?) RETURNING id;

-- name: UpdateSonarrCompatTag :execrows
UPDATE sonarr_compat_tags SET label = ? WHERE id = ?;
