// Package mediaserver tells a media server which directories of Kura's
// published library changed. It is the only place Kura calls a media
// server's API. It handles no media file: it sends paths, nothing else.
package mediaserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// Config is the stored media-server configuration (settings key
// SettingKey). APIKey is a secret: it is never returned by the API and never
// logged.
type Config struct {
	Enabled bool   `json:"enabled"`
	Kind    string `json:"kind"` // "silo"
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	// LibraryID is the server's own ID of the library that holds Kura's
	// tree. Optional: the server resolves the library from the path, and
	// checks the path against the library when both are sent.
	LibraryID string `json:"library_id"`
	// PathMap translates a presentation root as Kura sees it into the same
	// directory as the media server sees it. An unmapped path is sent as is.
	PathMap []PathMapping `json:"path_map"`
}

// PathMapping is one prefix translation from Kura's namespace to the
// server's.
type PathMapping struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// SettingKey is the settings key that holds Config.
const SettingKey = "media_server"

// Validate checks a configuration before it is stored.
func (c Config) Validate() error {
	if c.Kind != "silo" {
		return fmt.Errorf("kind must be \"silo\"")
	}
	if c.Enabled || c.BaseURL != "" {
		if err := CheckURL(c.BaseURL); err != nil {
			return err
		}
	}
	if c.Enabled && c.APIKey == "" {
		return errors.New("api_key is required when the media server is enabled")
	}
	if c.LibraryID != "" {
		for _, r := range c.LibraryID {
			if r < '0' || r > '9' {
				return errors.New("library_id must be a positive decimal number")
			}
		}
		if c.LibraryID[0] == '0' {
			return errors.New("library_id must be a positive decimal number")
		}
	}
	for _, m := range c.PathMap {
		for _, p := range []string{m.From, m.To} {
			if !path.IsAbs(p) || path.Clean(p) != p || p == "/" {
				return fmt.Errorf("path_map entry %q must be a clean absolute path other than /", p)
			}
		}
	}
	return nil
}

// MapPath translates a path in Kura's namespace into the server's, using the
// longest matching prefix. A path under no mapping is returned unchanged.
func (c Config) MapPath(p string) string {
	best := -1
	for i, m := range c.PathMap {
		if (p == m.From || strings.HasPrefix(p, m.From+"/")) && (best < 0 || len(m.From) > len(c.PathMap[best].From)) {
			best = i
		}
	}
	if best < 0 {
		return p
	}
	return c.PathMap[best].To + p[len(c.PathMap[best].From):]
}

// Attempt describes one HTTP request made to the media server.
type Attempt struct {
	Integration string        `json:"integration"`
	Operation   string        `json:"operation"`
	Path        string        `json:"path,omitempty"`
	Number      int           `json:"attempt"`
	Status      int           `json:"status,omitempty"` // 0 when no response arrived
	OK          bool          `json:"ok"`
	Error       string        `json:"error,omitempty"`
	Duration    time.Duration `json:"duration_ns"`
}

// ScanResult is the server's answer to an accepted scan request.
type ScanResult struct {
	Path      string `json:"path"`
	Mode      string `json:"mode,omitempty"`
	LibraryID string `json:"library_id,omitempty"`
	Attempts  int    `json:"attempts"`
}

// CheckResult is the outcome of a connection test.
type CheckResult struct {
	OK     bool   `json:"ok"`
	Status int    `json:"status,omitempty"`
	State  string `json:"state,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Notifier asks a media server to look at directories that changed.
type Notifier interface {
	// Name is the integration name used in events and metrics.
	Name() string
	// ScanDir requests a scan of one directory, given in the server's
	// namespace. It retries transient failures itself.
	ScanDir(ctx context.Context, dir string) (ScanResult, error)
	// Check tests reachability and the credential without changing anything.
	Check(ctx context.Context) (CheckResult, error)
}

// PermanentError marks a failure that a retry cannot fix: a rejected
// credential, a path the server does not know.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// ErrBlockedAddress reports a connection refused by the outbound guard. The
// rule itself lives in internal/netguard, which every outbound client
// shares; the names here are kept for the callers that predate it.
var ErrBlockedAddress = netguard.ErrBlockedAddress

// CheckURL accepts only absolute http and https URLs with a host and without
// credentials, query or fragment.
func CheckURL(raw string) error { return netguard.CheckURL(raw) }

// NewHTTPClient returns a client whose every connection passes
// netguard.AddressAllowed and that follows no redirect; see
// netguard.NewHTTPClient.
func NewHTTPClient(allowPrivate bool, timeout time.Duration) *http.Client {
	return netguard.NewHTTPClient(allowPrivate, timeout)
}

// Minimal returns the directories of a set that have no ancestor in the
// set, sorted.
func Minimal(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for d := range set {
		covered := false
		for cur, p := d, path.Dir(d); p != cur; cur, p = p, path.Dir(p) {
			if _, ok := set[p]; ok {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}
