package publish

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"syscall"

	"github.com/crowquillx/kura/internal/fsmeta"
)

// RecoverReport lists what Recover decided.
type RecoverReport struct {
	// Committed are pending ops whose effect was found on disk; they are now
	// committed, so the manifest includes them.
	Committed []Op
	// Failed are pending ops whose effect was not on disk; they are now
	// marked failed and the next Plan will produce them again if still wanted.
	Failed []Op
	// TempsRemoved are the leftover temporary entries deleted, as absolute
	// paths.
	TempsRemoved []string
}

// Recover resolves the journal after a crash. For each pending op it inspects
// the library tree (metadata only) and either commits it, when its effect is
// fully on disk, or marks it failed. It then deletes leftover temporary
// entries in the directories those ops touched. It never redoes or undoes a
// change itself: every op is a single atomic rename, symlink, unlink, mkdir
// or rmdir, so each one either happened or did not, and the next Plan covers
// whatever is still missing.
//
// Recover is idempotent. Call it at startup, before Plan. If it returns an
// error, the ops it could not judge are still pending and it can be run again.
func (p *Publisher) Recover(ctx context.Context, j Journal) (RecoverReport, error) {
	var rep RecoverReport
	pending, err := j.Pending()
	if err != nil {
		return rep, fmt.Errorf("publish: journal: %w", err)
	}
	if len(pending) == 0 {
		return rep, nil
	}
	m, err := p.newMutator(ctx, nil)
	if err != nil {
		return rep, err
	}
	defer m.close()

	var errs []error
	dirs := map[string]bool{}
	for _, op := range pending {
		if err := p.validateRecorded(op); err != nil {
			// Not ours to interpret; never touch the disk for it.
			if jerr := j.Fail(op.ID, err); jerr != nil {
				return rep, fmt.Errorf("publish: journal fail: %w", jerr)
			}
			rep.Failed = append(rep.Failed, op)
			continue
		}
		dirs[parentRel(op.RelPath)] = true
		if op.OldRelPath != "" {
			dirs[parentRel(op.OldRelPath)] = true
		}
		done, err := p.completed(ctx, op)
		if err != nil {
			errs = append(errs, fmt.Errorf("publish: cannot judge %s: %w", op, err))
			continue
		}
		if done {
			if err := j.Commit([]Op{op}); err != nil {
				return rep, fmt.Errorf("publish: journal commit: %w", err)
			}
			rep.Committed = append(rep.Committed, op)
		} else {
			if err := j.Fail(op.ID, errors.New("not completed before the crash")); err != nil {
				return rep, fmt.Errorf("publish: journal fail: %w", err)
			}
			rep.Failed = append(rep.Failed, op)
		}
	}
	for _, dir := range sortedKeys(dirs) {
		removed, err := p.cleanTempsIn(ctx, m, dir)
		rep.TempsRemoved = append(rep.TempsRemoved, removed...)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return rep, errors.Join(errs...)
}

// validateRecorded checks an op that came back from the journal.
func (p *Publisher) validateRecorded(op Op) error {
	if op.Root != p.root {
		return fmt.Errorf("%w: op belongs to root %q", ErrInvalidPlan, op.Root)
	}
	if err := ValidRelPath(op.RelPath); err != nil {
		return err
	}
	if op.Kind == OpMoveLink {
		return ValidRelPath(op.OldRelPath)
	}
	return nil
}

// isAbsent reports whether an error says that nothing is at a path, a parent
// that is not a directory included.
func isAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// completed reports whether the effect of a pending op is on disk.
func (p *Publisher) completed(ctx context.Context, op Op) (bool, error) {
	absent := func(rel string) (bool, error) {
		_, err := p.fs.Lstat(ctx, p.abs(rel))
		if isAbsent(err) {
			return true, nil
		}
		return false, err
	}
	switch op.Kind {
	case OpMkdir:
		in, err := p.fs.Lstat(ctx, p.abs(op.RelPath))
		if isAbsent(err) {
			return false, nil
		}
		return err == nil && in.Type == fsmeta.TypeDir, err
	case OpRmdirEmpty, OpRemoveLink, OpRemoveFile:
		return absent(op.RelPath)
	case OpCreateLink, OpRetargetLink:
		st, cur, err := p.linkAt(ctx, op.RelPath)
		return err == nil && st == atLink && cur == op.Target, err
	case OpMoveLink:
		st, cur, err := p.linkAt(ctx, op.RelPath)
		if err != nil || st != atLink || cur != op.Target {
			return false, err
		}
		return absent(op.OldRelPath)
	case OpWriteFile:
		in, err := p.fs.Lstat(ctx, p.abs(op.RelPath))
		if isAbsent(err) {
			return false, nil
		}
		if err != nil || in.Type != fsmeta.TypeFile || in.Size != op.Size {
			return false, err
		}
		// The rename gave the path a new inode. The same inode as before
		// means the old file is still there.
		return !op.HadPrev || in.Ino != op.PrevIno || in.Dev != op.PrevDev, nil
	}
	return false, nil
}

func (p *Publisher) cleanTempsIn(ctx context.Context, m *mutator, dir string) ([]string, error) {
	entries, err := p.fs.ReadDir(ctx, p.abs(dir))
	if isAbsent(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var removed []string
	var errs []error
	for _, e := range entries {
		if !strings.HasPrefix(e.Name, TempPrefix) || e.Type == fsmeta.TypeDir {
			continue
		}
		rel := path.Join(dir, e.Name)
		if err := m.unlinkTemp(rel); err != nil {
			errs = append(errs, err)
			continue
		}
		removed = append(removed, p.abs(rel))
	}
	return removed, errors.Join(errs...)
}

// CleanTemps walks the whole library root and deletes every leftover
// temporary entry. Recover already cleans the directories of pending ops;
// this is the full sweep for a periodic repair. It does not follow symlinks.
func (p *Publisher) CleanTemps(ctx context.Context) ([]string, error) {
	m, err := p.newMutator(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer m.close()
	var removed []string
	var errs []error
	stack := []string{""}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := p.fs.ReadDir(ctx, p.abs(dir))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range entries {
			if e.Type == fsmeta.TypeDir {
				if dir == "" {
					stack = append(stack, e.Name)
				} else {
					stack = append(stack, dir+"/"+e.Name)
				}
			}
		}
		got, err := p.cleanTempsIn(ctx, m, dir)
		removed = append(removed, got...)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return removed, errors.Join(errs...)
}
