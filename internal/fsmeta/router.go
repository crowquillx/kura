package fsmeta

import (
	"context"
	"path/filepath"
	"sort"
	"sync"
)

// Router sends each call to the FS of the longest registered prefix that
// contains its path, and every other call to a fallback. It gives every
// storage root its own OSFS, and so its own in-flight cap: a hung mount
// fills its own slots and leaves the probes, listings and imports of the
// other roots alone.
//
// The prefix is chosen from the path the caller names. Stat follows
// symlinks, so a Stat of a link that lives under one prefix and points into
// another runs in the first prefix's FS: callers that know a link's target
// should Readlink it and Stat the target (ResolveFolder does).
type Router struct {
	newFS    func(prefix string) FS
	fallback FS

	mu     sync.RWMutex
	routes []route // longest prefix first
}

type route struct {
	prefix string
	fs     FS
}

// NewRouter returns a router. newFS builds the FS of a prefix when it is
// first registered; fallback serves paths under no prefix.
func NewRouter(fallback FS, newFS func(prefix string) FS) *Router {
	return &Router{newFS: newFS, fallback: fallback}
}

// SetPrefixes replaces the registered prefixes. A prefix that stays keeps
// its FS, with whatever calls are still stuck in it.
func (r *Router) SetPrefixes(prefixes []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := map[string]FS{}
	for _, rt := range r.routes {
		old[rt.prefix] = rt.fs
	}
	seen := map[string]bool{}
	var next []route
	for _, p := range prefixes {
		if !filepath.IsAbs(p) {
			continue
		}
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		f := old[p]
		if f == nil {
			f = r.newFS(p)
		}
		next = append(next, route{prefix: p, fs: f})
	}
	sortRoutes(next)
	r.routes = next
}

// Add registers one prefix, keeping the others. It does nothing when the
// prefix is registered already.
func (r *Router) Add(prefix string) {
	if !filepath.IsAbs(prefix) {
		return
	}
	prefix = filepath.Clean(prefix)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rt := range r.routes {
		if rt.prefix == prefix {
			return
		}
	}
	r.routes = append(r.routes, route{prefix: prefix, fs: r.newFS(prefix)})
	sortRoutes(r.routes)
}

func sortRoutes(rs []route) {
	sort.SliceStable(rs, func(i, j int) bool { return len(rs[i].prefix) > len(rs[j].prefix) })
}

// For returns the FS that serves a path.
func (r *Router) For(path string) FS {
	p := filepath.Clean(path)
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, rt := range r.routes {
		if within(p, rt.prefix) {
			return rt.fs
		}
	}
	return r.fallback
}

// Prefixes returns the registered prefixes, longest first.
func (r *Router) Prefixes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.routes))
	for _, rt := range r.routes {
		out = append(out, rt.prefix)
	}
	return out
}

func (r *Router) ReadDir(ctx context.Context, path string) ([]Entry, error) {
	return r.For(path).ReadDir(ctx, path)
}

func (r *Router) Lstat(ctx context.Context, path string) (Info, error) {
	return r.For(path).Lstat(ctx, path)
}

func (r *Router) Stat(ctx context.Context, path string) (Info, error) {
	return r.For(path).Stat(ctx, path)
}

func (r *Router) Readlink(ctx context.Context, path string) (string, error) {
	return r.For(path).Readlink(ctx, path)
}
