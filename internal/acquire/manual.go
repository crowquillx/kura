package acquire

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/importer"
)

// manual is a directory an operator fills. It has a location and no job
// API: Kura reads it and never asks for anything to be added or removed.
type manual struct{ cfg Config }

func (b *manual) Kind() string { return b.cfg.Kind }

func (b *manual) Capabilities() Capabilities {
	return Capabilities{Protocols: []string{ProtoManual}, CacheProbe: CacheProbeNone, ManifestFullPaths: true}
}

func (b *manual) Ping(context.Context) (string, error) { return "manual directory", nil }

func (b *manual) Submit(context.Context, Payload, string) (JobID, error) {
	return "", fmt.Errorf("%w: a manual directory takes no submissions", ErrUnsupported)
}

// Status reports a job as complete: the job is a directory name, and
// whether the directory exists is checked when its files are resolved.
func (b *manual) Status(_ context.Context, id JobID) (Status, error) {
	return Status{ID: id, State: StateComplete, Progress: 1, Name: path.Base(string(id)), ContentHint: path.Join(b.cfg.DownloadDir, string(id))}, nil
}

func (b *manual) List(context.Context, string) ([]Status, error) { return nil, nil }
func (b *manual) Manifest(context.Context, JobID) ([]File, error) {
	return nil, ErrUnsupported
}
func (b *manual) Cancel(context.Context, JobID) error { return nil }
func (b *manual) Forget(context.Context, JobID) error { return nil }

// Remove is refused: Kura does not own a manual directory.
func (b *manual) Remove(context.Context, JobID, string) error {
	return fmt.Errorf("%w: Kura never removes anything from a manual directory", ErrUnsupported)
}

// Target is one media file of a finished job.
type Target struct {
	// Name is the file's base name.
	Name string `json:"name"`
	// LinkPath is the backend's own symlink, empty when the job folder
	// holds the file itself.
	LinkPath string `json:"link_path,omitempty"`
	// Path is the content: the symlink's target, or the file. It is in the
	// namespace it was written in; the importer maps it.
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// ErrNotReady reports that a finished job's folder is not there yet.
// Decypharr sets content_path at add time, before the folder exists.
var ErrNotReady = errors.New("acquire: the job folder is not there yet")

// ErrSizeMismatch reports a file whose size on the mount differs from the
// backend's manifest. It is a hard failure: the file is not what was asked
// for.
var ErrSizeMismatch = errors.New("acquire: a file's size differs from the backend's manifest")

const maxResolveDepth = 4

// ResolveFolder lists the media files of a finished job with metadata calls
// only: ReadDir on the job folder, Readlink on each symlink, Stat for the
// size. It never opens a file and never changes anything; fsmeta.FS has no
// method that could.
//
// A symlink is followed one step by reading it, so the result names the
// content the backend points at. The target is written in the backend's
// namespace; mapTarget (import.path_map; nil for none) translates it into
// Kura's before it is stat'ed, the order the library importer uses. A Stat
// of the link itself would follow the target in Kura's namespace, where a
// backend that sees the mount under another path points at nothing. A
// dangling symlink is ErrNotReady: on a debrid mount it means the mount is
// not showing the entry (yet).
func ResolveFolder(ctx context.Context, fsys fsmeta.FS, dir string, mapTarget func(string) string) ([]Target, error) {
	info, err := fsys.Lstat(ctx, dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, ErrNotReady
	case err != nil:
		return nil, err
	}
	var out []Target
	one := func(p string, t fsmeta.Type) error {
		name := path.Base(p)
		if !importer.IsVideo(name) {
			return nil
		}
		tg := Target{Name: name, Path: p}
		statPath := p
		if t == fsmeta.TypeSymlink {
			link, err := fsys.Readlink(ctx, p)
			if err != nil {
				return err
			}
			if !path.IsAbs(link) {
				link = path.Join(path.Dir(p), link)
			}
			tg.LinkPath, tg.Path = p, path.Clean(link)
			statPath = tg.Path
			if mapTarget != nil {
				statPath = mapTarget(tg.Path)
			}
		}
		st, err := fsys.Stat(ctx, statPath)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("%w: %s points at nothing", ErrNotReady, name)
		case err != nil:
			return err
		case st.Type != fsmeta.TypeFile:
			return nil
		}
		tg.Size = st.Size
		out = append(out, tg)
		return nil
	}
	var walk func(p string, depth int) error
	walk = func(p string, depth int) error {
		entries, err := fsys.ReadDir(ctx, p)
		if err != nil {
			return err
		}
		for _, e := range entries {
			child := path.Join(p, e.Name)
			switch {
			case e.Type == fsmeta.TypeDir && depth < maxResolveDepth && !strings.HasPrefix(e.Name, "."):
				if err := walk(child, depth+1); err != nil {
					return err
				}
			case e.Type == fsmeta.TypeFile || e.Type == fsmeta.TypeSymlink:
				if err := one(child, e.Type); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if info.Type == fsmeta.TypeDir {
		err = walk(dir, 0)
	} else {
		err = one(dir, info.Type) // a single-file job
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// CheckManifest compares resolved targets with the backend's manifest by
// base name. A file the manifest does not list is not an error (the
// manifest may be filtered); a listed file of another size is.
func CheckManifest(targets []Target, manifest []File) error {
	sizes := map[string]map[int64]bool{}
	for _, f := range manifest {
		n := path.Base(f.Name)
		if sizes[n] == nil {
			sizes[n] = map[int64]bool{}
		}
		sizes[n][f.Size] = true
	}
	for _, t := range targets {
		if want, ok := sizes[t.Name]; ok && !want[t.Size] {
			return fmt.Errorf("%w: %s is %d bytes on the mount", ErrSizeMismatch, t.Name, t.Size)
		}
	}
	return nil
}
