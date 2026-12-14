package fsmeta

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrContentAccess is returned by MemFS.Open, which exists only to catch
// code that tries to read file content.
var ErrContentAccess = errors.New("fsmeta: content access is forbidden")

// DownMode says how a MemFS subtree behaves while it is "down".
type DownMode int

const (
	// DownVanish: the root stays as an empty directory on its parent's
	// device and everything beneath it is gone, like an unmounted FUSE path.
	DownVanish DownMode = iota + 1
	// DownHang: every call that reaches the root or anything beneath it
	// blocks until the context ends or the hang timeout passes.
	DownHang
)

// MemFS is an in-memory FS for tests. Files have a size and no content.
// It is safe for concurrent use.
type MemFS struct {
	mu          sync.Mutex
	root        *memNode
	nextIno     uint64
	faults      map[string]error
	treeFaults  map[string]error
	latency     time.Duration
	pathLatency map[string]time.Duration
	down        map[string]DownMode
	hangFor     time.Duration
	violations  []string
}

type memNode struct {
	typ      Type
	size     int64
	target   string
	mtime    time.Time
	ino, dev uint64
	children map[string]*memNode
}

// NewMemFS returns a MemFS holding only "/", on device 1.
func NewMemFS() *MemFS {
	m := &MemFS{
		faults:      map[string]error{},
		treeFaults:  map[string]error{},
		pathLatency: map[string]time.Duration{},
		down:        map[string]DownMode{},
		hangFor:     50 * time.Millisecond,
		nextIno:     1,
	}
	m.root = m.newNode(TypeDir, 1)
	return m
}

func (m *MemFS) newNode(t Type, dev uint64) *memNode {
	m.nextIno++
	n := &memNode{typ: t, ino: m.nextIno, dev: dev, mtime: time.Unix(1700000000, 0).Add(time.Duration(m.nextIno) * time.Second)}
	if t == TypeDir {
		n.children = map[string]*memNode{}
	}
	return n
}

func memErr(op, path string, errno syscall.Errno) error {
	return &fs.PathError{Op: op, Path: path, Err: errno}
}

func splitPath(p string) []string {
	p = strings.Trim(filepath.Clean(p), "/")
	if p == "" || p == "." {
		return nil
	}
	return strings.Split(p, "/")
}

// mkdirAll returns the directory at path, creating real directories as
// needed. It does not follow symlinks.
func (m *MemFS) mkdirAll(path string) (*memNode, error) {
	cur := m.root
	for _, name := range splitPath(path) {
		next, ok := cur.children[name]
		if !ok {
			next = m.newNode(TypeDir, cur.dev)
			cur.children[name] = next
		}
		if next.typ != TypeDir {
			return nil, memErr("mkdir", path, syscall.ENOTDIR)
		}
		cur = next
	}
	return cur, nil
}

func (m *MemFS) add(path string, t Type, fill func(*memNode)) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) == "/" {
		return memErr("add", path, syscall.EINVAL)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	path = filepath.Clean(path)
	dir, err := m.mkdirAll(filepath.Dir(path))
	if err != nil {
		return err
	}
	name := filepath.Base(path)
	if old, ok := dir.children[name]; ok {
		if t == TypeDir && old.typ == TypeDir {
			if fill != nil {
				fill(old)
			}
			return nil
		}
		return memErr("add", path, syscall.EEXIST)
	}
	n := m.newNode(t, dir.dev)
	if fill != nil {
		fill(n)
	}
	dir.children[name] = n
	return nil
}

// AddDir creates a directory and any missing parents.
func (m *MemFS) AddDir(path string) error { return m.add(path, TypeDir, nil) }

// AddFile creates a file of the given size and any missing parents.
func (m *MemFS) AddFile(path string, size int64) error {
	return m.add(path, TypeFile, func(n *memNode) { n.size = size })
}

// AddSymlink creates a symlink at path with the given target.
func (m *MemFS) AddSymlink(path, target string) error {
	return m.add(path, TypeSymlink, func(n *memNode) { n.target = target; n.size = int64(len(target)) })
}

