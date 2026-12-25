package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/library"
)

// imageIndexTTL is the age at which the image index is renewed. It covers
// the changes nothing announces: what another process wrote, and a stored
// reply that changed outside a refresh.
//
// Announced changes drop the index (imgIdx.Store(nil)): a metadata refresh
// of an anime, a run of the image download, a change of the setting
// metadata.source_order, and Reload (a dataset or a mapping override). A
// request that starts after one of them never gets an index read before it.
const imageIndexTTL = 15 * time.Second

// imageIndex says which image URL belongs to which anime and episode. It
// is what the image routes need from the merged metadata, kept so that a
// page of fifty stills does not merge the whole library fifty times.
type imageIndex struct {
	at time.Time
	// building marks the placeholder that stands in imgIdx until the first
	// index after a drop is built. It is never served; that it is still
	// there when the build ends shows that nothing was announced meanwhile.
	// A failed build leaves it, and the next request builds again.
	building bool
	// posters are an anime's poster URLs, preferred first.
	posters map[int][]string
	thumbs  map[int]map[library.EpisodeKey]string
	// seasons and specials are an anime's TMDB season poster and the
	// poster of its series' specials.
	seasons, specials map[int]string
}

// imageBuilds runs the builds of the image index: one at a time, for every
// request that needs one, and on the application's own context, so that a
// request that goes away takes nothing from the others.
type imageBuilds struct {
	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
	// merge is App.MergedMeta; tests replace it.
	merge func(context.Context) (map[int]*library.Meta, error)

	mu      sync.Mutex
	closed  bool
	running *imageBuild
	// next follows running, for requests that came after a change was
	// announced and so cannot use what running has read.
	next *imageBuild
}

// imageBuild is one build. idx and err are set before done is closed.
type imageBuild struct {
	// replaces is what imgIdx held at the start. The result is kept only
	// if it is still there at the end.
	replaces *imageIndex
	done     chan struct{}
	idx      *imageIndex
	err      error
}

var errImageBuildsClosed = errors.New("the application is closing")

// imageIndex returns the image index. One that is only too old is returned
// as it is and renewed behind the request; without one, the request waits
// for a build.
func (a *App) imageIndex(ctx context.Context) (*imageIndex, error) {
	if idx := a.imgIdx.Load(); idx != nil && !idx.building {
		if time.Since(idx.at) >= imageIndexTTL {
			a.joinImageBuild()
		}
		return idx, nil
	}
	b := a.joinImageBuild()
	select {
	case <-b.done:
		return b.idx, b.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// joinImageBuild returns a build that has read, or will read, everything
// announced so far. It starts one when there is none.
func (a *App) joinImageBuild() *imageBuild {
	s := &a.imgBuilds
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := a.imgIdx.Load()
	if cur != nil && !cur.building && time.Since(cur.at) < imageIndexTTL {
		// A build ended since the caller looked.
		b := &imageBuild{idx: cur, done: make(chan struct{})}
		close(b.done)
		return b
	}
	if s.running == nil {
		b := &imageBuild{done: make(chan struct{})}
		a.startImageBuild(b)
		return b
	}
	if cur == s.running.replaces {
		return s.running
	}
	if s.next == nil {
		s.next = &imageBuild{done: make(chan struct{})}
	}
	return s.next
}

// startImageBuild starts b. The caller holds imgBuilds.mu, and nothing
// runs.
func (a *App) startImageBuild(b *imageBuild) {
	s := &a.imgBuilds
	if s.closed {
		b.err = errImageBuildsClosed
		close(b.done)
		return
	}
	if b.replaces = a.imgIdx.Load(); b.replaces == nil {
		// Only nil is ever stored outside this lock, so this overwrites
		// nothing; a drop from here on removes the placeholder.
		b.replaces = &imageIndex{building: true}
		a.imgIdx.Store(b.replaces)
	}
	s.running = b
	s.wg.Go(func() {
		idx, err := a.buildImageIndex(s.ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		if err == nil {
			a.imgIdx.CompareAndSwap(b.replaces, idx)
		} else if s.ctx.Err() == nil {
			a.Log.Warn("build the image index", "error", err)
		}
		b.idx, b.err = idx, err
		close(b.done)
		next := s.next
		s.running, s.next = nil, nil
		if next != nil {
			a.startImageBuild(next)
		}
	})
}

// closeImageBuilds cancels the build that runs and waits for it to end.
func (a *App) closeImageBuilds() {
	s := &a.imgBuilds
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.stop()
	s.wg.Wait()
}

func (a *App) buildImageIndex(ctx context.Context) (idx *imageIndex, err error) {
	// This is not a request's goroutine, whose panics the HTTP server
	// recovers.
	defer func() {
		if p := recover(); p != nil {
			idx, err = nil, fmt.Errorf("panic: %v", p)
		}
	}()
	meta, err := a.imgBuilds.merge(ctx)
	if err != nil {
		return nil, err
	}
	idx = &imageIndex{at: time.Now(), posters: map[int][]string{}, thumbs: map[int]map[library.EpisodeKey]string{},
		seasons: map[int]string{}, specials: map[int]string{}}
	for aid, m := range meta {
		if m == nil {
			continue
		}
		if m.SeasonPosterURL != "" {
			idx.seasons[aid] = m.SeasonPosterURL
		}
		if m.SpecialsPosterURL != "" {
			idx.specials[aid] = m.SpecialsPosterURL
		}
		if urls := posterURLs(m); len(urls) > 0 {
			idx.posters[aid] = urls
		}
		for k, e := range m.Episodes {
			if e.ThumbURL == "" {
				continue
			}
			if idx.thumbs[aid] == nil {
				idx.thumbs[aid] = map[library.EpisodeKey]string{}
			}
			idx.thumbs[aid][k] = e.ThumbURL
		}
	}
	return idx, nil
}
