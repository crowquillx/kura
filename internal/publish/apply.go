package publish

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/crowquillx/kura/internal/fsmeta"
)

// Outcome is what happened to one operation.
type Outcome string

const (
	// OutcomeDone: the op is committed in the journal. Changed tells whether
	// the filesystem had to change or was already in the wanted state.
	OutcomeDone Outcome = "done"
	// OutcomeSkipped: nothing was done and nothing is wrong (dry run, gate,
	// unhealthy mount, directory not empty, directory already exists, content
	// that could not be read).
	OutcomeSkipped Outcome = "skipped"
	// OutcomeDrifted: the entry is not in the state Kura recorded, so it was
	// left alone.
	OutcomeDrifted Outcome = "drifted"
	// OutcomeFailed: the op was attempted or checked and could not be done.
	OutcomeFailed Outcome = "failed"
)

// OpResult is the outcome of one operation.
type OpResult struct {
	Op      Op
	Outcome Outcome
	Changed bool // the filesystem was modified
	Detail  string
	Err     error
}

// Counts totals the outcomes.
type Counts struct {
	Done, Skipped, Drifted, Failed int
	Changed                        int // ops that modified the filesystem
}

// ChangedDir is a directory a media server should rescan.
type ChangedDir struct {
	Rel string // relative to the library root; "." is the root itself
	Abs string
}

// Result reports an Apply.
type Result struct {
	Ops    []OpResult
	Counts Counts
	// ChangedDirs is the smallest set of directories that covers every
	// change: the parent of each changed link or file, and each created or
	// removed directory itself, with any directory dropped when one of its
	// ancestors is already listed.
	ChangedDirs []ChangedDir
	DryRun      bool
	// Warnings are non-fatal problems, such as a failed directory fsync.
	Warnings []string
	// RemovalsRefused counts the remove_link ops the mass-removal gate
	// refused while the rest of the plan was applied; Gate says why.
	RemovalsRefused int
	Gate            string
}

// StepKind names one journal call or one filesystem mutation.
type StepKind string

const (
	StepJournalBegin  StepKind = "journal.begin"
	StepJournalCommit StepKind = "journal.commit"
	StepJournalFail   StepKind = "journal.fail"
	// StepJournalDiscard deletes ops that were begun ahead and not attempted.
	StepJournalDiscard StepKind = "journal.discard"
	StepMkdir          StepKind = "fs.mkdir"
	StepSymlink        StepKind = "fs.symlink"
	StepRename         StepKind = "fs.rename"
	StepUnlink         StepKind = "fs.unlink"
	StepRmdir          StepKind = "fs.rmdir"
	StepWriteTemp      StepKind = "fs.write_temp"
)

// Step describes the step that is about to run. Path is the absolute path a
// filesystem step mutates; NewPath is the destination of a rename.
type Step struct {
	Kind    StepKind
	Path    string
	NewPath string
}

// Options controls one Apply.
type Options struct {
	// DryRun returns every op as skipped and changes nothing.
	DryRun bool
	// MaxRemoveFraction is the mass-removal gate: when the plan removes
	// more than this share of the owned links, the removals are refused.
	// 0 means 0.2. By default only the removals are refused (each is
	// skipped with the detail "remove-fraction gate", and so is any op on a
	// path such a removal would have freed); everything else is applied,
	// so one bad observation cannot freeze every create and retarget. The
	// refused removals are counted in Result.RemovalsRefused.
	MaxRemoveFraction float64
	// WholePlanGate makes the gate refuse the whole plan, before any
	// change, with ErrTooManyRemovals. For explicit layout actions (a
	// conversion, a renumbering), where a person previewed the plan and
	// half of it would be worse than none.
	WholePlanGate bool
	// Force disables the MaxRemoveFraction gate.
	Force bool
	// ExpectedRemovals is the number of links a person asked to take away
	// (the links to the files of an acquisition they removed). The gate
	// counts only the removals beyond it.
	ExpectedRemovals int
	// NoDirSync skips the fsync of changed directories at the end of Apply.
	// Sidecar contents are always fsynced before their rename.
	NoDirSync bool
	// JournalBatch is the most ops one journal call begins, and the number of
	// finished ops Apply collects before it commits them in one call. 0 means
	// 256. 1 begins and commits every op on its own.
	JournalBatch int
	// StepHook, when set, is called before every journal call and every
	// filesystem mutation. If it returns an error, Apply stops at once, as a
	// crash would: no cleanup, no journal update. It exists for fault
	// injection and for auditing.
	StepHook func(Step) error
}

