package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
)

// Journal implements publish.Journal for one presentation. Commit applies the
// operation to published_links, published_files and published_dirs in the
// same transaction that marks it committed, so the owned manifest can never
// be ahead of or behind the journal.
type Journal struct {
	s      *Store
	presID int64
	ctx    context.Context
}

var _ publish.Journal = (*Journal)(nil)

// Journal returns the journal of a presentation. The context bounds every
// call made through it; publish.Journal itself carries none.
func (s *Store) Journal(ctx context.Context, presentationID int64) *Journal {
	return &Journal{s: s, presID: presentationID, ctx: ctx}
}

// Begin stores the ops as pending, in one transaction, and returns their IDs.
// The stored op has no ID: Pending takes it from the row.
func (j *Journal) Begin(ops []publish.Op) ([]int64, error) {
	ids := make([]int64, 0, len(ops))
	err := j.s.Tx(j.ctx, func(q *db.Queries) error {
		now := j.s.Now()
		for _, op := range ops {
			op.ID, op.Content = 0, nil
			b, err := json.Marshal(op)
			if err != nil {
				return err
			}
			id, err := q.InsertJournalOp(j.ctx, db.InsertJournalOpParams{PresentationID: j.presID, Op: string(b), BegunAt: now})
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// settleCtx is the context of the calls that record what already happened on
// disk. They are not abandoned when the publish is cancelled: a change that
// was made should reach the manifest now, not wait for the next Recover.
func (j *Journal) settleCtx() context.Context { return context.WithoutCancel(j.ctx) }

// Commit marks the ops done and records their effects in the owned manifest,
// all in one transaction.
func (j *Journal) Commit(ops []publish.Op) error {
	ctx := j.settleCtx()
	return j.s.Tx(ctx, func(q *db.Queries) error {
		now := NullString(j.s.Now())
		for _, op := range ops {
			if err := j.record(ctx, q, op); err != nil {
				return err
			}
			n, err := q.FinishJournalOp(ctx, db.FinishJournalOpParams{State: "committed", FinishedAt: now, ID: op.ID, PresentationID: j.presID})
			if err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("store: journal op %d is not pending", op.ID)
			}
		}
		return nil
	})
}

// Discard deletes pending ops that were begun and never attempted, all in one
// transaction. The manifest is not changed.
func (j *Journal) Discard(ids []int64) error {
	ctx := j.settleCtx()
	return j.s.Tx(ctx, func(q *db.Queries) error {
		for _, id := range ids {
			n, err := q.DiscardJournalOp(ctx, db.DiscardJournalOpParams{ID: id, PresentationID: j.presID})
			if err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("store: journal op %d is not pending", id)
			}
		}
		return nil
	})
}

// record mirrors publish.Owned.Record in SQL.
func (j *Journal) record(ctx context.Context, q *db.Queries, op publish.Op) error {
	p := j.presID
	upsertLink := func() error {
		return q.UpsertPublishedLink(ctx, db.UpsertPublishedLinkParams{PresentationID: p, RelPath: op.RelPath, Key: op.Key, Target: op.Target})
	}
	switch op.Kind {
	case publish.OpMkdir:
		return q.UpsertPublishedDir(ctx, db.UpsertPublishedDirParams{PresentationID: p, RelPath: op.RelPath})
	case publish.OpRmdirEmpty:
		return q.DeletePublishedDir(ctx, db.DeletePublishedDirParams{PresentationID: p, RelPath: op.RelPath})
	case publish.OpCreateLink, publish.OpRetargetLink:
		return upsertLink()
	case publish.OpMoveLink:
		if err := q.DeletePublishedLink(ctx, db.DeletePublishedLinkParams{PresentationID: p, RelPath: op.OldRelPath}); err != nil {
			return err
		}
		return upsertLink()
	case publish.OpRemoveLink:
		return q.DeletePublishedLink(ctx, db.DeletePublishedLinkParams{PresentationID: p, RelPath: op.RelPath})
	case publish.OpWriteFile:
		return q.UpsertPublishedFile(ctx, db.UpsertPublishedFileParams{PresentationID: p, RelPath: op.RelPath, Key: op.Key, Checksum: op.Sum, Size: op.Size})
	case publish.OpRemoveFile:
		return q.DeletePublishedFile(ctx, db.DeletePublishedFileParams{PresentationID: p, RelPath: op.RelPath})
	}
	return fmt.Errorf("store: journal op %d has unknown kind %q", op.ID, op.Kind)
}

// Fail marks the op as not done. The manifest is not changed.
func (j *Journal) Fail(id int64, cause error) error {
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	n, err := j.s.q.FinishJournalOp(j.settleCtx(), db.FinishJournalOpParams{State: "failed", Error: msg, FinishedAt: NullString(j.s.Now()), ID: id, PresentationID: j.presID})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("store: journal op %d is not pending", id)
	}
	return nil
}

// Pending returns the ops that were begun and neither committed nor failed.
func (j *Journal) Pending() ([]publish.Op, error) {
	rows, err := j.s.q.ListPendingJournalOps(j.ctx, j.presID)
	if err != nil {
		return nil, err
	}
	out := make([]publish.Op, 0, len(rows))
	for _, r := range rows {
		var op publish.Op
		if err := json.Unmarshal([]byte(r.Op), &op); err != nil {
			return nil, fmt.Errorf("store: journal op %d: %w", r.ID, err)
		}
		op.ID = r.ID
		out = append(out, op)
	}
	return out, nil
}

// Owned loads the owned manifest of a presentation.
func (s *Store) Owned(ctx context.Context, presentationID int64) (publish.Owned, error) {
	o := publish.NewOwned()
	links, err := s.q.ListPublishedLinks(ctx, presentationID)
	if err != nil {
		return o, err
	}
	for _, l := range links {
		o.Links[l.RelPath] = publish.OwnedLink{Key: l.Key, Target: l.Target}
	}
	files, err := s.q.ListPublishedFiles(ctx, presentationID)
	if err != nil {
		return o, err
	}
	for _, f := range files {
		o.Files[f.RelPath] = publish.OwnedFile{Key: f.Key, Sum: f.Checksum, Size: f.Size}
	}
	dirs, err := s.q.ListPublishedDirs(ctx, presentationID)
	if err != nil {
		return o, err
	}
	for _, d := range dirs {
		o.Dirs[d] = struct{}{}
	}
	return o, nil
}
