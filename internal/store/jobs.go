package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/store/db"
)

// ErrStaleLease reports that a worker's lease epoch no longer matches the
// job: the lease expired and another worker took the job, or the job is
// already finished. The stale worker's write was not applied.
var ErrStaleLease = errors.New("store: job lease is stale")

// Lease is a worker's claim on a job. Epoch fences every later write.
type Lease struct {
	JobID    int64
	Kind     string
	Payload  string
	Attempt  int64
	Epoch    int64
	Owner    string
	Deadline time.Time
}

// Enqueue adds a job unless a queued or running job with the same dedupe key
// exists; in that case it returns that job's ID and created=false.
func (s *Store) Enqueue(ctx context.Context, kind, dedupeKey string, payload any) (id int64, created bool, err error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return 0, false, err
	}
	err = s.Tx(ctx, func(q *db.Queries) error {
		j, err := q.GetActiveJobByDedupeKey(ctx, dedupeKey)
		if err == nil {
			id = j.ID
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := s.Now()
		id, err = q.InsertJob(ctx, db.InsertJobParams{Kind: kind, DedupeKey: dedupeKey, Payload: string(b), MaxAttempts: 3, RunAfter: now, CreatedAt: now, UpdatedAt: now})
		created = err == nil
		return err
	})
	return id, created, err
}

// LeaseJob claims the oldest runnable job of a kind: a queued job whose
// run_after has passed, or a running job whose lease expired. It returns nil
// when there is none. Every lease increments the job's epoch.
func (s *Store) LeaseJob(ctx context.Context, kind, owner string, ttl time.Duration) (*Lease, error) {
	var lease *Lease
	err := s.Tx(ctx, func(q *db.Queries) error {
		now := s.Clock()
		if _, err := q.FailExhaustedJobs(ctx, NullString(FormatTime(now))); err != nil {
			return err
		}
		until := now.Add(ttl)
		j, err := q.LeaseJob(ctx, db.LeaseJobParams{Owner: owner, LeaseUntil: NullString(FormatTime(until)), Now: FormatTime(now), Kind: kind})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		lease = &Lease{JobID: j.ID, Kind: j.Kind, Payload: j.Payload, Attempt: j.Attempts, Epoch: j.LeaseEpoch, Owner: owner, Deadline: until}
		return nil
	})
	return lease, err
}

