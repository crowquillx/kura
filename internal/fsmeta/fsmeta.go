// Package fsmeta is Kura's only door to the filesystem for reading. It offers
// metadata operations (lstat, stat, readlink, getdents) and nothing else.
//
// Kura's media lives on remote FUSE mounts where reading a file downloads it.
// The FS interface therefore has no method that opens or reads file content,
// and AssertNoContentReads fails a package's tests when its source reaches
// for the standard library calls that would.
package fsmeta

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
)

// Type is the kind of a directory entry.
type Type uint8

const (
	TypeOther Type = iota // device, socket, fifo, or unknown
	TypeFile
	TypeDir
	TypeSymlink
)

func (t Type) String() string {
	switch t {
	case TypeFile:
		return "file"
	case TypeDir:
		return "dir"
	case TypeSymlink:
		return "symlink"
	}
	return "other"
}

// Entry is one name in a directory listing.
type Entry struct {
	Name string
	Type Type
}

// Info is the metadata of one path. Dev and Ino identify the inode; on FUSE
// mounts inode numbers are often unstable and must not be used as identity.
type Info struct {
	Size    int64
	ModTime time.Time
	Type    Type
	Dev     uint64
	Ino     uint64
	Nlink   uint64
}

// FS is metadata-only filesystem access. All paths are absolute.
//
// The interface deliberately has no method that opens or reads file content.
// Do not add one.
type FS interface {
	// ReadDir lists a directory, sorted by name.
	ReadDir(ctx context.Context, path string) ([]Entry, error)
	// Lstat describes the path itself and does not follow a final symlink.
	Lstat(ctx context.Context, path string) (Info, error)
	// Stat follows symlinks. It reads metadata only.
	Stat(ctx context.Context, path string) (Info, error)
	// Readlink returns the stored target of a symlink.
	Readlink(ctx context.Context, path string) (string, error)
}

var (
	// ErrTimeout reports that a filesystem call did not answer in time.
	ErrTimeout = errors.New("fsmeta: filesystem call timed out")
	// ErrSaturated reports that the in-flight cap stayed full for a whole
	// timeout. errors.Is(ErrSaturated, ErrTimeout) is true: a saturated root is
	// a hung root.
	ErrSaturated = fmt.Errorf("fsmeta: too many calls in flight: %w", ErrTimeout)
	// ErrOutsideRoot reports a path outside the root an OSFS is confined to.
	ErrOutsideRoot = errors.New("fsmeta: path is outside the configured root")
	// ErrNotAbsolute reports a relative path where an absolute one is required.
	ErrNotAbsolute = errors.New("fsmeta: path is not absolute")
)

func typeOfMode(m fs.FileMode) Type {
	switch {
	case m&fs.ModeSymlink != 0:
		return TypeSymlink
	case m.IsDir():
		return TypeDir
	case m.IsRegular():
		return TypeFile
	}
	return TypeOther
}

// within reports whether p equals root or lies beneath it. Both must be clean
// absolute paths. The comparison is by whole components, so "/a/bc" is not
// within "/a/b".
func within(p, root string) bool {
	if root == "/" {
		return strings.HasPrefix(p, "/")
	}
	return p == root || strings.HasPrefix(p, root+"/")
}

func hasDotDot(p string) bool {
	for _, c := range strings.Split(p, "/") {
		if c == ".." {
			return true
		}
	}
	return false
}
