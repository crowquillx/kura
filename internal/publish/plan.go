package publish

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/fsmeta"
)

// ForeignEntry is something under the library root that Kura did not create.
type ForeignEntry struct {
	RelPath string
	Type    fsmeta.Type
}

// Issue explains why the plan leaves a path alone.
type Issue struct {
	RelPath string
	Key     string
	Reason  string
}

// HeldOp is an operation withheld because a mount it involves is not healthy.
type HeldOp struct {
	Op     Op
	Target string
	Health fsmeta.Health
}

// Plan is an ordered list of operations plus everything the planner declined
// to do.
type Plan struct {
	Root string
	// Ops are in execution order: removals that free a path another op
	// needs, mkdir, move_link, retarget_link, create_link, write_file,
	// remove_file, remove_link, rmdir_empty. New links therefore exist before
	// old ones go.
	Ops []Op
	// Foreign lists entries that are not in the owned manifest. They are
	// never modified or removed.
	Foreign []ForeignEntry
	// Conflicts lists desired paths that are blocked by a foreign entry.
	Conflicts []Issue
	// Drifted lists owned entries whose on-disk state is not what Kura
	// recorded. They are left alone unless Config.RepairDrift applies.
	Drifted []Issue
	// Held lists operations withheld by Config.TargetHealthy.
	Held []HeldOp
	// OwnedLinks is the number of links in the manifest the plan was built
	// from; it is the denominator of the remove-fraction gate.
	OwnedLinks int
}

// Empty reports whether the plan has nothing to do.
func (pl Plan) Empty() bool { return len(pl.Ops) == 0 }

// Removals counts the remove_link operations.
func (pl Plan) Removals() int {
	n := 0
	for _, op := range pl.Ops {
		if op.Kind == OpRemoveLink {
			n++
		}
	}
	return n
}

// RemoveFraction is Removals divided by OwnedLinks, or 0 with no owned links.
func (pl Plan) RemoveFraction() float64 {
	if pl.OwnedLinks == 0 {
		return 0
	}
	return float64(pl.Removals()) / float64(pl.OwnedLinks)
}

type actual struct {
	typ    fsmeta.Type
	target string // symlinks that are owned or desired
	size   int64  // files that are owned
}

type tree struct {
	entries map[string]*actual
	nchild  map[string]int // directory -> entry count, temp files included
}

// scan lists the whole library tree with ReadDir, Readlink and Lstat. It
// never follows a symlink and never looks at a target.
func (p *Publisher) scan(ctx context.Context, needTarget, needSize func(rel string) bool) (*tree, error) {
	ri, err := p.fs.Stat(ctx, p.root)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	if ri.Type != fsmeta.TypeDir {
		return nil, fmt.Errorf("%w: %s is not a directory", ErrRootUnavailable, p.root)
	}
	t := &tree{entries: map[string]*actual{}, nchild: map[string]int{}}
	stack := []string{""}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := p.fs.ReadDir(ctx, p.abs(dir))
		if err != nil {
			return nil, fmt.Errorf("publish: cannot list %s: %w", p.abs(dir), err)
		}
		t.nchild[dir] = len(entries)
		for _, e := range entries {
			if strings.HasPrefix(e.Name, TempPrefix) {
				continue // Recover owns these
			}
			rel := e.Name
			if dir != "" {
				rel = dir + "/" + e.Name
			}
			a := &actual{typ: e.Type}
			switch e.Type {
			case fsmeta.TypeDir:
				stack = append(stack, rel)
			case fsmeta.TypeSymlink:
				if needTarget(rel) {
					if a.target, err = p.fs.Readlink(ctx, p.abs(rel)); err != nil {
						return nil, fmt.Errorf("publish: cannot read link %s: %w", p.abs(rel), err)
					}
				}
			case fsmeta.TypeFile:
				if needSize(rel) {
					in, err := p.fs.Lstat(ctx, p.abs(rel))
					if err != nil {
						return nil, fmt.Errorf("publish: cannot stat %s: %w", p.abs(rel), err)
					}
					a.size = in.Size
				}
			}
			t.entries[rel] = a
		}
	}
	return t, nil
}

const (
	phaseEarly = iota
	phaseMkdir
	phaseMove
	phaseRetarget
	phaseCreate
	phaseWrite
	phaseRemoveFile
	phaseRemoveLink
	phaseRmdir
)

type cand struct {
	op      Op
	phase   int
	targets []string // targets whose mount must be healthy
	creates string   // path that must be free and whose parents must exist
	vacates string   // path this op removes from disk
	follow  *Op      // retarget that completes a move to a new target
	dropped bool
}

