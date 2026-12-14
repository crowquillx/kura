// Package acquire gets releases into the library: download backends behind
// one capability-based interface, the acquisition lifecycle persisted in
// SQL, the import of what a backend made available, and the bookkeeping
// that decides when something may be retired.
//
// The interface follows the "Recommended adapter design" of
// docs/research/acquisition-and-storage.md. No adapter has been validated
// against a live service: the tests run against fakes written from that
// document.
package acquire

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// Backend kinds, as stored in backends.kind.
const (
	KindDecypharrTorrent = "decypharr-torrent"
	KindDecypharrUsenet  = "decypharr-usenet"
	KindSABnzbd          = "sabnzbd"
	KindQBittorrent      = "qbittorrent"
	KindManual           = "manual"
)

// Kinds lists the backend kinds in a fixed order.
var Kinds = []string{KindDecypharrTorrent, KindDecypharrUsenet, KindSABnzbd, KindQBittorrent, KindManual}

// Protocols a backend accepts.
const (
	ProtoTorrent = "torrent"
	ProtoUsenet  = "usenet"
	ProtoManual  = "manual"
)

// CacheProbe says how a backend answers "is this cached".
type CacheProbe string

// Cache probe modes.
const (
	CacheProbeNone     CacheProbe = "none"
	CacheProbeBySubmit CacheProbe = "by_submit" // the add is the check
)

// Capabilities are static per adapter. The core asks what an adapter can do
// instead of switching on its type.
type Capabilities struct {
	Protocols []string `json:"protocols"`
	// Submit is false for a backend Kura only reads (a manual directory).
	Submit bool `json:"submit"`
	// ManifestAPI: the backend lists a job's files with exact sizes.
	ManifestAPI bool `json:"manifest_api"`
	// ManifestFullPaths is false when the manifest has base names only.
	ManifestFullPaths bool `json:"manifest_full_paths"`
	// ManifestMayBeFiltered: the backend drops files by extension or size.
	ManifestMayBeFiltered bool       `json:"manifest_may_be_filtered"`
	FileSelection         bool       `json:"file_selection"`
	CacheProbe            CacheProbe `json:"cache_probe"`
	// IdempotentSubmit: adding the same release twice is a no-op at the
	// backend. False for every SABnzbd-like backend.
	IdempotentSubmit bool `json:"idempotent_submit"`
	// RemoveContent: the backend can delete the stored content, not just
	// its job record.
	RemoveContent bool `json:"remove_content"`
	// SymlinkTree: finished jobs appear as a folder of symlinks into a
	// mount, which Kura reads with readlink.
	SymlinkTree bool `json:"symlink_tree"`
	// RepairHealth: the backend publishes which of its entries it found
	// broken, and Kura reads that list (BrokenReporter).
	RepairHealth bool `json:"repair_health"`
}

// Payload is what Kura wants acquired. For a torrent, Magnet or TorrentFile
// is set and InfoHash names it; for usenet, URL or NZB.
type Payload struct {
	Protocol    string
	InfoHash    string
	Magnet      string
	TorrentFile []byte
	// URL is fetched by the backend itself. It may carry an indexer key
	// and is never logged.
	URL   string
	NZB   []byte
	Title string
}

// JobID is opaque and adapter-scoped: an info hash, an nzo_id, or a
// directory name.
type JobID string

// State of a job at the backend.
type State string

// Job states.
const (
	StateQueued      State = "queued"
	StateDownloading State = "downloading"
	StateProcessing  State = "processing"
	StateComplete    State = "complete"
	StateFailed      State = "failed"
	StateGone        State = "gone" // the backend no longer knows the job
)

// Status is one job as the backend reports it.
type Status struct {
	ID       JobID   `json:"id"`
	State    State   `json:"state"`
	Progress float64 `json:"progress"`
	Size     int64   `json:"size"`
	Name     string  `json:"name"`
	Category string  `json:"category,omitempty"`
	Error    string  `json:"error,omitempty"`
	// ContentHint is the backend's own completed location (qBittorrent
	// content_path, SABnzbd storage), in the backend's namespace. It is a
	// hint for finding the files, never a playback path.
	ContentHint string `json:"content_hint,omitempty"`
	// Parts are the entries the backend split the job into, each with its
	// own folder: Decypharr makes one per season of a multi-season pack
	// unless skip_multi_season is set. The job is complete when every part
	// is. Empty when the job is one entry.
	Parts []Status `json:"parts,omitempty"`
}

// File is one file of a manifest.
type File struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Typed errors. Adapters map wire responses to these.
var (
	ErrNotCached      = errors.New("backend: not cached")      // Decypharr 404 torrent_not_cached
	ErrBlocked        = errors.New("backend: blocked")         // 451, permanent
	ErrInvalidRelease = errors.New("backend: invalid release") // 400, permanent
	ErrBusy           = errors.New("backend: provider busy")   // 502 and the like; retry later
	// ErrRefused: the backend asked its provider and the provider refused
	// this release for now (Decypharr 502 provider_error, a SABnzbd add
	// that added nothing). A few more tries, then the next candidate.
	ErrRefused     = errors.New("backend: the provider refused the release")
	ErrNotFound    = errors.New("backend: job not found")      //
	ErrUnsupported = errors.New("backend: unsupported")        //
	ErrAuth        = errors.New("backend: credential refused") // 401, 403
	ErrUnavailable = errors.New("backend: unavailable")        // no usable answer
)

