package publish

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/crowquillx/kura/internal/fsmeta"
)

// scanWorkers is how many directories a scan reads at once, each with one
// call at a time. It is half of what an fsmeta.OSFS lets be in flight by
// default, so a scan stuck on a hung filesystem leaves slots for others.
const scanWorkers = 8

type tree struct {
	entries map[string]*actual
	nchild  map[string]int // directory -> entry count, temp files included
}

// scanDir is a directory to read. order is its place in the walk one worker
// alone would make: the position in its parent of every directory on the way
// to it.
type scanDir struct {
	rel   string
	order []int32
}

// before reports whether one worker alone would read d before e: a directory
// before what is in it, and of two in one directory the last one, with all
// that is in it, first.
func (d scanDir) before(e scanDir) bool {
	for i := range min(len(d.order), len(e.order)) {
		if d.order[i] != e.order[i] {
			return d.order[i] > e.order[i]
		}
	}
	return len(d.order) < len(e.order)
}

type scanQueue []scanDir

func (q scanQueue) Len() int           { return len(q) }
func (q scanQueue) Less(i, j int) bool { return q[i].before(q[j]) }
func (q scanQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *scanQueue) Push(x any)        { *q = append(*q, x.(scanDir)) }
func (q *scanQueue) Pop() any {
	old := *q
	d := old[len(old)-1]
	*q = old[:len(old)-1]
	return d
}

// scan lists the whole library tree with ReadDir, Readlink and Lstat. It
// never follows a symlink and never looks at a target.
//
// Several directories are read at once. The result does not depend on which
// is done first, and neither does the error: it is the one that reading them
// one by one would have stopped at. needTarget and needSize are called from
// several goroutines.
func (p *Publisher) scan(ctx context.Context, needTarget, needSize func(rel string) bool) (*tree, error) {
	ri, err := p.fs.Stat(ctx, p.root)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	if ri.Type != fsmeta.TypeDir {
		return nil, fmt.Errorf("%w: %s is not a directory", ErrRootUnavailable, p.root)
	}
	t := &tree{entries: map[string]*actual{}, nchild: map[string]int{}}
	type running struct {
		dir    scanDir
		cancel context.CancelFunc
	}
	var (
		mu     sync.Mutex
		wake   = sync.NewCond(&mu)
		queue  = scanQueue{{}}
		busy   = map[int]running{} // by worker
		first  error
		failed scanDir // where first is from
	)
	// next waits for a directory that still matters: after an error only
	// those one worker alone would have read before it do. It is called with
	// mu held.
	next := func() (scanDir, bool) {
		for {
			if len(queue) > 0 && (first == nil || queue[0].before(failed)) {
				return heap.Pop(&queue).(scanDir), true
			}
			if len(busy) == 0 {
				return scanDir{}, false
			}
			wake.Wait()
		}
	}
	work := func(id int) {
		mu.Lock()
		defer mu.Unlock()
		defer wake.Broadcast()
		for {
			dir, ok := next()
			if !ok {
				return
			}
			dctx, cancel := context.WithCancel(ctx)
			busy[id] = running{dir, cancel}
			mu.Unlock()
			n, found, subs, err := p.scanOne(dctx, dir, needTarget, needSize)
			// A call that timed out or was given up may still hold its slot
			// in the OSFS.
			stuck := err != nil && (dctx.Err() != nil || errors.Is(err, fsmeta.ErrTimeout) || errors.Is(err, fsmeta.ErrSaturated))
			cancel()
			mu.Lock()
			delete(busy, id)
			if err == nil {
				t.nchild[dir.rel] = n
				for _, f := range found {
					t.entries[f.rel] = f.actual
				}
				for _, s := range subs {
					heap.Push(&queue, s)
				}
				wake.Broadcast()
				continue
			}
			if first == nil || dir.before(failed) {
				first, failed = err, dir
				for _, r := range busy {
					if failed.before(r.dir) {
						r.cancel()
					}
				}
			}
			wake.Broadcast()
			// This worker then starts no other, so a scan holds at most
			// scanWorkers slots. No directory that matters is left behind:
			// the worker that queues one takes the foremost itself.
			if stuck {
				return
			}
		}
	}
	var wg sync.WaitGroup
	for id := range scanWorkers {
		wg.Go(func() { work(id) })
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	return t, nil
}

type scanned struct {
	rel    string
	actual *actual
}

// scanOne reads one directory: the number of its entries, the entries that
// are not temporary, and the directories among them.
func (p *Publisher) scanOne(ctx context.Context, dir scanDir, needTarget, needSize func(rel string) bool) (n int, found []scanned, subs []scanDir, err error) {
	entries, err := p.fs.ReadDir(ctx, p.abs(dir.rel))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("publish: cannot list %s: %w", p.abs(dir.rel), err)
	}
	found = make([]scanned, 0, len(entries))
	for i, e := range entries {
		if strings.HasPrefix(e.Name, TempPrefix) {
			continue // Recover owns these
		}
		rel := e.Name
		if dir.rel != "" {
			rel = dir.rel + "/" + e.Name
		}
		a := &actual{typ: e.Type}
		switch e.Type {
		case fsmeta.TypeDir:
			subs = append(subs, scanDir{rel: rel, order: append(slices.Clip(dir.order), int32(i))}) //nolint:gosec // a directory has fewer than 2^31 entries
		case fsmeta.TypeSymlink:
			if needTarget(rel) {
				if a.target, err = p.fs.Readlink(ctx, p.abs(rel)); err != nil {
					return 0, nil, nil, fmt.Errorf("publish: cannot read link %s: %w", p.abs(rel), err)
				}
			}
		case fsmeta.TypeFile:
			if needSize(rel) {
				in, err := p.fs.Lstat(ctx, p.abs(rel))
				if err != nil {
					return 0, nil, nil, fmt.Errorf("publish: cannot stat %s: %w", p.abs(rel), err)
				}
				a.size = in.Size
			}
		}
		found = append(found, scanned{rel, a})
	}
	return len(entries), found, subs, nil
}