const (
	stAbsent = iota
	stOK
	stDrifted
)

// Plan compares the desired tree with the owned manifest and the tree on
// disk and returns the operations that reconcile them. It reads the library
// root through fsmeta only and changes nothing.
//
// Removals come only from the desired set: an owned link that is not in
// desired is removed, and nothing else is. Plan never checks whether a
// target exists.
func (p *Publisher) Plan(ctx context.Context, desired Desired, owned Owned) (Plan, error) {
	pl := Plan{Root: p.root, OwnedLinks: len(owned.Links)}

	// Validate and index the inputs.
	dLinks := make(map[string]*Link, len(desired.Links))
	dFiles := make(map[string]*Sidecar, len(desired.Files))
	byKey := make(map[string]*Link, len(desired.Links))
	needed := map[string]bool{} // directories some desired path lives in
	for i := range desired.Links {
		d := &desired.Links[i]
		if err := ValidRelPath(d.RelPath); err != nil {
			return pl, err
		}
		if _, err := p.validTarget(d.Target); err != nil {
			return pl, fmt.Errorf("%w (link %q)", err, d.RelPath)
		}
		if d.Key == "" {
			return pl, fmt.Errorf("%w: link %q has no key", ErrInvalidDesired, d.RelPath)
		}
		if dLinks[d.RelPath] != nil {
			return pl, fmt.Errorf("%w: path %q appears twice", ErrInvalidDesired, d.RelPath)
		}
		if other := byKey[d.Key]; other != nil {
			return pl, fmt.Errorf("%w: key %q is used by %q and %q", ErrInvalidDesired, d.Key, other.RelPath, d.RelPath)
		}
		dLinks[d.RelPath], byKey[d.Key] = d, d
	}
	var keeps []*Sidecar
	addFile := func(f *Sidecar) error {
		if err := ValidRelPath(f.RelPath); err != nil {
			return err
		}
		if dLinks[f.RelPath] != nil || dFiles[f.RelPath] != nil {
			return fmt.Errorf("%w: path %q appears twice", ErrInvalidDesired, f.RelPath)
		}
		if f.Load != nil && (f.Content != nil || !validSum(f.Sum) || f.Size < 0) {
			return fmt.Errorf("%w: file %q needs either its content or a loader with a checksum and a size", ErrInvalidDesired, f.RelPath)
		}
		dFiles[f.RelPath] = f
		return nil
	}
	for i := range desired.Files {
		f := &desired.Files[i]
		if err := addFile(f); err != nil {
			return pl, err
		}
		if f.Keep {
			keeps = append(keeps, f)
		}
	}
	kept, err := settleKeeps(keeps, dFiles, owned, addFile)
	if err != nil {
		return pl, err
	}
	for rel := range dLinks {
		for _, a := range ancestors(rel) {
			needed[a] = true
		}
	}
	for rel := range dFiles {
		for _, a := range ancestors(rel) {
			needed[a] = true
		}
	}
	for rel := range kept {
		for _, a := range ancestors(rel) {
			needed[a] = true
		}
	}
	for dir := range needed {
		if dLinks[dir] != nil || dFiles[dir] != nil {
			return pl, fmt.Errorf("%w: %q is both an entry and a parent directory", ErrInvalidDesired, dir)
		}
	}
	for _, rels := range [][]string{sortedKeys(owned.Links), sortedKeys(owned.Files), sortedKeys(owned.Dirs)} {
		for _, rel := range rels {
			if err := ValidRelPath(rel); err != nil {
				return pl, fmt.Errorf("owned manifest: %w", err)
			}
		}
	}

	t, err := p.scan(ctx,
		func(rel string) bool { _, o := owned.Links[rel]; return o || dLinks[rel] != nil },
		func(rel string) bool { _, o := owned.Files[rel]; return o },
	)
	if err != nil {
		return pl, err
	}

	var cands []*cand
	add := func(c *cand) { c.op.Root = p.root; cands = append(cands, c) }
	drift := func(rel, key, reason string) {
		pl.Drifted = append(pl.Drifted, Issue{RelPath: rel, Key: key, Reason: reason})
	}
	linkState := func(rel string, o OwnedLink) (int, string, string) {
		a := t.entries[rel]
		switch {
		case a == nil:
			return stAbsent, "", ""
		case a.typ != fsmeta.TypeSymlink:
			return stDrifted, "", "owned link is now a " + a.typ.String()
		case a.target == o.Target:
			return stOK, a.target, ""
		case p.cfg.RepairDrift && p.allowedTarget(a.target):
			return stOK, a.target, ""
		}
		return stDrifted, "", fmt.Sprintf("link points at %q, recorded %q", a.target, o.Target)
	}

	// Owned links: keep, retarget, move or remove.
	movedTo := map[string]bool{}
	for _, rel := range sortedKeys(owned.Links) {
		o := owned.Links[rel]
		st, cur, why := linkState(rel, o)
		if d := dLinks[rel]; d != nil {
			a := t.entries[rel]
			switch {
			case a != nil && a.typ == fsmeta.TypeSymlink && a.target == d.Target:
				if o.Target != d.Target || o.Key != d.Key {
					// The disk is already right; only the manifest is behind.
					add(&cand{phase: phaseRetarget, targets: []string{d.Target},
						op: Op{Kind: OpRetargetLink, RelPath: rel, Key: d.Key, Target: d.Target, OldTarget: d.Target}})
				}
			case st == stAbsent:
				add(&cand{phase: phaseCreate, targets: []string{d.Target}, creates: rel,
					op: Op{Kind: OpCreateLink, RelPath: rel, Key: d.Key, Target: d.Target}})
			case st == stDrifted:
				drift(rel, o.Key, why)
			default:
				// Held for the new target only: see applier.exec.
				add(&cand{phase: phaseRetarget, targets: []string{d.Target},
					op: Op{Kind: OpRetargetLink, RelPath: rel, Key: d.Key, Target: d.Target, OldTarget: cur}})
			}
			continue
		}
		if st == stDrifted {
			drift(rel, o.Key, why)
			continue
		}
		if st == stAbsent {
			// Nothing on disk; the op only drops the manifest row.
			add(&cand{phase: phaseRemoveLink, op: Op{Kind: OpRemoveLink, RelPath: rel, Key: o.Key, Target: o.Target}})
			continue
		}
		// Same key wanted at a path Kura does not own yet: move the link, so
		// it is never absent.
		// (Not when the old path must become a directory: then the link
		// has to go before anything can be created beneath it.)
		if d := byKey[o.Key]; d != nil && !movedTo[d.RelPath] && !needed[rel] {
			if _, ownedThere := owned.Links[d.RelPath]; !ownedThere {
				c := &cand{phase: phaseMove, targets: []string{cur, d.Target}, creates: d.RelPath, vacates: rel,
					op: Op{Kind: OpMoveLink, RelPath: d.RelPath, OldRelPath: rel, Key: d.Key, Target: cur}}
				if cur != d.Target {
					c.follow = &Op{Kind: OpRetargetLink, Root: p.root, RelPath: d.RelPath, Key: d.Key, Target: d.Target, OldTarget: cur}
				}
				add(c)
				movedTo[d.RelPath] = true
				continue
			}
		}
		add(&cand{phase: phaseRemoveLink, targets: []string{cur}, vacates: rel,
			op: Op{Kind: OpRemoveLink, RelPath: rel, Key: o.Key, Target: cur}})
	}
	for _, rel := range sortedKeys(dLinks) {
		if _, ok := owned.Links[rel]; ok || movedTo[rel] {
			continue
		}
		d := dLinks[rel]
		add(&cand{phase: phaseCreate, targets: []string{d.Target}, creates: rel,
			op: Op{Kind: OpCreateLink, RelPath: rel, Key: d.Key, Target: d.Target}})
	}

	// Owned and desired sidecars.
	writeOp := func(f *Sidecar) Op {
		if f.Load != nil {
			return Op{Kind: OpWriteFile, RelPath: f.RelPath, Key: f.Key, Load: f.Load, Size: f.Size, Sum: f.Sum}
		}
		return Op{Kind: OpWriteFile, RelPath: f.RelPath, Key: f.Key, Content: f.Content, Size: int64(len(f.Content)), Sum: SumContent(f.Content)}
	}
	for _, rel := range sortedKeys(owned.Files) {
		o := owned.Files[rel]
		a := t.entries[rel]
		st, why := stOK, ""
		switch {
		case a == nil:
			st = stAbsent
		case a.typ != fsmeta.TypeFile:
			st, why = stDrifted, "owned file is now a "+a.typ.String()
		case a.size != o.Size && !p.cfg.RepairDrift:
			st, why = stDrifted, fmt.Sprintf("file size is %d, recorded %d", a.size, o.Size)
		}
		if st == stDrifted {
			drift(rel, o.Key, why)
			continue
		}
		f := dFiles[rel]
		switch {
		case f == nil && kept[rel] && dLinks[rel] == nil && !needed[rel]:
			// Its content cannot be read now; what is published stays.
		case f != nil && st == stAbsent:
			add(&cand{phase: phaseWrite, creates: rel, op: writeOp(f)})
		case f != nil:
			op := writeOp(f)
			if o.Sum != op.Sum || a.size != op.Size || o.Key != f.Key {
				op.Overwrite, op.PrevSize = true, a.size
				add(&cand{phase: phaseWrite, op: op})
			}
		case st == stAbsent:
			add(&cand{phase: phaseRemoveFile, op: Op{Kind: OpRemoveFile, RelPath: rel, Key: o.Key, Size: o.Size}})
		default:
			add(&cand{phase: phaseRemoveFile, vacates: rel, op: Op{Kind: OpRemoveFile, RelPath: rel, Key: o.Key, Size: a.size}})
		}
	}
	for _, rel := range sortedKeys(dFiles) {
		if _, ok := owned.Files[rel]; !ok {
			add(&cand{phase: phaseWrite, creates: rel, op: writeOp(dFiles[rel])})
		}
	}

	// Health gate. Missing targets are not judged here; an unhealthy mount
	// only ever withholds operations.
	health := p.newHealthCache()
	for _, c := range cands {
		for _, target := range c.targets {
			if h := health.of(target); h != fsmeta.HealthHealthy {
				c.dropped = true
				pl.Held = append(pl.Held, HeldOp{Op: c.op, Target: target, Health: h})
				break
			}
		}
	}

	// A new entry needs a free path under real directories. A blocker that
	// Kura owns and is removing anyway is removed first; any other blocker
	// is foreign and wins.
	removing := map[string]*cand{}
	for _, c := range cands {
		if !c.dropped && c.vacates != "" && c.op.Kind != OpMoveLink {
			removing[c.vacates] = c
		}
	}
	freed := map[string]bool{}
	for _, c := range cands {
		if c.dropped || c.creates == "" {
			continue
		}
		blocker := ""
		for _, a := range ancestors(c.creates) {
			if e := t.entries[a]; e != nil && e.typ != fsmeta.TypeDir {
				blocker = a
				break
			}
		}
		if blocker == "" && t.entries[c.creates] != nil {
			blocker = c.creates
		}
		if blocker == "" {
			continue
		}
		if r := removing[blocker]; r != nil {
			r.phase = phaseEarly
			freed[blocker] = true
			continue
		}
		c.dropped = true
		reason := fmt.Sprintf("path is occupied by a %s Kura does not own", t.entries[blocker].typ)
		switch {
		case blocker != c.creates:
			reason = fmt.Sprintf("parent %q is a %s, not a directory", blocker, t.entries[blocker].typ)
		case t.entries[blocker].typ == fsmeta.TypeDir:
			reason = "path is a directory"
		}
		pl.Conflicts = append(pl.Conflicts, Issue{RelPath: c.creates, Key: c.op.Key, Reason: reason})
	}

	// Directories to create, and the entry count each directory will have.
	nchild := t.nchild
	mkdirs := map[string]bool{}
	for _, c := range cands {
		if c.dropped {
			continue
		}
		if c.vacates != "" {
			nchild[parentRel(c.vacates)]--
		}
		if c.creates == "" {
			continue
		}
		nchild[parentRel(c.creates)]++
		for _, a := range ancestors(c.creates) {
			if (t.entries[a] == nil || freed[a]) && !mkdirs[a] {
				mkdirs[a] = true
				nchild[parentRel(a)]++
			}
		}
	}

	// Owned directories that end up empty and unwanted, deepest first.
	var rmdirs []string
	dirs := sortedKeys(owned.Dirs)
	sort.SliceStable(dirs, func(i, j int) bool { return strings.Count(dirs[i], "/") > strings.Count(dirs[j], "/") })
	for _, dir := range dirs {
		if needed[dir] || mkdirs[dir] {
			continue
		}
		a := t.entries[dir]
		switch {
		case a == nil:
			rmdirs = append(rmdirs, dir) // drops the manifest row
		case a.typ != fsmeta.TypeDir:
			drift(dir, "", "owned directory is now a "+a.typ.String())
		case nchild[dir] == 0:
			rmdirs = append(rmdirs, dir)
			nchild[parentRel(dir)]--
		}
	}

	// Assemble in execution order.
	type ordered struct {
		phase int
		op    Op
	}
	var all []ordered
	for _, c := range cands {
		if c.dropped {
			continue
		}
		all = append(all, ordered{c.phase, c.op})
		if c.follow != nil {
			all = append(all, ordered{phaseRetarget, *c.follow})
		}
	}
	for dir := range mkdirs {
		all = append(all, ordered{phaseMkdir, Op{Kind: OpMkdir, Root: p.root, RelPath: dir}})
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].phase != all[j].phase {
			return all[i].phase < all[j].phase
		}
		return all[i].op.RelPath < all[j].op.RelPath
	})
	pl.Ops = make([]Op, 0, len(all)+len(rmdirs))
	for _, o := range all {
		pl.Ops = append(pl.Ops, o.op)
	}
	for _, dir := range rmdirs {
		pl.Ops = append(pl.Ops, Op{Kind: OpRmdirEmpty, Root: p.root, RelPath: dir})
	}

	for _, rel := range sortedKeys(t.entries) {
		_, l := owned.Links[rel]
		_, f := owned.Files[rel]
		_, d := owned.Dirs[rel]
		if !l && !f && !d {
			pl.Foreign = append(pl.Foreign, ForeignEntry{RelPath: rel, Type: t.entries[rel].typ})
		}
	}
	sortIssues(pl.Conflicts)
	sortIssues(pl.Drifted)
	return pl, nil
}