// Backend is the job-level interface of a download backend.
type Backend interface {
	Kind() string
	Capabilities() Capabilities
	// Ping checks reachability and the credential and returns the version.
	Ping(ctx context.Context) (version string, err error)
	// Submit adds a release under the category. It returns the job ID even
	// when the backend already had the job.
	Submit(ctx context.Context, p Payload, category string) (JobID, error)
	Status(ctx context.Context, id JobID) (Status, error)
	// List returns every job in the category. Reconciliation uses it to
	// find a job Kura submitted and did not record.
	List(ctx context.Context, category string) ([]Status, error)
	// Manifest lists a job's files, sorted by name.
	Manifest(ctx context.Context, id JobID) ([]File, error)
	// Cancel stops an unfinished job.
	Cancel(ctx context.Context, id JobID) error
	// Forget drops the backend's job record and any link tree the backend
	// built, and keeps the stored content.
	Forget(ctx context.Context, id JobID) error
	// Remove deletes the stored content. Callers must have checked Kura's
	// own reference count and the acquire.remove_replaced setting.
	Remove(ctx context.Context, id JobID, category string) error
}

// Config is one configured backend instance. Secret is a secret.
type Config struct {
	ID          int64
	Name        string
	Kind        string
	BaseURL     string
	Username    string
	Secret      string
	Category    string
	DownloadDir string
	Uncached    bool
	// Timeout bounds one request. Submit gets ten times as long, because
	// Decypharr answers an add only after it has asked the provider.
	Timeout time.Duration
}

// Validate checks a configuration before it is stored.
func (c Config) Validate() error {
	ok := false
	for _, k := range Kinds {
		ok = ok || k == c.Kind
	}
	if !ok {
		return errors.New("kind must be one of " + strings.Join(Kinds, ", "))
	}
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name is required")
	}
	if c.DownloadDir != "" && (!strings.HasPrefix(c.DownloadDir, "/") || strings.Contains(c.DownloadDir, "/../")) {
		return errors.New("download_dir must be an absolute path")
	}
	if c.Kind == KindManual {
		if c.DownloadDir == "" {
			return errors.New("download_dir is required for a manual backend")
		}
		return nil
	}
	if err := netguard.CheckURL(c.BaseURL); err != nil {
		return err
	}
	if c.Category == "" || strings.ContainsAny(c.Category, "/\\ \t\n,|") {
		return errors.New("category is required and must be one word; Decypharr refuses an add without it")
	}
	if c.DownloadDir == "" {
		return errors.New("download_dir is required: it is where the backend's finished jobs appear, as Kura sees the path")
	}
	if (c.Kind == KindDecypharrTorrent || c.Kind == KindDecypharrUsenet || c.Kind == KindSABnzbd) && c.Secret == "" {
		return errors.New("secret is required: the API token or key")
	}
	return nil
}

// New builds the adapter of a configuration.
func New(cfg Config, allowPrivate bool) (Backend, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	hc := func(timeout time.Duration) *netguard.Client {
		// No automatic retry: a submit is not idempotent on every backend,
		// and the acquisition job retries with its own backoff.
		return &netguard.Client{HTTP: netguard.NewHTTPClient(allowPrivate, timeout), UserAgent: "kura (anime library manager)", Retries: -1, MaxBody: 32 << 20}
	}
	switch cfg.Kind {
	case KindDecypharrTorrent, KindQBittorrent:
		return &qbit{cfg: cfg, http: hc(cfg.Timeout), slow: hc(10 * cfg.Timeout), decypharr: cfg.Kind == KindDecypharrTorrent}, nil
	case KindDecypharrUsenet, KindSABnzbd:
		return &sab{cfg: cfg, http: hc(cfg.Timeout), slow: hc(10 * cfg.Timeout), decypharr: cfg.Kind == KindDecypharrUsenet}, nil
	case KindManual:
		return &manual{cfg: cfg}, nil
	}
	return nil, fmt.Errorf("unknown backend kind %q", cfg.Kind)
}

// classify turns a transport failure or an unexpected status into a typed
// error. The text never holds the URL.
func classify(res netguard.Response, err error) error {
	var se *netguard.StatusError
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.As(err, &se):
		// Fall through to the status switch below.
	default:
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	switch {
	case res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden:
		return fmt.Errorf("%w: HTTP %d", ErrAuth, res.Status)
	case res.Status == http.StatusTooManyRequests || res.Status >= 500:
		return fmt.Errorf("%w: HTTP %d", ErrBusy, res.Status)
	case res.Status >= 400:
		return fmt.Errorf("%w: HTTP %d", ErrUnavailable, res.Status)
	}
	return nil
}

func sortFiles(files []File) []File {
	sort.Slice(files, func(i, j int) bool {
		if files[i].Name != files[j].Name {
			return files[i].Name < files[j].Name
		}
		return files[i].Size < files[j].Size
	})
	return files
}

// ConfigOf turns a stored backend row into an adapter configuration.
func ConfigOf(id int64, name, kind, baseURL, username, secret, category, downloadDir string, uncached bool) Config {
	return Config{ID: id, Name: name, Kind: kind, BaseURL: baseURL, Username: username, Secret: secret, Category: category,
		DownloadDir: strings.TrimRight(downloadDir, "/"), Uncached: uncached}
}