// Mount creates a directory that is a mountpoint: it gets device ID dev, and
// entries created beneath it inherit that ID.
func (m *MemFS) Mount(path string, dev uint64) error {
	return m.add(path, TypeDir, func(n *memNode) { n.dev = dev })
}

// Remove deletes the entry at path together with everything beneath it.
func (m *MemFS) Remove(path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	parts := splitPath(path)
	if len(parts) == 0 {
		return memErr("remove", path, syscall.EINVAL)
	}
	cur := m.root
	for _, name := range parts[:len(parts)-1] {
		next, ok := cur.children[name]
		if !ok || next.typ != TypeDir {
			return memErr("remove", path, syscall.ENOENT)
		}
		cur = next
	}
	name := parts[len(parts)-1]
	if _, ok := cur.children[name]; !ok {
		return memErr("remove", path, syscall.ENOENT)
	}
	delete(cur.children, name)
	return nil
}

// SetError makes every call on exactly this path fail with err. A nil err
// clears the fault.
func (m *MemFS) SetError(path string, err error) { m.setFault(m.faults, path, err) }

// SetErrorUnder makes every call on root or anything beneath it fail with err.
func (m *MemFS) SetErrorUnder(root string, err error) { m.setFault(m.treeFaults, root, err) }

func (m *MemFS) setFault(set map[string]error, path string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path = filepath.Clean(path)
	if err == nil {
		delete(set, path)
		return
	}
	set[path] = err
}

// SetLatency delays every call by d.
func (m *MemFS) SetLatency(d time.Duration) {
	m.mu.Lock()
	m.latency = d
	m.mu.Unlock()
}

// SetPathLatency delays calls on exactly this path by d, on top of SetLatency.
func (m *MemFS) SetPathLatency(path string, d time.Duration) {
	m.mu.Lock()
	m.pathLatency[filepath.Clean(path)] = d
	m.mu.Unlock()
}

// SetDown takes the subtree at root down in the given mode. The entries stay
// stored and return with SetUp.
func (m *MemFS) SetDown(root string, mode DownMode) {
	m.mu.Lock()
	m.down[filepath.Clean(root)] = mode
	m.mu.Unlock()
}

// SetUp reverses SetDown.
func (m *MemFS) SetUp(root string) {
	m.mu.Lock()
	delete(m.down, filepath.Clean(root))
	m.mu.Unlock()
}

// SetHangTimeout sets how long a DownHang call blocks before it fails with
// ErrTimeout when its context has not ended first. Default 50 ms.
func (m *MemFS) SetHangTimeout(d time.Duration) {
	m.mu.Lock()
	m.hangFor = d
	m.mu.Unlock()
}

// Open is not part of FS. It records a violation and fails. Tests hand a
// MemFS to code under test and then assert that Violations is empty.
func (m *MemFS) Open(path string) error {
	m.mu.Lock()
	m.violations = append(m.violations, path)
	m.mu.Unlock()
	return &fs.PathError{Op: "open", Path: path, Err: ErrContentAccess}
}

// Violations returns the paths passed to Open so far.
func (m *MemFS) Violations() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.violations...)
}

var errHang = errors.New("hang")