// settleKeeps takes the files whose content cannot be read out of dFiles. It
// returns the owned files that stay in their place, and adds to dFiles what
// is wanted where there is none.
func settleKeeps(keeps []*Sidecar, dFiles map[string]*Sidecar, owned Owned, add func(*Sidecar) error) (map[string]bool, error) {
	if len(keeps) == 0 {
		return nil, nil
	}
	for _, f := range keeps {
		delete(dFiles, f.RelPath)
	}
	same := map[string][]string{} // replaceKey -> owned files
	for rel, o := range owned.Files {
		k := replaceKey(rel, o.Key)
		same[k] = append(same[k], rel)
	}
	kept := map[string]bool{}
	for _, f := range keeps {
		for ; f != nil && f.Keep; f = f.Else {
			if err := ValidRelPath(f.RelPath); err != nil {
				return nil, err
			}
			if _, ok := owned.Files[f.RelPath]; ok {
				kept[f.RelPath] = true
				break
			}
			if rels := same[replaceKey(f.RelPath, f.Key)]; len(rels) > 0 {
				for _, rel := range rels {
					kept[rel] = true
				}
				break
			}
		}
		if f != nil && !f.Keep {
			if err := add(f); err != nil {
				return nil, err
			}
		}
	}
	return kept, nil
}

