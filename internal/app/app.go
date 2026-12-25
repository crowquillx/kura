// Package app owns Kura's runtime wiring: the store, the dataset manager and
// the in-memory mapping index, the metadata-only filesystem with one counter
// per storage root, the import engine, the library planner and the
// publisher. The command line and the HTTP server both build on it, so a
// behaviour exists once.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/crowquillx/kura/internal/arr"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/crowquillx/kura/internal/anidb"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/extindex"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/mediaserver/silo"
	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Options configures Open.
type Options struct {
	// DataDir holds the database and the raw dataset files.
	DataDir string
	Log     *slog.Logger
	// FS supplies the metadata-only filesystem used for library roots and
	// mounts. Nil means the real one. It is called each time a filesystem is
	// needed, so the command line's manifest mode can build its tree after
	// the storage roots are defined.
	FS func() (fsmeta.FS, error)
	// ConfigureDatasets, when set, adjusts the dataset manager (tests point
	// it at a local server).
	ConfigureDatasets func(*datasets.Manager)
	// NotifyDebounce is the quiet time before changed directories are sent
	// to the media server (default 5 s). It is the start delay of the
	// notify job; NotifyMaxWait bounds how long later publishes can push
	// that start out (default 30 s).
	NotifyDebounce time.Duration
	NotifyMaxWait  time.Duration
	// NewNotifier builds the media-server client; nil means Silo.
	NewNotifier func(cfg mediaserver.Config, allowPrivate bool, onAttempt func(mediaserver.Attempt)) mediaserver.Notifier
	// TuneIndexer, TuneIndexerClient, TuneSeaDex and TuneExtIndex adjust
	// the outbound clients as they are built. Tests use them to remove
	// rate-limit waits; nothing else should.
	TuneIndexer       func(*indexer.Config)
	TuneIndexerClient func(*indexer.Client)
	TuneSeaDex        func(*seadex.Client)
	TuneExtIndex      func(*extindex.Client)
	// TuneArr adjusts the client of an Arr instance as it is built.
	TuneArr func(*arr.Client)
	// TuneAniDB adjusts the AniDB clients as they are built: tests point
	// them at fakes and replace the limiter clock. Nothing else should.
	TuneAniDB func(*anidb.HTTPConfig, *anidb.UDPConfig, *anidb.ImagesConfig, *anidb.Deps)
	// TuneAniZipFiles adjusts the client of ani.zip's file API as it is
	// built: tests remove its waits.
	TuneAniZipFiles func(*anizip.Files)
	// TuneWebhooks adjusts the client that sends webhook messages: tests
	// give it the client of an httptest server. Nothing else should.
	TuneWebhooks func(*netguard.Client)
	// Metadata names the services AniList, ani.zip and the image hosts are
	// reached at. The zero value disables all three, so that a test which
	// does not set it can never reach the network; the command line passes
	// DefaultMetadataServices.
	Metadata MetadataServices
	// SecretKeyFile is where the key file that protects stored secrets
	// lives; empty means secret.key in the data directory. The command
	// line takes it from KURA_SECRET_KEY_FILE.
	SecretKeyFile string
}

// App is the wired runtime.
type App struct {
	Store   *store.Store
	Log     *slog.Logger
	DataDir string

	opts   Options
	realFS fsmeta.FS
	// rootsFS gives every storage root its own OSFS (its own timeout
	// goroutines and in-flight cap), keyed by the root's path; paths under
	// no root go to a separate fallback. One hung mount then cannot starve
	// the probes, listings and imports of the others, nor the presentation
	// roots, which use realFS.
	rootsFS *fsmeta.Router

	loadMu sync.Mutex
	data   atomic.Pointer[dataState]

	mu       sync.Mutex
	counters map[int64]*fsmeta.Counting
	pubLocks map[int64]*sync.Mutex
	outbound map[[2]string]uint64
	acquire  *acquireState
	// progressBook holds the last backend status per acquisition (queue.go).
	progressBook *progressBook
	anidbSt      anidbState
	azFiles      anizipFilesState
	tmdb         tmdbState
	// imgIdx caches which image belongs to which anime and episode for
	// the routes that serve images (imageIndex).
	imgIdx  atomic.Pointer[imageIndex]
	meta    metaState
	secrets secretsState
	catalog catalogMemo

	// eventFloor, when set, returns the lowest event ID a connected event
	// stream has not been sent yet; retention never deletes at or above it.
	eventFloor atomic.Pointer[func() (int64, bool)]
	// wake, when set, is called after a job was enqueued.
	wake atomic.Pointer[func()]
}