type abortError struct{ cause error }

func (e *abortError) Error() string { return ErrAborted.Error() + ": " + e.cause.Error() }
func (e *abortError) Unwrap() []error {
	return []error{ErrAborted, e.cause}
}

func isAbort(err error) bool {
	var a *abortError
	return errors.As(err, &a)
}

// mutator is the only code that changes the filesystem. Every change goes
// through guard, and through an os.Root opened on the library root, which
// makes the kernel refuse any path that resolves outside it.
type mutator struct {
	p        *Publisher
	ctx      context.Context
	root     *os.Root
	hook     func(Step) error
	realDirs map[string]bool
}

func (p *Publisher) newMutator(ctx context.Context, hook func(Step) error) (*mutator, error) {
	root, err := os.OpenRoot(p.root) //kura:allow-content-io directory handle on the library root; confines every mutation
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	return &mutator{p: p, ctx: ctx, root: root, hook: hook, realDirs: map[string]bool{}}, nil
}

func (m *mutator) close() { m.root.Close() }

// guard is the single gate for mutations. It returns the absolute path for
// rel after checking that rel is a clean relative path, that the result lies
// strictly inside the library root and outside every allowed target prefix,
// and that every parent directory is a real directory, not a symlink.
//
// Parents proven real are remembered for the length of one Apply; os.Root
// still enforces containment in the kernel on every call.
func (m *mutator) guard(rel string) (string, error) {
	if err := relSyntax(rel); err != nil {
		return "", err
	}
	abs := m.p.abs(rel)
	if filepath.Clean(abs) != abs || abs == m.p.root || !within(abs, m.p.root) {
		return "", fmt.Errorf("%w: %q", ErrOutsideRoot, abs)
	}
	for _, a := range m.p.cfg.AllowedTargets {
		if within(abs, a) {
			return "", fmt.Errorf("%w: %q is inside target prefix %q", ErrOutsideRoot, abs, a)
		}
	}
	for _, dir := range ancestors(rel) {
		if m.realDirs[dir] {
			continue
		}
		in, err := m.p.fs.Lstat(m.ctx, m.p.abs(dir))
		if err != nil {
			return "", err
		}
		if in.Type != fsmeta.TypeDir {
			return "", fmt.Errorf("%w: %q is a %s", ErrSymlinkParent, m.p.abs(dir), in.Type)
		}
		m.realDirs[dir] = true
	}
	return abs, nil
}

func (m *mutator) step(s Step) error {
	if m.hook == nil {
		return nil
	}
	if err := m.hook(s); err != nil {
		return &abortError{cause: err}
	}
	return nil
}

func (m *mutator) mkdir(rel string) error {
	abs, err := m.guard(rel)
	if err != nil {
		return err
	}
	if err := m.step(Step{Kind: StepMkdir, Path: abs}); err != nil {
		return err
	}
	return m.root.Mkdir(rel, m.p.cfg.DirMode)
}

func (m *mutator) symlink(target, rel string) error {
	if _, err := m.p.validTarget(target); err != nil {
		return err
	}
	abs, err := m.guard(rel)
	if err != nil {
		return err
	}
	if err := m.step(Step{Kind: StepSymlink, Path: abs}); err != nil {
		return err
	}
	return m.root.Symlink(target, rel)
}

func (m *mutator) rename(oldRel, newRel string) error {
	oldAbs, err := m.guard(oldRel)
	if err != nil {
		return err
	}
	newAbs, err := m.guard(newRel)
	if err != nil {
		return err
	}
	if err := m.step(Step{Kind: StepRename, Path: oldAbs, NewPath: newAbs}); err != nil {
		return err
	}
	return m.root.Rename(oldRel, newRel)
}

// unlinkLink removes a symlink after checking, immediately before the
// unlink, that it still points at the target Kura recorded.
func (m *mutator) unlinkLink(rel, wantTarget string) error {
	abs, err := m.guard(rel)
	if err != nil {
		return err
	}
	cur, err := m.p.fs.Readlink(m.ctx, abs)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDrifted, err)
	}
	if cur != wantTarget {
		return fmt.Errorf("%w: link points at %q, recorded %q", ErrDrifted, cur, wantTarget)
	}
	return m.remove(StepUnlink, rel, abs)
}

