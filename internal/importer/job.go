package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// JobKind is the jobs.kind of a scan of one library root. The command
// line's import and the server's scheduled and requested scans are the same
// kind with the same dedupe key, so two of them never run on one root at
// once, whoever queued them.
const JobKind = "scan_root"

// LeaseTTL is how long an import lease lasts between heartbeats.
const LeaseTTL = 2 * time.Minute

// JobPayload is the payload of a scan job. RootID is authoritative; Root is
// the name at the time the job was queued, kept for people reading the row.
type JobPayload struct {
	RootID int64  `json:"root_id"`
	Root   string `json:"root"`
}

// DedupeKey is the jobs.dedupe_key of a scan of one storage root.
func DedupeKey(rootID int64) string { return fmt.Sprintf("%s:%d", JobKind, rootID) }

// ErrJobTaken reports that the job this process queued is being run by
// another worker (a running server), or that another scan of the same root
// was already queued or running.
var ErrJobTaken = errors.New("importer: the scan job is held by another worker")

// Enqueue queues a scan of a library root. created is false when one is
// already queued or running; its ID is returned.
func (e *Engine) Enqueue(ctx context.Context, rootName string) (jobID int64, created bool, err error) {
	root, err := e.Store.Q().GetStorageRootByName(ctx, rootName)
	if err != nil {
		return 0, false, fmt.Errorf("importer: storage root %q: %w", rootName, err)
	}
	if root.Kind != "library" {
		return 0, false, fmt.Errorf("importer: %q is not a library storage root", rootName)
	}
	return e.Store.Enqueue(ctx, JobKind, DedupeKey(root.ID), JobPayload{RootID: root.ID, Root: root.Name})
}

// RunJob leases one queued scan job by its ID and runs it in this process.
// It returns ErrJobTaken when the job cannot be leased: a server's worker
// took it first, or it was never this process's to run. Every write of the
// job's outcome is fenced by the lease epoch, so a worker whose lease was
// taken over cannot mark the job done.
func (e *Engine) RunJob(ctx context.Context, owner string, jobID int64) (Report, error) {
	lease, err := e.Store.LeaseJobByID(ctx, jobID, owner, LeaseTTL)
	if err != nil {
		return Report{}, err
	}
	if lease == nil {
		return Report{}, fmt.Errorf("%w (job %d)", ErrJobTaken, jobID)
	}
	var p JobPayload
	if err := json.Unmarshal([]byte(lease.Payload), &p); err != nil {
		cause := fmt.Errorf("bad payload: %w", err)
		return Report{}, errors.Join(cause, e.Store.FailJobPermanent(ctx, lease, cause))
	}
	if p.RootID != 0 {
		// The name may have changed since the job was queued.
		root, err := e.Store.Q().GetStorageRoot(ctx, p.RootID)
		if err != nil {
			cause := fmt.Errorf("storage root %d: %w", p.RootID, err)
			return Report{}, errors.Join(cause, e.Store.FailJobPermanent(ctx, lease, cause))
		}
		p.Root = root.Name
	}
	run := *e
	run.Beat = func(ctx context.Context) error { return e.Store.Heartbeat(ctx, lease, LeaseTTL) }
	rep, runErr := run.Run(ctx, p.Root, lease.JobID)
	if runErr != nil {
		if err := e.Store.FailJob(ctx, lease, runErr, time.Minute); err != nil {
			return rep, fmt.Errorf("%w (and recording the failure: %v)", runErr, err)
		}
		return rep, runErr
	}
	return rep, e.Store.CompleteJob(ctx, lease, rep)
}
