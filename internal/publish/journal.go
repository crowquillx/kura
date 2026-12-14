package publish

import (
	"fmt"
	"sort"
	"sync"
)

// Journal records intent before each filesystem change. The caller implements
// it on its database; MemJournal is the reference implementation.
//
// Every call but Fail takes a batch, so a database journal can settle many
// ops in one transaction. Apply begins and commits link ops in batches; see
// applier.stageAhead for why that is safe.
//
// Contract:
//   - Begin durably stores the ops as pending, all or none, and returns their
//     IDs in order.
//   - Commit marks the ops done and, in the same transaction, applies their
//     effects to the Owned manifest in order (Owned.Record), all or none.
//     Each op carries the ID Begin returned. After a crash, an op whose
//     Commit did not finish must still be returned by Pending.
//   - Discard deletes pending ops that were begun and never attempted. It
//     must not change the manifest.
//   - Fail marks the op as not done. It must not change the manifest.
//   - Pending returns every op that was begun and neither committed, failed
//     nor discarded, oldest first, with ID set.
type Journal interface {
	Begin(ops []Op) (ids []int64, err error)
	Commit(ops []Op) error
	Discard(ids []int64) error
	Fail(id int64, cause error) error
	Pending() ([]Op, error)
}

// MemJournal is an in-memory Journal that also maintains the Owned manifest
// the way a database-backed journal must. It is safe for concurrent use.
type MemJournal struct {
	mu        sync.Mutex
	next      int64
	pending   map[int64]Op
	owned     Owned
	committed []Op
	failed    []Op
}

// NewMemJournal starts from a copy of the given manifest.
func NewMemJournal(owned Owned) *MemJournal {
	return &MemJournal{pending: map[int64]Op{}, owned: owned.Clone()}
}

func (j *MemJournal) Begin(ops []Op) ([]int64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	ids := make([]int64, len(ops))
	for i, op := range ops {
		j.next++
		op.ID = j.next
		op.Content = nil // a journal does not need the body
		j.pending[op.ID] = op
		ids[i] = op.ID
	}
	return ids, nil
}

func (j *MemJournal) Commit(ops []Op) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.allPending(opIDs(ops)); err != nil {
		return err
	}
	for _, op := range ops {
		delete(j.pending, op.ID)
		op.Content = nil
		j.owned.Record(op)
		j.committed = append(j.committed, op)
	}
	return nil
}

func (j *MemJournal) Discard(ids []int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.allPending(ids); err != nil {
		return err
	}
	for _, id := range ids {
		delete(j.pending, id)
	}
	return nil
}

// allPending checks a batch before any of it is applied, so a batch call is
// all or none, like a transaction.
func (j *MemJournal) allPending(ids []int64) error {
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if _, ok := j.pending[id]; !ok || seen[id] {
			return fmt.Errorf("publish: journal op %d is not pending", id)
		}
		seen[id] = true
	}
	return nil
}

func opIDs(ops []Op) []int64 {
	ids := make([]int64, len(ops))
	for i, op := range ops {
		ids[i] = op.ID
	}
	return ids
}

func (j *MemJournal) Fail(id int64, cause error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	op, ok := j.pending[id]
	if !ok {
		return fmt.Errorf("publish: journal op %d is not pending", id)
	}
	delete(j.pending, id)
	j.failed = append(j.failed, op)
	return nil
}

func (j *MemJournal) Pending() ([]Op, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]Op, 0, len(j.pending))
	for _, op := range j.pending {
		out = append(out, op)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out, nil
}

// Owned returns a copy of the manifest as of the last Commit.
func (j *MemJournal) Owned() Owned {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.owned.Clone()
}

// Committed returns the ops committed so far, in order.
func (j *MemJournal) Committed() []Op {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Op(nil), j.committed...)
}

// Failed returns the ops marked failed so far, in order.
func (j *MemJournal) Failed() []Op {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Op(nil), j.failed...)
}
