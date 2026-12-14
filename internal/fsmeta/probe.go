package fsmeta

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

// Health is the verdict of a mount probe. The zero value is not healthy, so
// an unset Health fails closed.
type Health string

const (
	// HealthHealthy: the root is a mountpoint, lists entries, and the
	// sentinel is present.
	HealthHealthy Health = "healthy"
	// HealthEmpty: the root directory exists but is not a mountpoint (its
	// device ID equals its parent's), lists nothing, or lacks the sentinel.
	// This is what an unmounted FUSE path looks like.
	HealthEmpty Health = "empty"
	// HealthMissing: the root does not exist.
	HealthMissing Health = "missing"
	// HealthTimeout: the mount did not answer.
	HealthTimeout Health = "timeout"
	// HealthError: any other failure, including a bad argument.
	HealthError Health = "error"
)

// OK reports whether h is HealthHealthy.
func (h Health) OK() bool { return h == HealthHealthy }

// ProbeResult is a Health with the reason behind it.
type ProbeResult struct {
	Health Health
	Reason string
	Err    error
}

// MountProbe decides whether a remote mount is really there. Callers use it
// to refuse destructive reconciliation while a mount is down, because an
// unmounted path looks exactly like a mass deletion.
type MountProbe struct {
	FS FS
	// AllowSameDevice skips the mountpoint test. Set it only for roots that
	// are not separate mounts (tests, a plain local directory).
	AllowSameDevice bool
}

// Check probes root. sentinel is a path relative to root that must exist
// while the mount is up ("version.txt", "__all__"); a sentinel directory must
// also be non-empty. An empty sentinel skips that test.
func (p MountProbe) Check(ctx context.Context, root, sentinel string) Health {
	return p.CheckDetail(ctx, root, sentinel).Health
}

// CheckDetail is Check with the reason.
func (p MountProbe) CheckDetail(ctx context.Context, root, sentinel string) ProbeResult {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return ProbeResult{HealthError, "root must be a clean absolute path", ErrNotAbsolute}
	}
	if sentinel != "" && (filepath.IsAbs(sentinel) || hasDotDot(sentinel) || filepath.Clean(sentinel) != sentinel || sentinel == ".") {
		return ProbeResult{HealthError, "sentinel must be a clean relative path inside the root", ErrEscapesRoot}
	}
	ri, err := p.FS.Stat(ctx, root)
	if err != nil {
		return classify(err, "stat root", true)
	}
	if ri.Type != TypeDir {
		return ProbeResult{HealthError, "root is not a directory", nil}
	}
	if !p.AllowSameDevice && root != "/" {
		pi, err := p.FS.Stat(ctx, filepath.Dir(root))
		if err != nil {
			return classify(err, "stat parent of root", false)
		}
		if pi.Dev == ri.Dev {
			return ProbeResult{HealthEmpty, "root is not a mountpoint: same device as its parent", nil}
		}
	}
	entries, err := p.FS.ReadDir(ctx, root)
	if err != nil {
		return classify(err, "list root", true)
	}
	if len(entries) == 0 {
		return ProbeResult{HealthEmpty, "root lists nothing", nil}
	}
	if sentinel != "" {
		sp := filepath.Join(root, sentinel)
		si, err := p.FS.Stat(ctx, sp)
		if errors.Is(err, fs.ErrNotExist) {
			return ProbeResult{HealthEmpty, "sentinel is missing", err}
		}
		if err != nil {
			return classify(err, "stat sentinel", false)
		}
		if si.Type == TypeDir {
			in, err := p.FS.ReadDir(ctx, sp)
			if err != nil {
				return classify(err, "list sentinel", false)
			}
			if len(in) == 0 {
				return ProbeResult{HealthEmpty, "sentinel directory lists nothing", nil}
			}
		}
	}
	return ProbeResult{HealthHealthy, "", nil}
}

func classify(err error, what string, missingOK bool) ProbeResult {
	r := ProbeResult{Health: HealthError, Reason: fmt.Sprintf("%s: %v", what, err), Err: err}
	switch {
	case errors.Is(err, ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		r.Health = HealthTimeout
	case missingOK && errors.Is(err, fs.ErrNotExist):
		r.Health = HealthMissing
	}
	return r
}
