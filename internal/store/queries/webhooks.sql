-- name: ListWebhooks :many
SELECT * FROM webhooks ORDER BY id;

-- name: GetWebhook :one
SELECT * FROM webhooks WHERE id = ?;

-- name: CountEnabledWebhooks :one
SELECT COUNT(*) FROM webhooks WHERE enabled = 1;

-- name: InsertWebhook :one
INSERT INTO webhooks (name, url, url_host, secret, recipient, options, format, enabled, kinds, since_event_id, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: UpdateWebhook :exec
UPDATE webhooks SET name = ?, url = ?, url_host = ?, secret = ?, recipient = ?, options = ?, format = ?, enabled = ?, kinds = ?, since_event_id = ?, updated_at = ? WHERE id = ?;

-- name: DeleteWebhook :execrows
DELETE FROM webhooks WHERE id = ?;

-- name: GetOpenWebhookDelivery :one
-- The message a new event of the same burst is merged into: not yet
-- attempted, and its window still open at the event's time.
SELECT * FROM webhook_deliveries
WHERE webhook_id = ? AND kind = ? AND subject = ? AND status = 'pending' AND attempts = 0 AND window_ends_at >= sqlc.arg(event_ts)
ORDER BY id DESC LIMIT 1;

-- name: InsertWebhookDelivery :one
INSERT INTO webhook_deliveries (webhook_id, event_id, last_event_id, kind, subject, count, event_ts, data, status, window_ends_at, next_attempt_at, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?) RETURNING id;

-- name: MergeWebhookDelivery :exec
UPDATE webhook_deliveries SET count = ?, last_event_id = ?, data = ?, updated_at = ? WHERE id = ?;

-- name: ListDueWebhookDeliveries :many
SELECT * FROM webhook_deliveries WHERE status = 'pending' AND next_attempt_at <= ? ORDER BY id LIMIT ?;

-- name: CountPendingWebhookDeliveries :one
SELECT COUNT(*) FROM webhook_deliveries WHERE status = 'pending';

-- name: FinishWebhookDelivery :exec
UPDATE webhook_deliveries SET status = ?, attempts = ?, http_status = ?, last_error = ?, next_attempt_at = ?, updated_at = ?, delivered_at = ? WHERE id = ?;

-- name: GetWebhookDelivery :one
SELECT * FROM webhook_deliveries WHERE id = ?;

-- name: PruneWebhookDeliveries :execrows
DELETE FROM webhook_deliveries WHERE status <> 'pending' AND updated_at < ?;

-- name: ClearWebhookSecrets :exec
UPDATE webhooks SET url = '', secret = '', recipient = '', enabled = 0 WHERE id = ?;