// LeaseJobByID claims one job by its ID, under the same conditions as
// LeaseJob: it must be queued and due, or running with an expired lease. It
// returns nil when the job is not claimable, for example because another
// worker holds it.
func (s *Store) LeaseJobByID(ctx context.Context, id int64, owner string, ttl time.Duration) (*Lease, error) {
	var lease *Lease
	err := s.Tx(ctx, func(q *db.Queries) error {
		now := s.Clock()
		if _, err := q.FailExhaustedJobs(ctx, NullString(FormatTime(now))); err != nil {
			return err
		}
		until := now.Add(ttl)
		j, err := q.LeaseJobByID(ctx, db.LeaseJobByIDParams{Owner: owner, LeaseUntil: NullString(FormatTime(until)), Now: FormatTime(now), ID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		lease = &Lease{JobID: j.ID, Kind: j.Kind, Payload: j.Payload, Attempt: j.Attempts, Epoch: j.LeaseEpoch, Owner: owner, Deadline: until}
		return nil
	})
	return lease, err
}

// MergeResult says what EnqueueMerge did.
type MergeResult struct {
	JobID   int64
	Created bool // a new job row was inserted
	Merged  bool // the payload of a queued job was replaced
}

// EnqueueMerge keeps one queued job per key that later calls can add to,
// for work that should be coalesced durably. merge receives the payload of
// the queued job (nil when there is none) and returns the payload to store.
//
// A job that is already running has taken its payload, so nothing can be
// added to it: the next call then queues a second job under key + ":2" (and
// so on, up to a small bound), which in turn collects whatever arrives
// while the first one runs. delay is the debounce: a new job becomes
// runnable after it, and a merge pushes run_after out to now + delay, but
// never beyond created_at + maxWait.
func (s *Store) EnqueueMerge(ctx context.Context, kind, key string, delay, maxWait time.Duration, maxAttempts int64,
	merge func(existing []byte) (any, error)) (MergeResult, error) {
	var res MergeResult
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	err := s.Tx(ctx, func(q *db.Queries) error {
		now := s.Clock()
		for slot := 1; slot <= 8; slot++ {
			k := key
			if slot > 1 {
				k = fmt.Sprintf("%s:%d", key, slot)
			}
			j, err := q.GetActiveJobByDedupeKey(ctx, k)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				payload, err := merge(nil)
				if err != nil {
					return err
				}
				b, err := json.Marshal(payload)
				if err != nil {
					return err
				}
				res.JobID, err = q.InsertJob(ctx, db.InsertJobParams{Kind: kind, DedupeKey: k, Payload: string(b), MaxAttempts: maxAttempts,
					RunAfter: FormatTime(now.Add(delay)), CreatedAt: FormatTime(now), UpdatedAt: FormatTime(now)})
				res.Created = err == nil
				return err
			case err != nil:
				return err
			case j.State != "queued" || j.Kind != kind:
				continue // running: its payload is taken
			}
			payload, err := merge([]byte(j.Payload))
			if err != nil {
				return err
			}
			b, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			runAfter := now.Add(delay)
			if created, perr := ParseTime(j.CreatedAt); perr == nil && runAfter.After(created.Add(maxWait)) {
				runAfter = created.Add(maxWait)
			}
			// A job waiting out a retry backoff keeps the later of the two.
			if cur, perr := ParseTime(j.RunAfter); perr == nil && j.Attempts > 0 && cur.After(runAfter) {
				runAfter = cur
			}
			n, err := q.MergeQueuedJobPayload(ctx, db.MergeQueuedJobPayloadParams{Payload: string(b), RunAfter: FormatTime(runAfter), UpdatedAt: FormatTime(now), ID: j.ID})
			if err != nil {
				return err
			}
			if n != 1 {
				continue
			}
			res.JobID, res.Merged = j.ID, true
			return nil
		}
		return fmt.Errorf("store: every slot of %q is held by a running job", key)
	})
	return res, err
}

// RunQueuedNow makes every queued job of a kind runnable at once, whatever
// delay it was queued with.
func (s *Store) RunQueuedNow(ctx context.Context, kind string) (int64, error) {
	return s.q.RunQueuedJobsNow(ctx, db.RunQueuedJobsNowParams{Now: s.Now(), Kind: kind})
}

// PruneResult counts what a prune removed.
type PruneResult struct {
	Jobs   int64 `json:"jobs_deleted"`
	Events int64 `json:"events_deleted"`
	// EventsBefore is the retention mark after the prune: every event with a
	// lower ID is gone.
	EventsBefore int64 `json:"events_pruned_before_id"`
}

// PruneJobs deletes finished jobs (succeeded, failed, cancelled) whose
// finished_at is before cutoff. The newest job of each key in keepLatest is
// kept whatever its age: the scheduler reads it to know when recurring work
// last ran. io_counters rows of a deleted job keep their numbers and lose
// the reference, which is what lets FoldIOCounters sum them up later.
func (s *Store) PruneJobs(ctx context.Context, cutoff time.Time, keepLatest []string) (int64, error) {
	args := []any{FormatTime(cutoff)}
	keep := ""
	if len(keepLatest) > 0 {
		marks := make([]string, len(keepLatest))
		for i, k := range keepLatest {
			marks[i] = "?"
			args = append(args, k)
		}
		keep = ` AND id NOT IN (SELECT MAX(id) FROM jobs WHERE dedupe_key IN (` + strings.Join(marks, ",") + `) GROUP BY dedupe_key)`
	}
	// The statement text is fixed apart from the number of placeholders;
	// every value is a parameter.
	const which = `SELECT id FROM jobs WHERE state IN ('succeeded', 'failed', 'cancelled') AND finished_at IS NOT NULL AND finished_at < ?`
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE io_counters SET job_id = NULL WHERE job_id IN (`+which+keep+`)`, args...); err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE id IN (`+which+keep+`)`, args...)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	return n, tx.Commit()
}