// dataState is one generation of the in-memory mapping data. It is replaced
// as a whole, so a reader sees either the old index or the new one.
type dataState struct {
	loaded   *datasets.Loaded
	titles   *identify.TitleIndex
	err      error // the last load error; loaded may still hold older data
	loadedAt time.Time
}

// Open opens the database under opts.DataDir (creating the directory) and
// returns the runtime. The datasets are parsed on first use or by Reload.
func Open(ctx context.Context, opts Options) (*App, error) {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if err := os.MkdirAll(opts.DataDir, 0o755); err != nil {
		return nil, err
	}
	st, err := store.Open(ctx, filepath.Join(opts.DataDir, "kura.db"))
	if err != nil {
		return nil, err
	}
	// The database holds password hashes and, sealed with the key file,
	// credentials (indexer keys, backend tokens, the AniDB password): no
	// other user of the machine gets to read it either way.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Chmod(st.Path()+suffix, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			opts.Log.Warn("could not restrict the database file to its owner", "error", err)
		}
	}
	a := &App{Store: st, Log: opts.Log, DataDir: opts.DataDir, opts: opts, realFS: fsmeta.NewOSFS(fsmeta.OSOptions{}),
		rootsFS:  fsmeta.NewRouter(fsmeta.NewOSFS(fsmeta.OSOptions{}), func(string) fsmeta.FS { return fsmeta.NewOSFS(fsmeta.OSOptions{}) }),
		counters: map[int64]*fsmeta.Counting{}, pubLocks: map[int64]*sync.Mutex{}, outbound: map[[2]string]uint64{}}
	a.RootsChanged(ctx)
	if err := a.openSecrets(ctx); err != nil {
		st.Close()
		return nil, err
	}
	if a.opts.NotifyDebounce <= 0 {
		a.opts.NotifyDebounce = 5 * time.Second
	}
	if a.opts.NotifyMaxWait <= 0 {
		a.opts.NotifyMaxWait = 30 * time.Second
	}
	return a, nil
}

// Close closes the database. Pending media-server notifications are job
// rows already, so there is nothing to flush.
func (a *App) Close() error {
	a.closeAniDB()
	return a.Store.Close()
}

// SetEventFloor registers the function that reports the oldest resume point
// among the connected event streams. The HTTP server sets it.
func (a *App) SetEventFloor(fn func() (int64, bool)) { a.eventFloor.Store(&fn) }

// SetWake registers the function called after a job is enqueued.
func (a *App) SetWake(fn func()) { a.wake.Store(&fn) }

func (a *App) wakeWorker() {
	if fn := a.wake.Load(); fn != nil {
		(*fn)()
	}
}

// Datasets returns the dataset manager.
func (a *App) Datasets() *datasets.Manager {
	m := &datasets.Manager{Store: a.Store, Dir: filepath.Join(a.DataDir, "datasets")}
	if a.opts.ConfigureDatasets != nil {
		a.opts.ConfigureDatasets(m)
	}
	return m
}

// Reload loads the active datasets with the current mapping overrides and
// swaps the new index in atomically. Call it after a dataset import and after
// an override change; the files are parsed only when they are not the ones in
// memory. It reads what is stored after it has the lock, so the last of
// several changes made at once is never lost. When loading fails the previous
// index stays in use and the error is kept for DataStatus.
func (a *App) Reload(ctx context.Context) error {
	a.loadMu.Lock()
	defer a.loadMu.Unlock()
	return a.reloadLocked(ctx)
}

