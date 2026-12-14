-- name: InsertJob :one
INSERT INTO jobs (kind, dedupe_key, payload, state, max_attempts, run_after, created_at, updated_at)
VALUES (?, ?, ?, 'queued', ?, ?, ?, ?)
RETURNING id;

-- name: GetActiveJobByDedupeKey :one
SELECT * FROM jobs WHERE dedupe_key = ? AND state IN ('queued', 'running');

-- name: GetJob :one
SELECT * FROM jobs WHERE id = ?;

-- name: FailExhaustedJobs :execrows
UPDATE jobs SET state = 'failed', finished_at = sqlc.arg(now), updated_at = sqlc.arg(now),
       last_error = 'lease expired and attempts are exhausted', lease_owner = '', lease_until = NULL
WHERE state = 'running' AND lease_until < sqlc.arg(now) AND attempts >= max_attempts;

-- name: LeaseJob :one
UPDATE jobs SET state = 'running', attempts = attempts + 1, lease_owner = sqlc.arg(owner),
       lease_until = sqlc.arg(lease_until), lease_epoch = lease_epoch + 1, updated_at = sqlc.arg(now)
WHERE id = (
    SELECT j.id FROM jobs j
    WHERE j.kind = sqlc.arg(kind)
      AND ((j.state = 'queued' AND j.run_after <= sqlc.arg(now))
        OR (j.state = 'running' AND j.lease_until < sqlc.arg(now)))
    ORDER BY j.id LIMIT 1)
RETURNING *;

-- name: HeartbeatJob :execrows
UPDATE jobs SET lease_until = ?, updated_at = ?
WHERE id = ? AND state = 'running' AND lease_epoch = ?;

-- name: CompleteJob :execrows
UPDATE jobs SET state = 'succeeded', result = ?, finished_at = ?, updated_at = ?, lease_owner = '', lease_until = NULL, last_error = ''
WHERE id = ? AND state = 'running' AND lease_epoch = ?;

-- name: FailJob :execrows
UPDATE jobs SET state = ?, last_error = ?, run_after = ?, finished_at = ?, updated_at = ?, lease_owner = '', lease_until = NULL
WHERE id = ? AND state = 'running' AND lease_epoch = ?;

-- name: CountJobsByState :many
SELECT kind, state, COUNT(*) AS n FROM jobs GROUP BY kind, state ORDER BY kind, state;

-- name: RequeueExpiredJobs :execrows
UPDATE jobs SET state = 'queued', lease_owner = '', lease_until = NULL, run_after = sqlc.arg(now), updated_at = sqlc.arg(now),
       last_error = 'lease expired; queued again'
WHERE state = 'running' AND lease_until < sqlc.arg(now) AND attempts < max_attempts;

-- name: CancelJob :execrows
UPDATE jobs SET state = 'cancelled', finished_at = sqlc.arg(now), updated_at = sqlc.arg(now), lease_owner = '', lease_until = NULL,
       last_error = 'cancelled by a user'
WHERE id = sqlc.arg(id) AND state IN ('queued', 'running');

-- name: RetryJob :execrows
UPDATE jobs SET state = 'queued', attempts = 0, run_after = sqlc.arg(now), updated_at = sqlc.arg(now), finished_at = NULL, last_error = ''
WHERE id = sqlc.arg(id) AND state IN ('failed', 'cancelled');

-- name: LatestJobByDedupeKey :one
SELECT * FROM jobs WHERE dedupe_key = ? ORDER BY id DESC LIMIT 1;

-- name: ListQueuedKinds :many
SELECT DISTINCT kind FROM jobs WHERE state IN ('queued', 'running');

-- name: LeaseJobByID :one
UPDATE jobs SET state = 'running', attempts = attempts + 1, lease_owner = sqlc.arg(owner),
       lease_until = sqlc.arg(lease_until), lease_epoch = lease_epoch + 1, updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id)
  AND ((state = 'queued' AND run_after <= sqlc.arg(now))
    OR (state = 'running' AND lease_until < sqlc.arg(now)))
RETURNING *;

-- name: MergeQueuedJobPayload :execrows
UPDATE jobs SET payload = ?, run_after = ?, updated_at = ? WHERE id = ? AND state = 'queued';

-- name: SetRunningJobPayload :execrows
UPDATE jobs SET payload = ?, updated_at = ? WHERE id = ? AND state = 'running' AND lease_epoch = ?;

-- name: RunQueuedJobsNow :execrows
UPDATE jobs SET run_after = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE kind = sqlc.arg(kind) AND state = 'queued' AND run_after > sqlc.arg(now);
