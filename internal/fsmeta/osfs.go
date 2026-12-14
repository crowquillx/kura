package fsmeta

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// OSOptions configures an OSFS.
type OSOptions struct {
	// Root, when set, confines the OSFS: a path that is not Root or beneath
	// it (compared lexically after cleaning) fails with ErrOutsideRoot.
	Root string
	// Timeout bounds every call. Default 10 s.
	Timeout time.Duration
	// MaxInFlight caps system calls that have started and not yet returned,
	// including calls whose caller already gave up. Default 16.
	MaxInFlight int
}

// OSFS implements FS on the real filesystem with os.Lstat, os.Stat,
// os.Readlink and os.ReadDir only.
//
// Create one OSFS per mount root. A system call on a hung FUSE mount cannot
// be interrupted from Go, so each call runs in its own goroutine and the
// caller gets ErrTimeout when the timeout passes. That goroutine, and the OS
// thread under it, stays blocked until the kernel answers; it leaks for as
// long as the mount hangs. MaxInFlight bounds the leak: once that many calls
// are stuck, further calls wait for a free slot and then fail with
// ErrSaturated without starting a system call, so a dead mount costs at most
// MaxInFlight threads.
type OSFS struct {
	root    string
	timeout time.Duration
	sem     chan struct{}

	// Replaceable in tests to simulate a hung mount.
	lstat    func(string) (os.FileInfo, error)
	stat     func(string) (os.FileInfo, error)
	readlink func(string) (string, error)
	readdir  func(string) ([]os.DirEntry, error)
}

// NewOSFS returns an OSFS. The zero OSOptions is valid.
func NewOSFS(o OSOptions) *OSFS {
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	if o.MaxInFlight <= 0 {
		o.MaxInFlight = 16
	}
	root := o.Root
	if root != "" {
		root = filepath.Clean(root)
	}
	return &OSFS{
		root:     root,
		timeout:  o.Timeout,
		sem:      make(chan struct{}, o.MaxInFlight),
		lstat:    os.Lstat,
		stat:     os.Stat,
		readlink: os.Readlink,
		readdir:  os.ReadDir,
	}
}

// InFlight returns the number of system calls that have not returned yet.
func (o *OSFS) InFlight() int { return len(o.sem) }

func (o *OSFS) check(op, path string) error {
	if !filepath.IsAbs(path) {
		return &fs.PathError{Op: op, Path: path, Err: ErrNotAbsolute}
	}
	if o.root != "" && !within(filepath.Clean(path), o.root) {
		return &fs.PathError{Op: op, Path: path, Err: ErrOutsideRoot}
	}
	return nil
}

func call[T any](ctx context.Context, o *OSFS, op, path string, fn func() (T, error)) (T, error) {
	var zero T
	if err := o.check(op, path); err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	timer := time.NewTimer(o.timeout)
	defer timer.Stop()
	select {
	case o.sem <- struct{}{}:
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-timer.C:
		return zero, &fs.PathError{Op: op, Path: path, Err: ErrSaturated}
	}
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := fn()
		<-o.sem
		ch <- result{v, err}
	}()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-timer.C:
		return zero, &fs.PathError{Op: op, Path: path, Err: ErrTimeout}
	}
}

func infoOf(fi os.FileInfo) Info {
	in := Info{Size: fi.Size(), ModTime: fi.ModTime(), Type: typeOfMode(fi.Mode())}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		in.Dev = uint64(st.Dev)
		in.Ino = uint64(st.Ino)
		in.Nlink = uint64(st.Nlink)
	}
	return in
}

func (o *OSFS) ReadDir(ctx context.Context, path string) ([]Entry, error) {
	return call(ctx, o, "readdir", path, func() ([]Entry, error) {
		des, err := o.readdir(path)
		if err != nil {
			return nil, err
		}
		out := make([]Entry, len(des))
		for i, de := range des {
			out[i] = Entry{Name: de.Name(), Type: typeOfMode(de.Type())}
		}
		return out, nil
	})
}

func (o *OSFS) Lstat(ctx context.Context, path string) (Info, error) {
	return call(ctx, o, "lstat", path, func() (Info, error) {
		fi, err := o.lstat(path)
		if err != nil {
			return Info{}, err
		}
		return infoOf(fi), nil
	})
}

func (o *OSFS) Stat(ctx context.Context, path string) (Info, error) {
	return call(ctx, o, "stat", path, func() (Info, error) {
		fi, err := o.stat(path)
		if err != nil {
			return Info{}, err
		}
		return infoOf(fi), nil
	})
}

func (o *OSFS) Readlink(ctx context.Context, path string) (string, error) {
	return call(ctx, o, "readlink", path, func() (string, error) {
		return o.readlink(path)
	})
}