// unlinkFile removes a regular file after checking its type and size.
func (m *mutator) unlinkFile(rel string, wantSize int64) error {
	abs, err := m.guard(rel)
	if err != nil {
		return err
	}
	in, err := m.p.fs.Lstat(m.ctx, abs)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDrifted, err)
	}
	if in.Type != fsmeta.TypeFile || in.Size != wantSize {
		return fmt.Errorf("%w: %s of %d bytes, recorded a file of %d", ErrDrifted, in.Type, in.Size, wantSize)
	}
	return m.remove(StepUnlink, rel, abs)
}

// unlinkTemp removes one of the publisher's own temporary entries.
func (m *mutator) unlinkTemp(rel string) error {
	abs, err := m.guard(rel)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(filepath.Base(rel), TempPrefix) {
		return fmt.Errorf("%w: %q is not a temporary name", ErrInvalidPath, rel)
	}
	in, err := m.p.fs.Lstat(m.ctx, abs)
	if err != nil {
		return err
	}
	if in.Type == fsmeta.TypeDir {
		return fmt.Errorf("%w: temporary name %q is a directory", ErrDrifted, rel)
	}
	return m.remove(StepUnlink, rel, abs)
}

func (m *mutator) rmdir(rel string) error {
	abs, err := m.guard(rel)
	if err != nil {
		return err
	}
	in, err := m.p.fs.Lstat(m.ctx, abs)
	if err != nil {
		return err
	}
	if in.Type != fsmeta.TypeDir {
		return fmt.Errorf("%w: %q is a %s, not a directory", ErrDrifted, rel, in.Type)
	}
	delete(m.realDirs, rel)
	return m.remove(StepRmdir, rel, abs)
}

// remove is reached only from the four checked removers above.
func (m *mutator) remove(kind StepKind, rel, abs string) error {
	if err := m.step(Step{Kind: kind, Path: abs}); err != nil {
		return err
	}
	return m.root.Remove(rel)
}

// writeTemp creates a new temporary file, writes content and fsyncs it.
func (m *mutator) writeTemp(rel string, content []byte) error {
	abs, err := m.guard(rel)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(filepath.Base(rel), TempPrefix) {
		return fmt.Errorf("%w: %q is not a temporary name", ErrInvalidPath, rel)
	}
	if err := m.step(Step{Kind: StepWriteTemp, Path: abs}); err != nil {
		return err
	}
	f, err := m.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, m.p.cfg.FileMode) //kura:allow-content-io write-only create of Kura's own sidecar temp file inside the library root
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// syncDir flushes a directory's entries to disk.
func (m *mutator) syncDir(rel string) error {
	name := "."
	if rel != "" {
		if _, err := m.guard(rel + "/x"); err != nil {
			return err
		}
		name = rel
	}
	d, err := m.root.Open(name) //kura:allow-content-io directory handle for fsync; a directory inside the library root, never a file
	if err != nil {
		return err
	}
	err = d.Sync()
	d.Close()
	return err
}

func tempName(rel string) string {
	name := TempPrefix + strconv.FormatUint(rand.Uint64(), 36)
	if dir := parentRel(rel); dir != "" {
		return dir + "/" + name
	}
	return name
}

const defaultJournalBatch = 256

type applier struct {
	p      *Publisher
	ctx    context.Context
	j      Journal
	m      *mutator
	health *healthCache
	res    *Result
	batch  int

	// cur is the plan index of the op exec is handling.
	cur int
	// ahead holds the journal IDs of ops begun before their turn, by plan
	// index.
	ahead map[int]int64
	// done are the ops whose change is made and whose commit waits for the
	// next flush; doneAt are their indexes in res.Ops.
	done   []Op
	doneAt []int
	// discard are ops begun ahead that exec did not journal.
	discard []int64
	// unread holds the replaceKey of every write skipped because its content
	// could not be read: the file it would have replaced stays. unreadWhy is
	// the first reason.
	unread    map[string]bool
	unreadN   int
	unreadWhy string
}

// stageable reports whether an op may be begun before its turn, together
// with the ops after it.
//
// Recover judges a pending op by what is on disk, and an op begun ahead may
// be pending after a crash without ever having been attempted. For these
// kinds Recover then decides what exec would have decided: with the effect
// absent the op fails, and with it present exec would have committed it too
// ("already present", "already current", "already moved", "already
// absent"). The one difference is a link op on a mount that is not healthy:
// exec skips it, and Recover may commit a link that is already as wanted.
//
// A mkdir is not stageable: exec skips a directory that already exists
// without owning it, and Recover would adopt it. Nor is a write: exec records
// the identity of the file it replaces just before Begin, and Recover needs
// it to tell the old file from the new one.
func stageable(op Op) bool {
	switch op.Kind {
	case OpCreateLink, OpRetargetLink, OpMoveLink, OpRemoveLink, OpRemoveFile, OpRmdirEmpty:
		return true
	}
	return false
}

