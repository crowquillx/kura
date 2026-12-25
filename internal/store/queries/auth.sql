-- name: CountUsers :one
SELECT COUNT(*) FROM users;

-- name: InsertUser :one
INSERT INTO users (username, password_hash, role, created_at, updated_at) VALUES (?, ?, 'admin', ?, ?)
RETURNING id;

-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = ?;

-- name: GetUser :one
SELECT * FROM users WHERE id = ?;

-- name: InsertSession :one
INSERT INTO sessions (token_hash, user_id, created_at, last_seen_at, expires_at) VALUES (?, ?, ?, ?, ?)
RETURNING id;

-- name: GetSessionByHash :one
SELECT * FROM sessions WHERE token_hash = ?;

-- Sessions are changed by token hash, never by ID: the ID of a deleted
-- session is given to the next one, and these writes can run a while after
-- the read they follow from.

-- name: TouchSession :exec
UPDATE sessions SET last_seen_at = sqlc.arg(last_seen_at) WHERE token_hash = sqlc.arg(token_hash) AND last_seen_at < sqlc.arg(last_seen_at);

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = ?;

-- name: DeleteEndedSession :exec
DELETE FROM sessions WHERE token_hash = ? AND last_seen_at = ?;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at < sqlc.arg(now) OR last_seen_at < sqlc.arg(idle_cutoff);

-- name: InsertAPIKey :one
INSERT INTO api_keys (user_id, name, prefix, key_hash, scopes, created_at) VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListAPIKeys :many
SELECT id, user_id, name, prefix, scopes, created_at, last_used_at, revoked_at FROM api_keys
WHERE user_id = sqlc.narg(user_id) OR user_id IS NULL ORDER BY id;

-- name: ListAllAPIKeys :many
SELECT id, user_id, name, prefix, scopes, created_at, last_used_at, revoked_at FROM api_keys ORDER BY id;

-- name: GetAPIKeyByHash :one
SELECT * FROM api_keys WHERE key_hash = ? AND revoked_at IS NULL;

-- name: TouchAPIKey :exec
UPDATE api_keys SET last_used_at = sqlc.arg(last_used_at) WHERE id = sqlc.arg(id) AND (last_used_at IS NULL OR last_used_at < sqlc.arg(last_used_at));

-- name: RevokeAPIKey :execrows
UPDATE api_keys SET revoked_at = sqlc.arg(revoked_at) WHERE id = sqlc.arg(id)
  AND (user_id = sqlc.narg(user_id) OR user_id IS NULL) AND revoked_at IS NULL;

-- name: RevokeAnyAPIKey :execrows
UPDATE api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL;

-- name: UpdateUserPassword :exec
UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?;

-- name: DeleteOtherSessions :execrows
DELETE FROM sessions WHERE user_id = ? AND id <> ?;
