package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// JobKind is the jobs.kind of an import.
const JobKind = "import"

// LeaseTTL is how long an import lease lasts between heartbeats.
const LeaseTTL = 2 * time.Minute

type jobPayload struct {
	Root string `json:"root"`
}

// DedupeKey is the jobs.dedupe_key of an import of one storage root, so two
// imports of the same root never run at once.
func DedupeKey(rootName string) string { return "import:root:" + rootName }

// Enqueue queues an import of a library root. created is false when one is
// already queued or running; its ID is returned.
func (e *Engine) Enqueue(ctx context.Context, rootName string) (jobID int64, created bool, err error) {
	return e.Store.Enqueue(ctx, JobKind, DedupeKey(rootName), jobPayload{Root: rootName})
}

// RunQueued leases and runs import jobs until none is runnable. Every write
// of a job's outcome is fenced by the lease epoch, so a worker whose lease
// was taken over cannot mark the job done.
func (e *Engine) RunQueued(ctx context.Context, owner string) ([]Report, error) {
	var reports []Report
	for {
		lease, err := e.Store.LeaseJob(ctx, JobKind, owner, LeaseTTL)
		if err != nil || lease == nil {
			return reports, err
		}
		var p jobPayload
		if err := json.Unmarshal([]byte(lease.Payload), &p); err != nil {
			return reports, e.Store.FailJob(ctx, lease, fmt.Errorf("bad payload: %w", err), 0)
		}
		run := *e
		run.Beat = func(ctx context.Context) error { return e.Store.Heartbeat(ctx, lease, LeaseTTL) }
		rep, runErr := run.Run(ctx, p.Root, lease.JobID)
		if runErr != nil {
			if err := e.Store.FailJob(ctx, lease, runErr, time.Minute); err != nil {
				return reports, fmt.Errorf("%w (and recording the failure: %v)", runErr, err)
			}
			return reports, runErr
		}
		if err := e.Store.CompleteJob(ctx, lease, rep); err != nil {
			return reports, err
		}
		reports = append(reports, rep)
	}
}