func (a *App) reloadLocked(ctx context.Context) error {
	var prev *datasets.Loaded
	if old := a.data.Load(); old != nil {
		prev = old.loaded
	}
	loaded, err := a.Datasets().LoadFrom(ctx, prev)
	if err != nil {
		next := &dataState{err: err, loadedAt: a.Store.Clock()}
		if old := a.data.Load(); old != nil && !errors.Is(err, datasets.ErrNoActive) {
			next.loaded, next.titles = old.loaded, old.titles
		}
		a.data.Store(next)
		return err
	}
	a.data.Store(&dataState{loaded: loaded, titles: a.titleIndex(ctx, loaded), loadedAt: a.Store.Clock()})
	// Parsing leaves several times the index in garbage. Give it back to the
	// system now: an idle server allocates too little to do so by itself.
	go debug.FreeOSMemory()
	return nil
}

// Data returns the current mapping data, loading it on first use. It fails
// with datasets.ErrNoActive when no dataset has been imported.
func (a *App) Data(ctx context.Context) (*datasets.Loaded, *identify.TitleIndex, error) {
	st := a.data.Load()
	if st == nil {
		a.loadMu.Lock()
		if st = a.data.Load(); st == nil {
			_ = a.reloadLocked(ctx)
			st = a.data.Load()
		}
		a.loadMu.Unlock()
	}
	if st.loaded == nil {
		return nil, nil, st.err
	}
	return st.loaded, st.titles, nil
}

