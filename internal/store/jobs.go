package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
}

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
		j, err := q.GetActiveJobByDedupeKey(ctx, dedupeKey)
		if err == nil {
			id = j.ID
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := s.Clock()
		id, err = q.InsertJob(ctx, db.InsertJobParams{Kind: kind, DedupeKey: dedupeKey, Payload: string(b), MaxAttempts: o.MaxAttempts,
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