// stageAhead begins, in one journal call, the stageable ops from plan index i
// on, up to the batch size, stopping at the first one that is not stageable.
// Ops the gate holds are left out: Apply skips them.
func (a *applier) stageAhead(ops []Op, i int, held func(Op) bool) error {
	var idx []int
	var batch []Op
	for k := i; k < len(ops) && len(batch) < a.batch; k++ {
		if !stageable(ops[k]) {
			break
		}
		if _, ok := a.ahead[k]; ok || held(ops[k]) {
			continue
		}
		idx = append(idx, k)
		batch = append(batch, ops[k])
	}
	if len(batch) == 0 {
		return nil
	}
	if err := a.m.step(Step{Kind: StepJournalBegin}); err != nil {
		return err
	}
	ids, err := a.j.Begin(batch)
	if err != nil {
		return fmt.Errorf("publish: journal begin: %w", err)
	}
	if len(ids) != len(batch) {
		return fmt.Errorf("publish: journal begin: %d IDs for %d ops", len(ids), len(batch))
	}
	for n, k := range idx {
		a.ahead[k] = ids[n]
	}
	return nil
}

// unstage moves the op begun ahead at plan index i, if exec did not journal
// it, to the ops to discard.
func (a *applier) unstage(i int) {
	if id, ok := a.ahead[i]; ok {
		delete(a.ahead, i)
		a.discard = append(a.discard, id)
	}
}

// flush commits the finished ops and discards the unattempted ones. When the
// commit fails, the ops stay pending for Recover and their results say so.
func (a *applier) flush() error {
	if len(a.done) > 0 {
		if err := a.m.step(Step{Kind: StepJournalCommit}); err != nil {
			return err
		}
		if err := a.j.Commit(a.done); err != nil {
			for _, k := range a.doneAt {
				r := &a.res.Ops[k]
				r.Outcome, r.Detail, r.Err = OutcomeFailed, "journal commit: "+err.Error(), err
			}
			return fmt.Errorf("publish: journal commit: %w", err)
		}
		a.done, a.doneAt = a.done[:0], a.doneAt[:0]
	}
	if len(a.discard) > 0 {
		if err := a.m.step(Step{Kind: StepJournalDiscard}); err != nil {
			return err
		}
		if err := a.j.Discard(a.discard); err != nil {
			return fmt.Errorf("publish: journal discard: %w", err)
		}
		a.discard = a.discard[:0]
	}
	return nil
}