// DataStatus describes the dataset load state without loading anything.
type DataStatus struct {
	Loaded   bool     `json:"loaded"`
	Version  string   `json:"version,omitempty"`
	Sources  []string `json:"sources,omitempty"`
	LoadedAt string   `json:"loaded_at,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// DataStatus reports whether an index is in memory and the last load error.
func (a *App) DataStatus() DataStatus {
	st := a.data.Load()
	if st == nil {
		return DataStatus{Error: "not loaded yet"}
	}
	out := DataStatus{LoadedAt: store.FormatTime(st.loadedAt)}
	if st.err != nil {
		out.Error = st.err.Error()
	}
	if st.loaded != nil {
		out.Loaded, out.Version, out.Sources = true, st.loaded.Version, st.loaded.Sources
	}
	return out
}

// FS returns the metadata-only filesystem for library roots and mounts: a
// router that sends each path to the OSFS of the storage root it is under.
func (a *App) FS() (fsmeta.FS, error) {
	if a.opts.FS != nil {
		return a.opts.FS()
	}
	return a.rootsFS, nil
}

// RootsChanged registers the paths of the storage roots with the
// filesystem router, so that each has its own OSFS. Call it after a storage
// root was created, changed or deleted; a failure to list the roots leaves
// the router as it was, and a root it does not know yet is served by the
// fallback until then.
func (a *App) RootsChanged(ctx context.Context) {
	roots, err := a.Store.Q().ListStorageRoots(ctx)
	if err != nil {
		a.Log.Warn("list storage roots for the filesystem router", "error", err)
		return
	}
	paths := make([]string, 0, len(roots))
	for _, r := range roots {
		paths = append(paths, r.Path)
	}
	a.rootsFS.SetPrefixes(paths)
}

// RootsFS returns the filesystem router of the real filesystem, also when
// Options.FS replaces FS.
func (a *App) RootsFS() *fsmeta.Router { return a.rootsFS }

// LocalFS returns the real metadata-only filesystem. Presentation roots are
// always real directories on local disk, also when FS is replaced.
func (a *App) LocalFS() fsmeta.FS { return a.realFS }

// RootFS returns the counting filesystem of one storage root. Probes and
// path checks made outside an import go through it, so their calls are
// counted per root.
func (a *App) RootFS(rootID int64) (*fsmeta.Counting, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.counters[rootID]; c != nil {
		return c, nil
	}
	fsys, err := a.FS()
	if err != nil {
		return nil, err
	}
	c := fsmeta.NewCounting(fsys)
	a.counters[rootID] = c
	return c, nil
}

// LiveIO returns the counters of calls made outside imports since start-up,
// by storage root ID. Calls made by imports are in the io_counters table.
func (a *App) LiveIO() map[int64]fsmeta.Stats {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[int64]fsmeta.Stats, len(a.counters))
	for id, c := range a.counters {
		out[id] = c.Snapshot()
	}
	return out
}

// Engine builds the import engine over the current mapping data. The engine
// holds an fsmeta.FS and so cannot read content.
func (a *App) Engine(ctx context.Context) (*importer.Engine, error) {
	data, titles, err := a.Data(ctx)
	if err != nil {
		return nil, err
	}
	fsys, err := a.FS()
	if err != nil {
		return nil, err
	}
	return &importer.Engine{FS: fsys, Store: a.Store, Data: data, Titles: titles, Log: a.Log}, nil
}

// ProbeRoot checks a storage root now. A mount gets the full mount probe; a
// library root is healthy when it is a directory.
func (a *App) ProbeRoot(ctx context.Context, r db.StorageRoot) fsmeta.ProbeResult {
	a.rootsFS.Add(r.Path)
	fsys, err := a.RootFS(r.ID)
	if err != nil {
		return fsmeta.ProbeResult{Health: fsmeta.HealthError, Reason: err.Error(), Err: err}
	}
	if r.Kind == "mount" {
		return fsmeta.MountProbe{FS: fsys, AllowSameDevice: r.AllowSameDevice != 0}.CheckDetail(ctx, r.Path, r.Sentinel)
	}
	return fsmeta.MountProbe{FS: dirOnly{fsys}, AllowSameDevice: true}.CheckDetail(ctx, r.Path, "")
}

// dirOnly makes the mount probe accept an empty directory: a library root
// with nothing in it yet is not a failure.
type dirOnly struct{ fsmeta.FS }

func (d dirOnly) ReadDir(ctx context.Context, path string) ([]fsmeta.Entry, error) {
	entries, err := d.FS.ReadDir(ctx, path)
	if err == nil && len(entries) == 0 {
		return []fsmeta.Entry{{Name: "."}}, nil
	}
	return entries, err
}

// UpsertRoot creates a storage root or updates its paths.
func (a *App) UpsertRoot(ctx context.Context, name, kind, path, mediaPath, sentinel string, sameDevice bool) error {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return fmt.Errorf("storage root path %q must be absolute", path)
	}
	if mediaPath == "" {
		mediaPath = path
	}
	defer a.RootsChanged(ctx)
	q := a.Store.Q()
	cur, err := q.GetStorageRootByName(ctx, name)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = q.InsertStorageRoot(ctx, db.InsertStorageRootParams{Name: name, Kind: kind, Path: path, MediaPath: filepath.Clean(mediaPath),
			Sentinel: sentinel, AllowSameDevice: store.Bool(sameDevice), CreatedAt: a.Store.Now()})
		return err
	case err != nil:
		return err
	case cur.Kind != kind:
		return fmt.Errorf("storage root %q already exists with kind %q", name, cur.Kind)
	}
	return q.UpdateStorageRoot(ctx, db.UpdateStorageRootParams{Path: path, MediaPath: filepath.Clean(mediaPath), Sentinel: sentinel,
		AllowSameDevice: store.Bool(sameDevice), ID: cur.ID})
}

// CountOutbound records one outbound request for the metrics endpoint.
func (a *App) CountOutbound(integration, outcome string) {
	a.mu.Lock()
	a.outbound[[2]string{integration, outcome}]++
	a.mu.Unlock()
}

// Outbound returns the outbound request counts by integration and outcome.
func (a *App) Outbound() map[[2]string]uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[[2]string]uint64, len(a.outbound))
	for k, v := range a.outbound {
		out[k] = v
	}
	return out
}

func (a *App) newNotifier(cfg mediaserver.Config, allowPrivate bool, onAttempt func(mediaserver.Attempt)) mediaserver.Notifier {
	if a.opts.NewNotifier != nil {
		return a.opts.NewNotifier(cfg, allowPrivate, onAttempt)
	}
	c := silo.New(cfg, allowPrivate)
	c.OnAttempt = onAttempt
	return c
}
