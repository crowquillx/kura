package publish

import (
	"fmt"
	"sort"
	"sync"
)

// Journal records intent before each filesystem change. The caller implements
// it on its database; MemJournal is the reference implementation.
//
// Contract:
//   - Begin durably stores the op as pending and returns its ID.
//   - Commit marks the op done and, in the same transaction, applies its
//     effect to the Owned manifest (Owned.Record). After a crash, an op whose
//     Commit did not finish must still be returned by Pending.
//   - Fail marks the op as not done. It must not change the manifest.
//   - Pending returns every op that was begun and neither committed nor
//     failed, oldest first, with ID set.
type Journal interface {
	Begin(op Op) (id int64, err error)
	Commit(id int64) error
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

func (j *MemJournal) Begin(op Op) (int64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.next++
	op.ID = j.next
	op.Content = nil // a journal does not need the body
	j.pending[op.ID] = op
	return op.ID, nil
}

func (j *MemJournal) Commit(id int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	op, ok := j.pending[id]
	if !ok {
		return fmt.Errorf("publish: journal op %d is not pending", id)
	}
	delete(j.pending, id)
	j.owned.Record(op)
	j.committed = append(j.committed, op)
	return nil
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