// Apply executes a plan. For each operation it journals the intent, changes
// the filesystem, and commits. Intents are begun in batches ahead of their
// turn where that is safe (see stageable), and commits are collected and
// written in batches, so a large publish costs a few journal transactions
// per batch rather than two per operation. Operations that fail do not stop the run;
// Apply returns an error only when it could not run or had to stop: an
// invalid plan, the remove-fraction gate, pending journal entries, a journal
// failure, a cancelled context, or a StepHook abort. The Result is valid in
// every case and lists the ops handled so far.
func (p *Publisher) Apply(ctx context.Context, plan Plan, j Journal, opts Options) (Result, error) {
	res := Result{DryRun: opts.DryRun}
	if plan.Root != p.root {
		return res, fmt.Errorf("%w: plan is for root %q, publisher for %q", ErrInvalidPlan, plan.Root, p.root)
	}
	for _, op := range plan.Ops {
		if err := p.validateOp(op); err != nil {
			return res, err
		}
	}
	skipAll := func(detail string) {
		for _, op := range plan.Ops {
			res.Ops = append(res.Ops, OpResult{Op: op, Outcome: OutcomeSkipped, Detail: detail})
		}
		res.Counts.Skipped = len(plan.Ops)
	}

	limit := opts.MaxRemoveFraction
	if limit == 0 {
		limit = 0.2
	}
	frac := plan.RemoveFraction()
	if opts.ExpectedRemovals > 0 && plan.OwnedLinks > 0 {
		frac = float64(max(0, plan.Removals()-opts.ExpectedRemovals)) / float64(plan.OwnedLinks)
	}
	// refused holds the paths of removals the gate refused, when it trips
	// and is scoped to removals.
	var refused map[string]bool
	if !opts.Force && plan.Removals() > 0 && frac > limit {
		gate := fmt.Errorf("%w: %d of %d (%.1f%%, limit %.1f%%)", ErrTooManyRemovals,
			plan.Removals(), plan.OwnedLinks, frac*100, limit*100)
		if opts.WholePlanGate {
			skipAll("remove-fraction gate")
			return res, gate
		}
		refused = map[string]bool{}
		for _, op := range plan.Ops {
			if op.Kind == OpRemoveLink {
				refused[op.RelPath] = true
			}
		}
		res.RemovalsRefused, res.Gate = len(refused), gate.Error()
	}
	// held reports whether an op must wait because of a refused removal:
	// the removal itself, or an op on a path the removal would have freed
	// (the path itself or one beneath it).
	held := func(op Op) bool {
		if refused == nil {
			return false
		}
		if op.Kind == OpRemoveLink && refused[op.RelPath] {
			return true
		}
		if op.Kind == OpRemoveLink || op.Kind == OpRemoveFile || op.Kind == OpRmdirEmpty {
			return false
		}
		if refused[op.RelPath] {
			return true
		}
		for _, a := range ancestors(op.RelPath) {
			if refused[a] {
				return true
			}
		}
		return false
	}
	if opts.DryRun {
		skipAll("dry run")
		return res, nil
	}
	if j == nil {
		return res, fmt.Errorf("%w: no journal", ErrInvalidPlan)
	}
	pending, err := j.Pending()
	if err != nil {
		return res, fmt.Errorf("publish: journal: %w", err)
	}
	if len(pending) > 0 {
		return res, fmt.Errorf("%w (%d pending)", ErrPendingJournal, len(pending))
	}
	if len(plan.Ops) == 0 {
		return res, nil
	}
	m, err := p.newMutator(ctx, opts.StepHook)
	if err != nil {
		return res, err
	}
	defer m.close()
	batch := opts.JournalBatch
	if batch <= 0 {
		batch = defaultJournalBatch
	}
	a := &applier{p: p, ctx: ctx, j: j, m: m, health: p.newHealthCache(), res: &res, batch: batch, ahead: map[int]int64{}, unread: map[string]bool{}}

	scan := map[string]bool{}    // directories to report
	syncs := map[string]bool{}   // directories to fsync
	removed := map[string]bool{} // directories that no longer exist
	var fatal error
	for i, op := range plan.Ops {
		if err := ctx.Err(); err != nil {
			for _, rest := range plan.Ops[i:] {
				res.Ops = append(res.Ops, OpResult{Op: rest, Outcome: OutcomeSkipped, Detail: "cancelled"})
			}
			fatal = err
			break
		}
		if held(op) {
			detail := "remove-fraction gate"
			if op.Kind != OpRemoveLink {
				detail = "waits for a removal the remove-fraction gate refused"
			}
			res.Ops = append(res.Ops, OpResult{Op: op, Outcome: OutcomeSkipped, Detail: detail})
			continue
		}
		if _, ok := a.ahead[i]; !ok && stageable(op) {
			if err := a.stageAhead(plan.Ops, i, held); err != nil {
				res.Ops = append(res.Ops, OpResult{Op: op, Outcome: OutcomeFailed, Detail: err.Error(), Err: err})
				fatal = err
				break
			}
		}
		a.cur = i
		r, err := a.exec(op)
		if err != nil {
			if r.Outcome != "" {
				res.Ops = append(res.Ops, r)
			}
			fatal = err
			break
		}
		a.unstage(i)
		res.Ops = append(res.Ops, r)
		if len(a.done)+len(a.discard) >= a.batch {
			if err := a.flush(); err != nil {
				fatal = err
				break
			}
		}
		if !r.Changed {
			continue
		}
		switch op.Kind {
		case OpMkdir:
			scan[op.RelPath] = true
			syncs[parentRel(op.RelPath)] = true
			delete(removed, op.RelPath)
		case OpRmdirEmpty:
			scan[op.RelPath] = true
			syncs[parentRel(op.RelPath)] = true
			removed[op.RelPath] = true
		case OpMoveLink:
			scan[parentRel(op.OldRelPath)], scan[parentRel(op.RelPath)] = true, true
			syncs[parentRel(op.OldRelPath)], syncs[parentRel(op.RelPath)] = true, true
		default:
			scan[parentRel(op.RelPath)] = true
			syncs[parentRel(op.RelPath)] = true
		}
	}

	if a.unreadN > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d files were not written because their content could not be read as planned; the first: %s", a.unreadN, a.unreadWhy))
	}
	if !isAbort(fatal) {
		// Ops begun ahead and never reached are discarded; a crash (an
		// abort) leaves them pending for Recover, as a real crash would.
		for _, k := range slices.Sorted(maps.Keys(a.ahead)) {
			a.discard = append(a.discard, a.ahead[k])
		}
		clear(a.ahead)
		if err := a.flush(); err != nil {
			fatal = errors.Join(fatal, err)
		}
	}
	if !opts.NoDirSync && !isAbort(fatal) {
		for _, dir := range sortedKeys(syncs) {
			if removed[dir] {
				continue
			}
			if err := m.syncDir(dir); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("fsync %s: %v", p.abs(dir), err))
			}
		}
	}
	for _, r := range res.Ops {
		switch r.Outcome {
		case OutcomeDone:
			res.Counts.Done++
		case OutcomeSkipped:
			res.Counts.Skipped++
		case OutcomeDrifted:
			res.Counts.Drifted++
		case OutcomeFailed:
			res.Counts.Failed++
		}
		if r.Changed {
			res.Counts.Changed++
		}
	}
	res.ChangedDirs = p.changedDirs(scan)
	return res, fatal
}

