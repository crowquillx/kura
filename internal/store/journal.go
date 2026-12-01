package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

// Begin stores the op as pending and returns its ID.
func (j *Journal) Begin(op publish.Op) (int64, error) {
	var id int64
	err := j.s.Tx(j.ctx, func(q *db.Queries) error {
		op.Content = nil
		b, err := json.Marshal(op)
		if err != nil {
			return err
		}
		id, err = q.InsertJournalOp(j.ctx, db.InsertJournalOpParams{PresentationID: j.presID, Op: string(b), BegunAt: j.s.Now()})
		if err != nil {
			return err
		}
		op.ID = id
		if b, err = json.Marshal(op); err != nil {
			return err
		}
		return q.SetJournalOpJSON(j.ctx, db.SetJournalOpJSONParams{Op: string(b), ID: id})
	})
	return id, err
}

// Commit marks the op done and records its effect in the owned manifest.
func (j *Journal) Commit(id int64) error {
	return j.s.Tx(j.ctx, func(q *db.Queries) error {
		raw, err := q.GetPendingJournalOp(j.ctx, db.GetPendingJournalOpParams{ID: id, PresentationID: j.presID})
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: journal op %d is not pending", id)
		}
		if err != nil {
			return err
		}
		var op publish.Op
		if err := json.Unmarshal([]byte(raw), &op); err != nil {
			return fmt.Errorf("store: journal op %d: %w", id, err)
		}
		if err := j.record(q, op); err != nil {
			return err
		}
		n, err := q.FinishJournalOp(j.ctx, db.FinishJournalOpParams{State: "committed", FinishedAt: NullString(j.s.Now()), ID: id, PresentationID: j.presID})
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("store: journal op %d is not pending", id)
		}
		return nil
	})
}

// record mirrors publish.Owned.Record in SQL.
func (j *Journal) record(q *db.Queries, op publish.Op) error {
	ctx, p := j.ctx, j.presID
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
	n, err := j.s.q.FinishJournalOp(j.ctx, db.FinishJournalOpParams{State: "failed", Error: msg, FinishedAt: NullString(j.s.Now()), ID: id, PresentationID: j.presID})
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