// FoldIOCounters replaces, per storage root, the io_counters rows taken
// before cutoff that no job refers to any more by one row holding their
// sums, and returns how many rows that removed. The rows are only ever read
// as totals per root, so nothing a reader sees changes: every sum stays, and
// the folded row's snapshots is the number of scans it stands for. A row
// whose job still exists is kept, and so is the only old row of a root,
// which makes a repeated fold a no-op.
func (s *Store) FoldIOCounters(ctx context.Context, cutoff time.Time) (int64, error) {
	var removed int64
	err := s.Tx(ctx, func(q *db.Queries) error {
		// Everything written from here on has a higher ID: the folded rows
		// are told from the rows they replace by it.
		maxID, err := q.MaxIOCounterID(ctx)
		if err != nil {
			return err
		}
		before := FormatTime(cutoff)
		folded, err := q.FoldIOCounters(ctx, db.FoldIOCountersParams{Before: before, MaxID: maxID})
		if err != nil || folded == 0 {
			return err
		}
		deleted, err := q.DeleteFoldedIOCounters(ctx, db.DeleteFoldedIOCountersParams{Before: before, MaxID: maxID})
		removed = deleted - folded
		return err
	})
	return removed, err
}

// PruneEvents deletes events written before cutoff, and never an event with
// an ID above keepFromID-1 (0 means no such bound). It raises the retention
// mark first, in the same transaction, which is what lets the append-only
// trigger allow the deletion. It returns the number deleted and the mark.
func (s *Store) PruneEvents(ctx context.Context, cutoff time.Time, keepFromID int64) (deleted, mark int64, err error) {
	err = s.Tx(ctx, func(q *db.Queries) error {
		last, err := q.LastEventIDBefore(ctx, FormatTime(cutoff))
		if err != nil {
			return err
		}
		before := last + 1
		if keepFromID > 0 && before > keepFromID {
			before = keepFromID
		}
		if mark, err = q.GetEventsPruneMark(ctx); err != nil {
			return err
		}
		if before <= mark {
			return nil
		}
		if err := q.SetEventsPruneMark(ctx, db.SetEventsPruneMarkParams{PruneBeforeID: before, UpdatedAt: s.Now(), PruneBeforeID_2: before}); err != nil {
			return err
		}
		mark = before
		deleted, err = q.DeleteEventsBelow(ctx, before)
		return err
	})
	return deleted, mark, err
}

// Heartbeat extends a lease. It fails with ErrStaleLease when the lease was
// lost.
func (s *Store) Heartbeat(ctx context.Context, l *Lease, ttl time.Duration) error {
	now := s.Clock()
	n, err := s.q.HeartbeatJob(ctx, db.HeartbeatJobParams{LeaseUntil: NullString(FormatTime(now.Add(ttl))), UpdatedAt: FormatTime(now), ID: l.JobID, LeaseEpoch: l.Epoch})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: job %d epoch %d", ErrStaleLease, l.JobID, l.Epoch)
	}
	l.Deadline = now.Add(ttl)
	return nil
}

// SaveJobPayload replaces the payload of a running job, for a handler that
// records there what it has already done: the next attempt, in this process
// or after a restart, then starts from what is left. A stale lease is
// rejected, so a worker that lost the job cannot write over the progress of
// the one that has it now.
func (s *Store) SaveJobPayload(ctx context.Context, l *Lease, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	n, err := s.q.SetRunningJobPayload(ctx, db.SetRunningJobPayloadParams{Payload: string(b), UpdatedAt: s.Now(), ID: l.JobID, LeaseEpoch: l.Epoch})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: job %d epoch %d", ErrStaleLease, l.JobID, l.Epoch)
	}
	l.Payload = string(b)
	return nil
}

// CompleteJob marks the job succeeded. A stale lease is rejected.
func (s *Store) CompleteJob(ctx context.Context, l *Lease, result any) error {
	b, err := json.Marshal(result)
	if err != nil {
		return err
	}
	now := s.Now()
	n, err := s.q.CompleteJob(ctx, db.CompleteJobParams{Result: string(b), FinishedAt: NullString(now), UpdatedAt: now, ID: l.JobID, LeaseEpoch: l.Epoch})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: job %d epoch %d", ErrStaleLease, l.JobID, l.Epoch)
	}
	return nil
}

// FailJob records a failed attempt. The job is queued again after retryIn
// while attempts remain, and failed for good otherwise. A stale lease is
// rejected.
func (s *Store) FailJob(ctx context.Context, l *Lease, cause error, retryIn time.Duration) error {
	return s.Tx(ctx, func(q *db.Queries) error {
		j, err := q.GetJob(ctx, l.JobID)
		if err != nil {
			return err
		}
		now := s.Clock()
		p := db.FailJobParams{State: "queued", LastError: cause.Error(), RunAfter: FormatTime(now.Add(retryIn)), UpdatedAt: FormatTime(now), ID: l.JobID, LeaseEpoch: l.Epoch}
		if j.Attempts >= j.MaxAttempts {
			p.State, p.RunAfter, p.FinishedAt = "failed", j.RunAfter, NullString(FormatTime(now))
		}
		n, err := q.FailJob(ctx, p)
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%w: job %d epoch %d", ErrStaleLease, l.JobID, l.Epoch)
		}
		return nil
	})
}