// changedDirs drops every directory that has an ancestor in the set.
func (p *Publisher) changedDirs(set map[string]bool) []ChangedDir {
	var out []ChangedDir
	for _, dir := range sortedKeys(set) {
		covered := set[""] && dir != ""
		for _, a := range ancestors(dir) {
			if set[a] {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		rel := dir
		if rel == "" {
			rel = "."
		}
		out = append(out, ChangedDir{Rel: rel, Abs: p.abs(dir)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rel < out[j].Rel })
	return out
}

func result(op Op, o Outcome, detail string) OpResult {
	return OpResult{Op: op, Outcome: o, Detail: detail}
}

func failed(op Op, err error) OpResult {
	return OpResult{Op: op, Outcome: OutcomeFailed, Detail: err.Error(), Err: err}
}

// journaled runs begin -> fn -> commit. A nil fn records an op whose effect
// is already on disk, so the manifest catches up. A non-nil error return
// means Apply must stop.
//
// An op begun ahead (stageAhead) uses that entry. A finished op is committed
// at the next flush, not here.
func (a *applier) journaled(op Op, detail string, fn func() error) (OpResult, error) {
	id, ok := a.ahead[a.cur]
	if ok {
		delete(a.ahead, a.cur)
	} else {
		if err := a.m.step(Step{Kind: StepJournalBegin}); err != nil {
			return OpResult{}, err
		}
		ids, err := a.j.Begin([]Op{op})
		if err == nil && len(ids) != 1 {
			err = fmt.Errorf("%d IDs for one op", len(ids))
		}
		if err != nil {
			return failed(op, err), fmt.Errorf("publish: journal begin: %w", err)
		}
		id = ids[0]
	}
	op.ID = id
	if fn != nil {
		if err := fn(); err != nil {
			if isAbort(err) {
				return OpResult{}, err
			}
			if serr := a.m.step(Step{Kind: StepJournalFail}); serr != nil {
				return OpResult{}, serr
			}
			r := failed(op, err)
			switch {
			case errors.Is(err, ErrDrifted):
				r.Outcome = OutcomeDrifted
			case op.Kind == OpRmdirEmpty && errors.Is(err, syscall.ENOTEMPTY):
				r.Outcome = OutcomeSkipped
			}
			if jerr := a.j.Fail(id, err); jerr != nil {
				return r, fmt.Errorf("publish: journal fail: %w", jerr)
			}
			return r, nil
		}
	}
	// Apply appends this result next, at this index.
	a.done = append(a.done, op)
	a.doneAt = append(a.doneAt, len(a.res.Ops))
	return OpResult{Op: op, Outcome: OutcomeDone, Changed: fn != nil, Detail: detail}, nil
}

const (
	atAbsent = iota
	atLink
	atOther
)

// linkAt classifies the entry at rel and returns a symlink's target.
func (p *Publisher) linkAt(ctx context.Context, rel string) (int, string, error) {
	target, err := p.fs.Readlink(ctx, p.abs(rel))
	switch {
	case err == nil:
		return atLink, target, nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return atAbsent, "", nil
	case errors.Is(err, syscall.EINVAL):
		return atOther, "", nil
	}
	return 0, "", err
}

func (a *applier) exec(op Op) (OpResult, error) {
	p, ctx := a.p, a.ctx
	switch op.Kind {
	case OpCreateLink, OpRetargetLink, OpMoveLink, OpRemoveLink:
		// A retarget is held only for its new target. It replaces a link in
		// Kura's own tree and touches nothing under the old target's mount,
		// so a link can move off a mount that is down. A removal, a move
		// and a create wait for the mount of the target they leave in place
		// or create: a media server would look at that target next.
		targets := []string{op.Target, op.OldTarget}
		if op.Kind == OpRetargetLink {
			targets = targets[:1]
		}
		for _, target := range targets {
			if target == "" {
				continue
			}
			if h := a.health.of(target); h != fsmeta.HealthHealthy {
				return result(op, OutcomeSkipped, fmt.Sprintf("mount of %q is %s", target, h)), nil
			}
		}
	}

	switch op.Kind {
	case OpMkdir:
		in, err := p.fs.Lstat(ctx, p.abs(op.RelPath))
		switch {
		case err == nil && in.Type == fsmeta.TypeDir:
			return result(op, OutcomeSkipped, "directory already exists"), nil
		case err == nil:
			return failed(op, fmt.Errorf("path exists and is a %s", in.Type)), nil
		case !errors.Is(err, fs.ErrNotExist):
			return failed(op, err), nil
		}
		return a.journaled(op, "", func() error { return a.m.mkdir(op.RelPath) })

	case OpCreateLink:
		st, cur, err := p.linkAt(ctx, op.RelPath)
		switch {
		case err != nil:
			return failed(op, err), nil
		case st == atOther:
			return failed(op, errors.New("path exists and is not a symlink")), nil
		case st == atLink && cur == op.Target:
			return a.journaled(op, "already present", nil)
		case st == atLink:
			return failed(op, fmt.Errorf("path exists and points at %q", cur)), nil
		}
		return a.journaled(op, "", func() error {
			if err := a.m.symlink(op.Target, op.RelPath); err != nil {
				return err
			}
			return a.verifyLink(op.RelPath, op.Target)
		})

	case OpRetargetLink:
		st, cur, err := p.linkAt(ctx, op.RelPath)
		switch {
		case err != nil:
			return failed(op, err), nil
		case st == atAbsent:
			return result(op, OutcomeDrifted, "link is missing"), nil
		case st == atOther:
			return result(op, OutcomeDrifted, "path is no longer a symlink"), nil
		case cur == op.Target:
			return a.journaled(op, "already current", nil)
		case cur != op.OldTarget:
			return result(op, OutcomeDrifted, fmt.Sprintf("link points at %q, recorded %q", cur, op.OldTarget)), nil
		}
		return a.journaled(op, "", func() error {
			// A new link under a unique name in the same directory, renamed
			// over the old one: a reader sees the old target or the new
			// one, never a missing link.
			tmp := tempName(op.RelPath)
			if err := a.m.symlink(op.Target, tmp); err != nil {
				return err
			}
			if err := a.m.rename(tmp, op.RelPath); err != nil {
				return a.dropTemp(tmp, err)
			}
			return a.verifyLink(op.RelPath, op.Target)
		})

	case OpMoveLink:
		st, cur, err := p.linkAt(ctx, op.OldRelPath)
		if err != nil {
			return failed(op, err), nil
		}
		nst, ncur, err := p.linkAt(ctx, op.RelPath)
		switch {
		case err != nil:
			return failed(op, err), nil
		case st == atAbsent && nst == atLink && ncur == op.Target:
			return a.journaled(op, "already moved", nil)
		case st == atAbsent:
			return result(op, OutcomeDrifted, "source link is missing"), nil
		case st == atOther:
			return result(op, OutcomeDrifted, "source is no longer a symlink"), nil
		case cur != op.Target:
			return result(op, OutcomeDrifted, fmt.Sprintf("link points at %q, recorded %q", cur, op.Target)), nil
		case nst != atAbsent:
			return failed(op, errors.New("destination exists")), nil
		}
		return a.journaled(op, "", func() error { return a.m.rename(op.OldRelPath, op.RelPath) })

	case OpRemoveLink:
		st, cur, err := p.linkAt(ctx, op.RelPath)
		switch {
		case err != nil:
			return failed(op, err), nil
		case st == atAbsent:
			return a.journaled(op, "already absent", nil)
		case st == atOther:
			return result(op, OutcomeDrifted, "path is no longer a symlink"), nil
		case cur != op.Target:
			return result(op, OutcomeDrifted, fmt.Sprintf("link points at %q, recorded %q", cur, op.Target)), nil
		}
		return a.journaled(op, "", func() error { return a.m.unlinkLink(op.RelPath, op.Target) })

	case OpWriteFile:
		// The content is read before anything is journaled or changed, and
		// it is not kept in op: the Result holds every op.
		content, err := op.content()
		if err != nil {
			a.unread[replaceKey(op.RelPath, op.Key)] = true
			if a.unreadN++; a.unreadN == 1 {
				a.unreadWhy = fmt.Sprintf("%s: %v", op.RelPath, err)
			}
			return result(op, OutcomeSkipped, err.Error()), nil
		}
		in, err := p.fs.Lstat(ctx, p.abs(op.RelPath))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return failed(op, err), nil
		case !op.Overwrite:
			return failed(op, fmt.Errorf("path exists and is a %s Kura does not own", in.Type)), nil
		case in.Type != fsmeta.TypeFile:
			return result(op, OutcomeDrifted, "path is no longer a regular file"), nil
		case in.Size != op.PrevSize:
			return result(op, OutcomeDrifted, fmt.Sprintf("file size is %d, expected %d", in.Size, op.PrevSize)), nil
		default:
			op.HadPrev, op.PrevDev, op.PrevIno = true, in.Dev, in.Ino
		}
		return a.journaled(op, "", func() error {
			tmp := tempName(op.RelPath)
			if err := a.m.writeTemp(tmp, content); err != nil {
				return a.dropTemp(tmp, err)
			}
			if err := a.m.rename(tmp, op.RelPath); err != nil {
				return a.dropTemp(tmp, err)
			}
			return nil
		})

	case OpRemoveFile:
		if a.unread[replaceKey(op.RelPath, op.Key)] {
			return result(op, OutcomeSkipped, "the file that replaces it could not be read"), nil
		}
		in, err := p.fs.Lstat(ctx, p.abs(op.RelPath))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return a.journaled(op, "already absent", nil)
		case err != nil:
			return failed(op, err), nil
		case in.Type != fsmeta.TypeFile:
			return result(op, OutcomeDrifted, "path is no longer a regular file"), nil
		case in.Size != op.Size:
			return result(op, OutcomeDrifted, fmt.Sprintf("file size is %d, expected %d", in.Size, op.Size)), nil
		}
		return a.journaled(op, "", func() error { return a.m.unlinkFile(op.RelPath, op.Size) })

	case OpRmdirEmpty:
		in, err := p.fs.Lstat(ctx, p.abs(op.RelPath))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return a.journaled(op, "already absent", nil)
		case err != nil:
			return failed(op, err), nil
		case in.Type != fsmeta.TypeDir:
			return result(op, OutcomeDrifted, "path is no longer a directory"), nil
		}
		entries, err := p.fs.ReadDir(ctx, p.abs(op.RelPath))
		if err != nil {
			return failed(op, err), nil
		}
		if len(entries) > 0 {
			return result(op, OutcomeSkipped, "directory is not empty"), nil
		}
		return a.journaled(op, "", func() error { return a.m.rmdir(op.RelPath) })
	}
	return failed(op, fmt.Errorf("%w: unknown op kind %q", ErrInvalidPlan, op.Kind)), nil
}

// content returns the body of a write_file, which is exactly what the op's
// size and checksum say or an error.
func (op Op) content() ([]byte, error) {
	if op.Load == nil {
		return op.Content, nil // validateOp checked it
	}
	b, err := op.Load()
	if err != nil {
		return nil, err
	}
	if int64(len(b)) != op.Size || SumContent(b) != op.Sum {
		return nil, ErrContent
	}
	return b, nil
}

func (a *applier) verifyLink(rel, want string) error {
	got, err := a.p.fs.Readlink(a.ctx, a.p.abs(rel))
	if err != nil {
		return fmt.Errorf("verify link: %w", err)
	}
	if got != want {
		return fmt.Errorf("verify link: reads back %q, wrote %q", got, want)
	}
	return nil
}

// dropTemp removes a temporary entry after a real failure. After a hook
// abort it does nothing, because a crash would not clean up either.
func (a *applier) dropTemp(tmp string, cause error) error {
	if isAbort(cause) {
		return cause
	}
	if err := a.m.unlinkTemp(tmp); err != nil && isAbort(err) {
		return err
	}
	return cause
}
