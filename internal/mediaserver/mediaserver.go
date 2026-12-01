// Package mediaserver tells a media server which directories of Kura's
// published library changed. It is the only place Kura calls a media
// server's API. It handles no media file: it sends paths, nothing else.
package mediaserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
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

// ErrBlockedAddress reports a connection refused by the outbound guard.
var ErrBlockedAddress = errors.New("mediaserver: destination address is not allowed")

// CheckURL accepts only absolute http and https URLs with a host and without
// credentials, query or fragment.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("base_url is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("base_url must use http or https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("base_url needs a host")
	}
	if u.User != nil {
		return errors.New("base_url must not contain credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("base_url must not contain a query or a fragment")
	}
	return nil
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// AddressAllowed is the outbound address rule. Link-local addresses
// (169.254.0.0/16, which holds the cloud metadata endpoints, and fe80::/10)
// are always refused. With allowPrivate false, loopback, private, unique
// local, carrier-grade NAT, unspecified and multicast addresses are refused
// too.
func AddressAllowed(ip net.IP, allowPrivate bool) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if allowPrivate {
		return true
	}
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() || cgnat.Contains(ip))
}

// NewHTTPClient returns a client whose every connection passes
// AddressAllowed. The check runs on the address actually dialled, after name
// resolution, so a name that resolves to a refused address is refused too.
// Redirects are not followed: the request carries a credential.
func NewHTTPClient(allowPrivate bool, timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(strings.SplitN(host, "%", 2)[0])
		if ip == nil || !AddressAllowed(ip, allowPrivate) {
			return fmt.Errorf("%w: %s", ErrBlockedAddress, host)
		}
		return nil
	}}
	tr := &http.Transport{
		Proxy:                 nil, // a proxy would hide the destination from the guard
		DialContext:           d.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          4,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{Transport: tr, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Coalescer gathers directories reported in a burst and hands them on as one
// batch: after Debounce without a new report, when MaxBatch directories are
// waiting, or MaxWait after the first report, whichever comes first. A
// directory whose ancestor is in the same batch is dropped, because a scan of
// the ancestor covers it.
type Coalescer struct {
	Debounce time.Duration // default 5 s
	MaxWait  time.Duration // default 30 s
	MaxBatch int           // default 100
	// Flush receives a sorted batch. It is called on a timer goroutine or on
	// the caller of Add or FlushNow, never concurrently with itself.
	Flush func(dirs []string)

	mu      sync.Mutex
	flushMu sync.Mutex
	pending map[string]struct{}
	first   time.Time
	timer   *time.Timer
	stopped bool
}

func (c *Coalescer) defaults() (debounce, maxWait time.Duration, maxBatch int) {
	debounce, maxWait, maxBatch = c.Debounce, c.MaxWait, c.MaxBatch
	if debounce <= 0 {
		debounce = 5 * time.Second
	}
	if maxWait <= 0 {
		maxWait = 30 * time.Second
	}
	if maxBatch <= 0 {
		maxBatch = 100
	}
	return
}

// Add reports changed directories.
func (c *Coalescer) Add(dirs ...string) {
	if len(dirs) == 0 {
		return
	}
	debounce, maxWait, maxBatch := c.defaults()
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	if c.pending == nil {
		c.pending = map[string]struct{}{}
	}
	if len(c.pending) == 0 {
		c.first = time.Now()
	}
	for _, d := range dirs {
		c.pending[d] = struct{}{}
	}
	full := len(c.pending) >= maxBatch
	wait := debounce
	if left := maxWait - time.Since(c.first); left < wait {
		wait = max(left, 0)
	}
	if c.timer != nil {
		c.timer.Stop()
	}
	if !full {
		c.timer = time.AfterFunc(wait, c.FlushNow)
	}
	c.mu.Unlock()
	if full {
		c.FlushNow()
	}
}

// FlushNow hands on whatever is waiting.
func (c *Coalescer) FlushNow() {
	c.flushMu.Lock()
	defer c.flushMu.Unlock()
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	batch := Minimal(c.pending)
	c.pending = nil
	c.mu.Unlock()
	if len(batch) > 0 && c.Flush != nil {
		c.Flush(batch)
	}
}

// Stop flushes what is waiting and refuses later reports.
func (c *Coalescer) Stop() {
	c.mu.Lock()
	c.stopped = true
	c.mu.Unlock()
	c.FlushNow()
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