// EnqueueOptions tunes one Enqueue. Zero values mean the defaults: three
// attempts, runnable at once.
type EnqueueOptions struct {
	MaxAttempts int64
	Delay       time.Duration
	// FollowRunning is for a job that reads the state it works on when it
	// starts, such as a publish. A request made while such a job runs is a
	// request about a change the running job may not see, so it is queued
	// as one follow-up job under the key plus FollowUpSuffix instead of
	// being merged into the running one. The kind's handler must serialise
	// two jobs of one subject itself.
	FollowRunning bool
}

// FollowUpSuffix ends the dedupe key of a follow-up job (FollowRunning).
const FollowUpSuffix = ":follow-up"

// EnqueueWith is Enqueue with a retry budget and a start delay.
func (s *Store) EnqueueWith(ctx context.Context, kind, dedupeKey string, payload any, o EnqueueOptions) (id int64, created bool, err error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return 0, false, err
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = 3
	}
	err = s.Tx(ctx, func(q *db.Queries) error {
		key := dedupeKey
		j, err := q.GetActiveJobByDedupeKey(ctx, key)
		if err == nil && o.FollowRunning && j.State == "running" {
			key = dedupeKey + FollowUpSuffix
			j, err = q.GetActiveJobByDedupeKey(ctx, key)
		}
		if err == nil {
			id = j.ID
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := s.Clock()
		id, err = q.InsertJob(ctx, db.InsertJobParams{Kind: kind, DedupeKey: key, Payload: string(b), MaxAttempts: o.MaxAttempts,
			RunAfter: FormatTime(now.Add(o.Delay)), CreatedAt: FormatTime(now), UpdatedAt: FormatTime(now)})
		created = err == nil
		return err
	})
	return id, created, err
}

// RequeueExpired puts every running job whose lease has expired back in the
// queue, and fails those with no attempt left. A worker calls it at start-up
// so that jobs orphaned by a crash do not wait for a lease to be claimed.
func (s *Store) RequeueExpired(ctx context.Context) (requeued, failed int64, err error) {
	err = s.Tx(ctx, func(q *db.Queries) error {
		now := s.Now()
		if failed, err = q.FailExhaustedJobs(ctx, NullString(now)); err != nil {
			return err
		}
		requeued, err = q.RequeueExpiredJobs(ctx, now)
		return err
	})
	return requeued, failed, err
}

// ErrJobState reports that a job is not in a state the request applies to.
var ErrJobState = errors.New("store: job is not in a state that allows this")

// CancelJob cancels a queued or running job. A running job's worker loses
// its lease: its next heartbeat or completion is rejected as stale.
func (s *Store) CancelJob(ctx context.Context, id int64) error {
	n, err := s.q.CancelJob(ctx, db.CancelJobParams{Now: NullString(s.Now()), ID: id})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrJobState
	}
	return nil
}

// RetryJob queues a failed or cancelled job again with a fresh attempt
// budget. It fails with ErrJobState when the job is in another state or when
// an active job already holds its dedupe key.
func (s *Store) RetryJob(ctx context.Context, id int64) error {
	return s.Tx(ctx, func(q *db.Queries) error {
		j, err := q.GetJob(ctx, id)
		if err != nil {
			return err
		}
		if _, err := q.GetActiveJobByDedupeKey(ctx, j.DedupeKey); err == nil {
			return ErrJobState
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		n, err := q.RetryJob(ctx, db.RetryJobParams{Now: s.Now(), ID: id})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrJobState
		}
		return nil
	})
}

// FailJobPermanent records a failure that a retry cannot fix: the job is
// failed at once, whatever attempts remain. A stale lease is rejected.
func (s *Store) FailJobPermanent(ctx context.Context, l *Lease, cause error) error {
	now := s.Now()
	n, err := s.q.FailJob(ctx, db.FailJobParams{State: "failed", LastError: cause.Error(), RunAfter: now, FinishedAt: NullString(now), UpdatedAt: now, ID: l.JobID, LeaseEpoch: l.Epoch})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: job %d epoch %d", ErrStaleLease, l.JobID, l.Epoch)
	}
	return nil
}