// replaceKey is the same for two files of which one replaces the other: a
// poster.jpg and the poster.png that follows it. A file without a key is
// replaced by no other.
func replaceKey(rel, key string) string {
	if key == "" {
		return rel
	}
	return parentRel(rel) + "\x00" + key
}

func sortIssues(s []Issue) {
	sort.Slice(s, func(i, j int) bool { return s[i].RelPath < s[j].RelPath })
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// validateOp checks one op of a plan before anything is changed.
func (p *Publisher) validateOp(op Op) error {
	if op.Root != p.root {
		return fmt.Errorf("%w: op %s belongs to root %q", ErrInvalidPlan, op, op.Root)
	}
	if err := ValidRelPath(op.RelPath); err != nil {
		return errors.Join(ErrInvalidPlan, err)
	}
	switch op.Kind {
	case OpMkdir, OpRmdirEmpty, OpRemoveFile, OpRemoveLink:
	case OpCreateLink, OpRetargetLink:
		if _, err := p.validTarget(op.Target); err != nil {
			return errors.Join(ErrInvalidPlan, err)
		}
	case OpMoveLink:
		if err := ValidRelPath(op.OldRelPath); err != nil {
			return errors.Join(ErrInvalidPlan, err)
		}
	case OpWriteFile:
		if op.Load != nil {
			// exec checks the content once it is read.
			if op.Content != nil || !validSum(op.Sum) || op.Size < 0 {
				return fmt.Errorf("%w: write_file %q has a loader without a checksum and a size", ErrInvalidPlan, op.RelPath)
			}
			break
		}
		if int64(len(op.Content)) != op.Size || SumContent(op.Content) != op.Sum {
			return fmt.Errorf("%w: write_file %q content does not match its size and checksum", ErrInvalidPlan, op.RelPath)
		}
	default:
		return fmt.Errorf("%w: unknown op kind %q", ErrInvalidPlan, op.Kind)
	}
	return nil
}