// resolve walks path. Symlinks in parent components are always followed; a
// final symlink is followed only when followLast is set. Callers hold m.mu.
func (m *MemFS) resolve(op, path string, followLast bool) (*memNode, error) {
	parts := splitPath(path)
	cur, curPath := m.root, "/"
	links := 0
	for i := 0; i < len(parts); i++ {
		name := parts[i]
		if cur.typ != TypeDir {
			return nil, memErr(op, path, syscall.ENOTDIR)
		}
		child := cur.children[name]
		childPath := filepath.Join(curPath, name)
		switch m.down[childPath] {
		case DownHang:
			return nil, errHang
		case DownVanish:
			if child != nil {
				child = &memNode{typ: TypeDir, ino: child.ino, dev: cur.dev, mtime: child.mtime, children: map[string]*memNode{}}
			}
		}
		if child == nil {
			return nil, memErr(op, path, syscall.ENOENT)
		}
		last := i == len(parts)-1
		if child.typ == TypeSymlink && (!last || followLast) {
			if links++; links > 40 {
				return nil, memErr(op, path, syscall.ELOOP)
			}
			tgt := child.target
			if !filepath.IsAbs(tgt) {
				tgt = filepath.Join(curPath, tgt)
			}
			parts = append(splitPath(tgt), parts[i+1:]...)
			cur, curPath, i = m.root, "/", -1
			continue
		}
		cur, curPath = child, childPath
	}
	return cur, nil
}

// do applies faults, latency and down modes, then runs fn under the lock.
func (m *MemFS) do(ctx context.Context, op, path string, followLast bool, fn func(*memNode) error) error {
	if !filepath.IsAbs(path) {
		return &fs.PathError{Op: op, Path: path, Err: ErrNotAbsolute}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	clean := filepath.Clean(path)

	m.mu.Lock()
	delay := m.latency + m.pathLatency[clean]
	hangFor := m.hangFor
	fault := m.faults[clean]
	if fault == nil {
		for root, err := range m.treeFaults {
			if within(clean, root) {
				fault = err
				break
			}
		}
	}
	m.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if fault != nil {
		return fault
	}

	m.mu.Lock()
	n, err := m.resolve(op, clean, followLast)
	if err == nil {
		err = fn(n)
	}
	m.mu.Unlock()

	if err == errHang {
		select {
		case <-time.After(hangFor):
			return &fs.PathError{Op: op, Path: path, Err: ErrTimeout}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func (n *memNode) info() Info {
	in := Info{Size: n.size, ModTime: n.mtime, Type: n.typ, Dev: n.dev, Ino: n.ino, Nlink: 1}
	if n.typ == TypeDir {
		in.Nlink = 2
	}
	return in
}

func (m *MemFS) ReadDir(ctx context.Context, path string) ([]Entry, error) {
	var out []Entry
	err := m.do(ctx, "readdir", path, true, func(n *memNode) error {
		if n.typ != TypeDir {
			return memErr("readdir", path, syscall.ENOTDIR)
		}
		out = make([]Entry, 0, len(n.children))
		for name, c := range n.children {
			out = append(out, Entry{Name: name, Type: c.typ})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return nil
	})
	return out, err
}

func (m *MemFS) Lstat(ctx context.Context, path string) (Info, error) {
	var in Info
	err := m.do(ctx, "lstat", path, false, func(n *memNode) error { in = n.info(); return nil })
	return in, err
}

func (m *MemFS) Stat(ctx context.Context, path string) (Info, error) {
	var in Info
	err := m.do(ctx, "stat", path, true, func(n *memNode) error { in = n.info(); return nil })
	return in, err
}

func (m *MemFS) Readlink(ctx context.Context, path string) (string, error) {
	var target string
	err := m.do(ctx, "readlink", path, false, func(n *memNode) error {
		if n.typ != TypeSymlink {
			return memErr("readlink", path, syscall.EINVAL)
		}
		target = n.target
		return nil
	})
	return target, err
}

// String lists the tree, for test failure messages.
func (m *MemFS) String() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	var walk func(p string, n *memNode)
	walk = func(p string, n *memNode) {
		switch n.typ {
		case TypeSymlink:
			fmt.Fprintf(&b, "%s -> %s\n", p, n.target)
		case TypeFile:
			fmt.Fprintf(&b, "%s (%d)\n", p, n.size)
		default:
			fmt.Fprintf(&b, "%s/\n", strings.TrimSuffix(p, "/"))
		}
		names := make([]string, 0, len(n.children))
		for name := range n.children {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			walk(filepath.Join(p, name), n.children[name])
		}
	}
	walk("/", m.root)
	return b.String()
}
