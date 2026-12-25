package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/extindex"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// Settings keys of the acquisition engine.
const (
	SettingRemoveReplaced    = "acquire.remove_replaced"
	SettingNotCachedBlock    = "acquire.not_cached_block_hours"
	SettingFailedBlock       = "acquire.failed_block_hours"
	SettingMinConfidence     = "acquire.min_confidence"
	SettingStallTimeout      = "acquire.stall_timeout_hours"
	SettingResolveTimeout    = "acquire.resolve_timeout_hours"
	SettingRemovedRecheck    = "acquire.removed_recheck_hours"
	SettingMissingBrake      = "acquire.missing_brake_percent"
	SettingBrokenGrace       = "acquire.broken_grace_hours"
	SettingHealthInterval    = "acquire.health_interval_minutes"
	SettingSearchInterval    = "search.interval_hours"
	SettingSearchFloor       = "search.floor_minutes"
	SettingSearchMaxQueries  = "search.max_queries"
	SettingPackMinMissing    = "search.pack_min_missing"
	SettingPackRetry         = "search.pack_retry_hours"
	SettingObfuscatedPacks   = "search.obfuscated_packs"
	SettingRSSInterval       = "rss.interval_minutes"
	SettingAnimeToshoEnabled = "index.animetosho.enabled"
	SettingAnimeToshoURL     = "index.animetosho.base_url"
)

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: SettingRemoveReplaced, Type: "bool", Default: false,
			Description: "Ask the backend to delete the content of a managed acquisition once it was replaced and nothing references it. Off: the content stays at the backend. It is always an API call, never a deletion in a mount."},
		SettingDef{Key: SettingNotCachedBlock, Type: "int", Default: 6, Min: 1, Max: 8760,
			Description: "Hours a release stays on the blocklist after the debrid cache did not hold it."},
		SettingDef{Key: SettingFailedBlock, Type: "int", Default: 72, Min: 1, Max: 8760,
			Description: "Hours a release stays on the blocklist after a backend failed on it."},
		SettingDef{Key: SettingMinConfidence, Type: "number", Default: 0.70, Min: 0.01, Max: 1,
			Description: "Lowest confidence of a release's episode coverage that is grabbed without a person."},
		SettingDef{Key: SettingStallTimeout, Type: "int", Default: 6, Min: 0, Max: 8760,
			Description: "Hours a job's progress at its backend may stay the same, at 0 % or at 40 %, before it is cancelled there and the next candidate is tried (cause stalled). 0 disables the timeout."},
		SettingDef{Key: SettingResolveTimeout, Type: "int", Default: 6, Min: 0, Max: 8760,
			Description: "Hours a job the backend reports complete may stay without its files on the mount before the next candidate is tried (cause unresolvable). The job is left at the backend. 0 disables the deadline."},
		SettingDef{Key: SettingRemovedRecheck, Type: "int", Default: 24, Min: 0, Max: 8760,
			Description: "Hours between checks for the files of an acquisition marked permanently removed. When they are back on a healthy mount it becomes available again; when other files hold its episodes it is retired. 0 never checks again."},
		SettingDef{Key: SettingMissingBrake, Type: "int", Default: 50, Min: 0, Max: 100,
			Description: "Percent of a storage root's acquisitions that may miss files in one health check before the check is treated as a mount or backend problem: the root is probed again and no acquisition on it moves toward removal in that pass. At least 3 must miss. 0 disables the brake."},
		SettingDef{Key: SettingBrokenGrace, Type: "int", Default: 24, Min: 0, Max: 8760,
			Description: "Hours a backend may report an acquisition broken before Kura asks it to check the entry again. Still broken: the same release is added again; still broken after a second check: the episodes are wanted and a replacement takes over the link once imported. Only the state broken acts. 0: Kura only marks the acquisition unavailable."},
		SettingDef{Key: SettingHealthInterval, Type: "int", Default: 60, Min: 0, Max: 10080,
			Description: "Minutes between checks that the files of acquisitions are still on their mount. 0 disables the check."},
		SettingDef{Key: SettingSearchInterval, Type: "int", Default: 0, Min: 0, Max: 8760,
			Description: "Hours between scheduled searches of every monitored anime, each on its own, with no cap on indexer requests. 0 (the default since 2026-12-03) leaves searching to the air-time searches and the wanted sweep (search.sweep_*), which are rate-limited."},
		SettingDef{Key: SettingSearchFloor, Type: "int", Default: 30, Min: 1, Max: 10080,
			Description: "Least minutes between two searches of the same monitor, whoever asks."},
		SettingDef{Key: SettingSearchMaxQueries, Type: "int", Default: 8, Min: 1, Max: 50,
			Description: "Most queries one search of one anime sends to each indexer."},
		SettingDef{Key: SettingPackMinMissing, Type: "int", Default: 3, Min: 0, Max: 10000,
			Description: "For an anime that has finished airing with at least this many regular episodes missing, a search looks for season packs and batches first, and for single episodes only where no acceptable pack covers them. 0: never."},
		SettingDef{Key: SettingPackRetry, Type: "int", Default: 168, Min: 1, Max: 8760,
			Description: "Hours a pack search of an anime that found no acceptable pack is not repeated; its searches meanwhile look for single episodes only."},
		SettingDef{Key: SettingObfuscatedPacks, Type: "enum", Default: acquire.ObfuscatedAvoid, Options: acquire.ObfuscatedPolicies,
			Description: "What is done with a usenet release whose NZB lists two or more video files with scrambled names (an obfuscated pack): Kura cannot tell which file is which episode, so every one goes to review. Kura reads the NZB before it submits it. avoid: the next candidate is tried, and the pack is taken only when every other candidate failed (a last resort, marked on the acquisition). allow: it is submitted like any other release. reject: it is never submitted. A release a person grabs from an interactive search is always submitted."},
		SettingDef{Key: SettingRSSInterval, Type: "int", Default: 15, Min: 0, Max: 1440,
			Description: "Minutes between RSS syncs. 0 disables them."},
		SettingDef{Key: SettingAnimeToshoEnabled, Type: "bool", Default: false,
			Description: "Ask the AnimeTosho-successor index for a torrent's file list, as manifest evidence. It never verifies content."},
		SettingDef{Key: SettingAnimeToshoURL, Type: "url", Default: extindex.DefaultBaseURL,
			Description: "Base URL of the AnimeTosho-successor JSON API."},
	)
}

// Job kinds of the acquisition engine.
const (
	KindMonitorSearch      = "monitor_search"
	KindRSSSync            = "rss_sync"
	KindAcquisitionAdvance = "acquisition_advance"
	KindAcquisitionSweep   = "acquisition_sweep"
	KindAcquisitionHealth  = "acquisition_health"
)

// SweepInterval is how often acquisitions that wait for a backend are looked
// at again.
const SweepInterval = time.Minute

type monitorSearchPayload struct {
	MonitorID int64 `json:"monitor_id"`
	Force     bool  `json:"force,omitempty"`
	// Cause is "air" for a search queued because an episode aired.
	Cause string `json:"cause,omitempty"`
}

type advancePayload struct {
	AcquisitionID int64 `json:"acquisition_id"`
}

// acquireState holds the long-lived clients: they carry rate limiters,
// response caches and sessions, so they outlive one job.
type acquireState struct {
	mu       sync.Mutex
	indexers map[int64]cachedIndexer
	backends map[int64]cachedBackend
	seadex   *seadex.Client
	seadexAt string
	extindex *extindex.Client
	extURL   string
	searches map[string]*InteractiveSearch
	// sent holds, per indexer, when the requests of the last hour were
	// sent: the hourly cap of the wanted sweep reads it. It lives in
	// memory; a restart forgets it.
	sent map[int64][]time.Time
	// engineHook is set by tests to stop the engine between steps.
	engineHook func(point string) error
	// tune adjusts the engine's settings, for tests.
	tune func(*acquire.Settings)
}

type cachedIndexer struct {
	stamp  string
	client *indexer.Client
	rss    bool
}

type cachedBackend struct {
	stamp   string
	backend acquire.Backend
	cfg     acquire.Config
}

func (a *App) acq() *acquireState {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.acquire == nil {
		a.acquire = &acquireState{indexers: map[int64]cachedIndexer{}, backends: map[int64]cachedBackend{}, searches: map[string]*InteractiveSearch{},
			sent: map[int64][]time.Time{}}
	}
	return a.acquire
}

// SetAcquireHook installs a function the acquisition engine calls between
// its steps, and a function that adjusts its settings. Tests use them.
func (a *App) SetAcquireHook(hook func(point string) error, tune func(*acquire.Settings)) {
	st := a.acq()
	st.mu.Lock()
	st.engineHook, st.tune = hook, tune
	st.mu.Unlock()
}

// IndexerConfig turns a stored indexer row into a client configuration.
func IndexerConfig(r db.Indexer) indexer.Config {
	cfg := indexer.Config{ID: r.ID, Name: r.Name, Kind: r.Kind, BaseURL: r.BaseUrl, APIKey: r.ApiKey, RatePerMinute: int(r.RatePerMinute)}
	_ = json.Unmarshal([]byte(r.Categories), &cfg.Categories)
	return cfg
}

// IndexerClient returns the client of an indexer row, reusing it while the
// row is unchanged.
func (a *App) IndexerClient(ctx context.Context, r db.Indexer) *indexer.Client {
	st := a.acq()
	allow := a.SettingBool(ctx, SettingAllowPrivate)
	stamp := fmt.Sprintf("%s|%v", r.UpdatedAt, allow)
	st.mu.Lock()
	defer st.mu.Unlock()
	if c, ok := st.indexers[r.ID]; ok && c.stamp == stamp {
		return c.client
	}
	cfg := IndexerConfig(r)
	cfg.APIKey = a.OpenSecret(UseIndexerKey, cfg.APIKey)
	if a.opts.TuneIndexer != nil {
		a.opts.TuneIndexer(&cfg)
	}
	c := indexer.New(cfg, allow)
	id := r.ID
	c.HTTP().OnAttempt = func(status int, err error) {
		a.noteIndexerRequest(id)
		outcome := "ok"
		if err != nil || status >= 400 {
			outcome = "error"
		}
		a.CountOutbound("indexer", outcome)
	}
	if a.opts.TuneIndexerClient != nil {
		a.opts.TuneIndexerClient(c)
	}
	st.indexers[r.ID] = cachedIndexer{stamp: stamp, client: c, rss: r.Rss != 0}
	return c
}

func (a *App) indexerClients(ctx context.Context) ([]*indexer.Client, map[*indexer.Client]bool, error) {
	rows, err := a.Store.Q().ListIndexers(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out []*indexer.Client
	rss := map[*indexer.Client]bool{}
	for _, r := range rows {
		if r.Enabled == 0 {
			continue
		}
		c := a.IndexerClient(ctx, r)
		out = append(out, c)
		rss[c] = r.Rss != 0
	}
	return out, rss, nil
}

// BackendConfig turns a stored backend row into an adapter configuration.
func BackendConfig(r db.Backend) acquire.Config {
	return acquire.ConfigOf(r.ID, r.Name, r.Kind, r.BaseUrl, r.Username, r.Secret, r.Category, r.DownloadDir, r.Uncached != 0)
}

// BackendAdapter returns the adapter of a backend row, reusing it while the
// row is unchanged.
func (a *App) BackendAdapter(ctx context.Context, r db.Backend) (acquire.Backend, acquire.Config, error) {
	st := a.acq()
	allow := a.SettingBool(ctx, SettingAllowPrivate)
	stamp := fmt.Sprintf("%s|%v", r.UpdatedAt, allow)
	st.mu.Lock()
	defer st.mu.Unlock()
	if c, ok := st.backends[r.ID]; ok && c.stamp == stamp {
		return c.backend, c.cfg, nil
	}
	cfg := BackendConfig(r)
	cfg.Secret = a.OpenSecret(UseBackendSecret, cfg.Secret)
	b, err := acquire.New(cfg, allow)
	if err != nil {
		return nil, cfg, err
	}
	st.backends[r.ID] = cachedBackend{stamp: stamp, backend: b, cfg: cfg}
	return b, cfg, nil
}

// SeaDexConfig returns the stored SeaDex configuration with its defaults.
func (a *App) SeaDexConfig(ctx context.Context) (seadex.Config, error) {
	return a.seaDexConfig(ctx, a.Store.Setting)
}

func (a *App) seaDexConfig(ctx context.Context, read readSetting) (seadex.Config, error) {
	var cfg seadex.Config
	_, err := read(ctx, seadex.SettingKey, &cfg)
	cfg.Normalize()
	return cfg, err
}

// SetSeaDexConfig validates and stores the SeaDex configuration.
func (a *App) SetSeaDexConfig(ctx context.Context, cfg seadex.Config) error {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := a.Store.SetSetting(ctx, seadex.SettingKey, cfg); err != nil {
		return err
	}
	return a.Store.Emit(ctx, a.Store.Q(), "settings.changed", map[string]any{"keys": []string{seadex.SettingKey}})
}

// SeaDexClient returns the client for a configuration, reusing the stored
// one while the configuration is unchanged.
func (a *App) SeaDexClient(ctx context.Context, cfg seadex.Config) *seadex.Client {
	st := a.acq()
	allow := a.SettingBool(ctx, SettingAllowPrivate)
	stamp := fmt.Sprintf("%s|%d|%v", cfg.BaseURL, cfg.CacheHours, allow)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.seadex == nil || st.seadexAt != stamp {
		st.seadex, st.seadexAt = seadex.New(cfg, allow), stamp
		if a.opts.TuneSeaDex != nil {
			a.opts.TuneSeaDex(st.seadex)
		}
	}
	return st.seadex
}

func (a *App) extIndex(ctx context.Context) *extindex.Client {
	if !a.SettingBool(ctx, SettingAnimeToshoEnabled) {
		return nil
	}
	base, _ := a.settingValue(ctx, SettingAnimeToshoURL).(string)
	st := a.acq()
	allow := a.SettingBool(ctx, SettingAllowPrivate)
	stamp := fmt.Sprintf("%s|%v", base, allow)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.extindex == nil || st.extURL != stamp {
		st.extindex, st.extURL = extindex.New(base, allow), stamp
		// The index supplies the ED2K; the AniDB file record for it comes
		// through Kura's UDP client and its limiter.
		st.extindex.AniDB = a.AniDBFile
		if a.opts.TuneExtIndex != nil {
			a.opts.TuneExtIndex(st.extindex)
		}
	}
	return st.extindex
}

// importPathMap reads import.path_map: how paths the backends and other
// managers wrote translate into Kura's namespace.
func (a *App) importPathMap(ctx context.Context) (*fsmeta.PathMap, error) {
	var pairs []fsmeta.Mapping
	if _, err := a.Store.Setting(ctx, importer.SettingPathMap, &pairs); err != nil {
		return nil, fmt.Errorf("setting %s: %w", importer.SettingPathMap, err)
	}
	return fsmeta.NewPathMap(pairs...)
}

// TargetMapper translates a link target written in another manager's
// namespace (a backend's, through import.path_map) into Kura's, for code
// outside the engine that resolves a folder of links, such as a manual
// import. It returns nil when no map is set or it cannot be read.
func (a *App) TargetMapper(ctx context.Context) func(string) string {
	m, err := a.importPathMap(ctx)
	if err != nil || m == nil {
		return nil
	}
	return func(p string) string {
		if mapped, err := m.Forward(p); err == nil {
			return mapped
		}
		return p
	}
}

// AcquireEngine builds the acquisition engine over the current settings.
// The engine keeps nothing between calls, so building one per job is cheap.
func (a *App) AcquireEngine(ctx context.Context) (*acquire.Engine, error) {
	fsys, err := a.FS()
	if err != nil {
		return nil, err
	}
	st := a.acq()
	st.mu.Lock()
	hook, tune := st.engineHook, st.tune
	st.mu.Unlock()
	e := &acquire.Engine{Store: a.Store, Log: a.Log, FS: fsys, Data: a.Data, Importer: a.Engine, Hook: hook, PathMap: a.importPathMap, Observed: a.observeProgress,
		Settings: acquire.Settings{
			RemoveReplaced: a.SettingBool(ctx, SettingRemoveReplaced),
			NotCachedBlock: time.Duration(a.SettingInt(ctx, SettingNotCachedBlock)) * time.Hour,
			FailedBlock:    time.Duration(a.SettingInt(ctx, SettingFailedBlock)) * time.Hour,
			SearchFloor:    time.Duration(a.SettingInt(ctx, SettingSearchFloor)) * time.Minute,
			MaxQueries:     int(a.SettingInt(ctx, SettingSearchMaxQueries)),
			AirDelay:       a.AirDelay(ctx),
			PackMin:        int(a.SettingInt(ctx, SettingPackMinMissing)),
			PackRetry:      time.Duration(a.SettingInt(ctx, SettingPackRetry)) * time.Hour,
		}}
	if e.Settings.PackMin == 0 {
		e.Settings.PackMin = -1 // the setting's 0 is "never"
	}
	if v, ok := a.settingValue(ctx, SettingMinConfidence).(float64); ok {
		e.Settings.MinConfidence = v
	}
	e.Settings.OwnedElsewhere = a.OwnedPolicy(ctx)
	if v, ok := a.settingValue(ctx, SettingObfuscatedPacks).(string); ok {
		e.Settings.ObfuscatedPacks = v
	}
	e.Uploads = uploadStore{dir: filepath.Join(a.DataDir, "uploads")}
	if h := a.SettingInt(ctx, SettingStallTimeout); h > 0 {
		e.Settings.StallTimeout = time.Duration(h) * time.Hour
	} else {
		e.Settings.StallTimeout = -1
	}
	if h := a.SettingInt(ctx, SettingRemovedRecheck); h > 0 {
		e.Settings.RemovedRecheck = time.Duration(h) * time.Hour
	} else {
		e.Settings.RemovedRecheck = -1
	}
	if h := a.SettingInt(ctx, SettingBrokenGrace); h > 0 {
		e.Settings.BrokenGrace = time.Duration(h) * time.Hour
	} else {
		e.Settings.BrokenGrace = -1
	}
	if p := a.SettingInt(ctx, SettingMissingBrake); p > 0 {
		e.Settings.MissingBrake = float64(p) / 100
	} else {
		e.Settings.MissingBrake = -1
	}
	if h := a.SettingInt(ctx, SettingResolveTimeout); h > 0 {
		e.Settings.ResolveTimeout = time.Duration(h) * time.Hour
	} else {
		e.Settings.ResolveTimeout = -1
	}
	if tune != nil {
		tune(&e.Settings)
	}
	// One snapshot of the ownership index per engine: an engine lives for
	// one job or one request.
	var ownedOnce sync.Once
	var ownedIx *library.OwnershipIndex
	var ownedErr error
	e.Owned = func(ctx context.Context, aid int) (*library.Ownership, error) {
		ownedOnce.Do(func() { ownedIx, ownedErr = a.OwnershipIndex(ctx) })
		if ownedErr != nil {
			return nil, ownedErr
		}
		return ownedIx.Of(aid), nil
	}
	// Download links are sealed where they are stored and opened where
	// they are submitted.
	e.Facts = a.AnimeFacts
	e.Airing = a.AiringSchedule
	e.SealPayload = func(v string) (string, error) { return a.SealSecret(UseAcquisitionPayload, v) }
	e.OpenPayload = func(v string) string { return a.OpenSecret(UseAcquisitionPayload, v) }
	e.SearchTitles = a.SearchTitles
	e.Indexers = func(ctx context.Context) ([]*indexer.Client, error) {
		clients, _, err := a.indexerClients(ctx)
		return clients, err
	}
	e.SeaDex = func(ctx context.Context, aid int) (seadex.Listing, bool) {
		cfg, err := a.SeaDexConfig(ctx)
		if err != nil || !cfg.Enabled {
			return seadex.Listing{AID: aid}, false
		}
		data, _, err := a.Data(ctx)
		if err != nil {
			return seadex.Listing{AID: aid}, false
		}
		l, err := a.SeaDexClient(ctx, cfg).ForAnime(ctx, data.Index, aid)
		if err != nil {
			a.CountOutbound("seadex", "error")
			a.Log.Warn("seadex lookup failed; the search goes on without it", "aid", aid, "error", err)
			return seadex.Listing{AID: aid}, false
		}
		a.CountOutbound("seadex", "ok")
		return l, true
	}
	e.ExtIndex = func(ctx context.Context, infoHash string) *extindex.Torrent {
		c := a.extIndex(ctx)
		if c == nil {
			return nil
		}
		t, err := c.Torrent(ctx, infoHash)
		if err != nil {
			a.CountOutbound("animetosho", "error")
			a.Log.Warn("external index lookup failed; the import goes on without it", "error", err)
			return nil
		}
		a.CountOutbound("animetosho", "ok")
		return t
	}
	e.Backend = func(ctx context.Context, id int64) (acquire.Backend, acquire.Config, error) {
		row, err := a.Store.Q().GetBackend(ctx, id)
		if err != nil {
			return nil, acquire.Config{}, fmt.Errorf("backend %d: %w", id, err)
		}
		return a.BackendAdapter(ctx, row)
	}
	e.PublishAuto = func(ctx context.Context) bool { return a.SettingBool(ctx, SettingPublishAuto) }
	e.Publish = func(ctx context.Context) error {
		pres, err := a.Store.Q().ListPresentations(ctx)
		if err != nil {
			return err
		}
		for _, p := range pres {
			out, err := a.Publish(ctx, p, PublishOptions{})
			if err != nil {
				return fmt.Errorf("publish %s: %w", p.Name, err)
			}
			if out.Result.Counts.Failed > 0 {
				return fmt.Errorf("publish %s: %d operations failed", p.Name, out.Result.Counts.Failed)
			}
		}
		return nil
	}
	e.Republish = func(ctx context.Context, removed []string) error {
		pres, err := a.Store.Q().ListPresentations(ctx)
		if err != nil {
			return err
		}
		// The links to the removed files, per presentation: a person asked
		// for exactly these to go, so they are not what the removal gate
		// is there to stop.
		expected := map[int64]int{}
		for _, t := range removed {
			links, err := a.Store.Q().ListPublishedLinksTo(ctx, t)
			if err != nil {
				return err
			}
			for _, l := range links {
				expected[l.PresentationID]++
			}
		}
		for _, p := range pres {
			out, err := a.Publish(ctx, p, PublishOptions{ExpectedRemovals: expected[p.ID]})
			// Whatever changed before a failure is still reported.
			if len(out.Result.ChangedDirs) > 0 {
				a.NotifyChanged(ctx, p.ID, a.scanDirs(ctx, p.RootPath, out.Result))
			}
			if err != nil {
				return fmt.Errorf("publish %s: %w", p.Name, err)
			}
			if out.Result.Counts.Failed > 0 {
				return fmt.Errorf("publish %s: %d operations failed", p.Name, out.Result.Counts.Failed)
			}
		}
		return nil
	}
	e.Notify = func(ctx context.Context, targets []string) error {
		pres, err := a.Store.Q().ListPresentations(ctx)
		if err != nil {
			return err
		}
		rootOf := map[int64]string{}
		for _, p := range pres {
			rootOf[p.ID] = p.RootPath
		}
		dirs := map[int64]map[string]bool{}
		for _, t := range targets {
			links, err := a.Store.Q().ListPublishedLinksTo(ctx, t)
			if err != nil {
				return err
			}
			for _, l := range links {
				if dirs[l.PresentationID] == nil {
					dirs[l.PresentationID] = map[string]bool{}
				}
				dirs[l.PresentationID][filepath.Join(rootOf[l.PresentationID], filepath.Dir(l.RelPath))] = true
			}
		}
		for presID, set := range dirs {
			list := make([]string, 0, len(set))
			for d := range set {
				list = append(list, d)
			}
			sort.Strings(list)
			a.NotifyChanged(ctx, presID, list)
		}
		return nil
	}
	e.RootHealthy = func(ctx context.Context, rootID int64) bool {
		r, err := a.Store.Q().GetStorageRoot(ctx, rootID)
		if err != nil {
			return false
		}
		return a.ProbeRoot(ctx, r).Health.OK()
	}
	e.SearchSoon = func(ctx context.Context, monitorID int64) {
		if _, _, err := a.EnqueueMonitorSearch(ctx, monitorID, false); err != nil {
			a.Log.Error("queue the monitor search", "monitor_id", monitorID, "error", err)
		}
	}
	e.Wake = func(ctx context.Context, id int64) {
		if _, _, err := a.EnqueueAdvance(ctx, id); err != nil {
			a.Log.Error("queue the acquisition job", "acquisition_id", id, "error", err)
		}
	}
	return e, nil
}

// EnqueueAdvance queues the job that moves one acquisition forward.
func (a *App) EnqueueAdvance(ctx context.Context, acquisitionID int64) (int64, bool, error) {
	return a.enqueue(ctx, KindAcquisitionAdvance, fmt.Sprintf("acquisition:%d", acquisitionID), advancePayload{AcquisitionID: acquisitionID}, store.EnqueueOptions{MaxAttempts: 5})
}

// EnqueueMonitorSearch queues a search of one monitor. force skips the floor
// between searches; the job dedupe key still allows one search per monitor
// at a time.
func (a *App) EnqueueMonitorSearch(ctx context.Context, monitorID int64, force bool) (int64, bool, error) {
	return a.enqueue(ctx, KindMonitorSearch, monitor.SearchDedupeKey(monitorID), monitorSearchPayload{MonitorID: monitorID, Force: force}, store.EnqueueOptions{})
}

// EnqueueRSSSync queues an RSS sync.
func (a *App) EnqueueRSSSync(ctx context.Context) (int64, bool, error) {
	return a.enqueue(ctx, KindRSSSync, KindRSSSync, struct{}{}, store.EnqueueOptions{})
}

// EnqueueAcquisitionSweep queues a pass over the acquisitions that wait.
func (a *App) EnqueueAcquisitionSweep(ctx context.Context) (int64, bool, error) {
	return a.enqueue(ctx, KindAcquisitionSweep, KindAcquisitionSweep, struct{}{}, store.EnqueueOptions{})
}

// EnqueueAcquisitionHealth queues a reconciliation of acquisitions with
// their mounts and backends.
func (a *App) EnqueueAcquisitionHealth(ctx context.Context) (int64, bool, error) {
	return a.enqueue(ctx, KindAcquisitionHealth, KindAcquisitionHealth, struct{}{}, store.EnqueueOptions{})
}

func (a *App) acquireHandlers() map[string]worker.Handler {
	return map[string]worker.Handler{
		KindMonitorSearch:      a.runMonitorSearch,
		KindRSSSync:            a.runRSSSync,
		KindAcquisitionAdvance: a.runAdvance,
		KindAcquisitionSweep:   a.runSweep,
		KindAcquisitionHealth:  a.runHealth,
		KindWantedSweep:        a.runWantedSweep,
	}
}

func (a *App) runMonitorSearch(ctx context.Context, j worker.Job) (any, error) {
	var p monitorSearchPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	e, err := a.AcquireEngine(ctx)
	if err != nil {
		return nil, err
	}
	opt := acquire.SearchOptions{Force: p.Force}
	if p.Cause == "air" {
		opt.Cause = "air-time search"
	}
	rep, err := e.RunMonitorSearchWith(ctx, p.MonitorID, opt)
	if err != nil {
		return nil, noData(err)
	}
	return rep, nil
}

func (a *App) runRSSSync(ctx context.Context, _ worker.Job) (any, error) {
	e, err := a.AcquireEngine(ctx)
	if err != nil {
		return nil, err
	}
	_, rss, err := a.indexerClients(ctx)
	if err != nil {
		return nil, err
	}
	rep, err := e.RSSSync(ctx, func(c *indexer.Client) bool { return rss[c] })
	if err != nil {
		return nil, noData(err)
	}
	return rep, nil
}

func (a *App) runAdvance(ctx context.Context, j worker.Job) (any, error) {
	var p advancePayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	e, err := a.AcquireEngine(ctx)
	if err != nil {
		return nil, err
	}
	res, err := e.Advance(ctx, p.AcquisitionID)
	if err == nil {
		// An import may have added an anime a reference library holds.
		a.refreshOwnershipLogged(ctx)
	}
	if err != nil {
		if ctx.Err() == nil {
			// The job is retried; the acquisition counts the error, so
			// the retries end.
			if nerr := e.NoteError(context.WithoutCancel(ctx), p.AcquisitionID, err); nerr != nil {
				a.Log.Error("record the acquisition error", "acquisition_id", p.AcquisitionID, "error", nerr)
			}
		}
		return nil, noData(err)
	}
	return res, nil
}

// SweepResult is the stored result of a sweep job.
type SweepResult struct {
	Active int `json:"active_acquisitions"`
	Queued int `json:"jobs_queued"`
}

// runSweep queues the advance job of every acquisition that still has work.
// An acquisition that waits for its backend is not polled by a job that
// sleeps: its job ends, and the sweep starts the next one.
func (a *App) runSweep(ctx context.Context, _ worker.Job) (any, error) {
	e, err := a.AcquireEngine(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := e.Active(ctx)
	if err != nil {
		return nil, err
	}
	res := SweepResult{Active: len(ids)}
	for _, id := range ids {
		if _, created, err := a.EnqueueAdvance(ctx, id); err != nil {
			return nil, err
		} else if created {
			res.Queued++
		}
	}
	return res, nil
}

func (a *App) runHealth(ctx context.Context, _ worker.Job) (any, error) {
	e, err := a.AcquireEngine(ctx)
	if err != nil {
		return nil, err
	}
	return e.Reconcile(ctx)
}

// acquireSchedules returns the recurring acquisition jobs that apply now.
func (a *App) acquireSchedules(ctx context.Context) ([]worker.Schedule, error) {
	var out []worker.Schedule
	q := a.Store.Q()
	active, err := q.ListActiveAcquisitions(ctx)
	if err != nil {
		return nil, err
	}
	if len(active) > 0 {
		out = append(out, worker.Schedule{Kind: KindAcquisitionSweep, DedupeKey: KindAcquisitionSweep, Payload: struct{}{}, Every: SweepInterval})
	}
	all, err := q.ListAcquisitions(ctx)
	if err != nil {
		return nil, err
	}
	if m := a.SettingInt(ctx, SettingHealthInterval); m > 0 && len(all) > 0 {
		out = append(out, worker.Schedule{Kind: KindAcquisitionHealth, DedupeKey: KindAcquisitionHealth, Payload: struct{}{}, Every: time.Duration(m) * time.Minute})
	}
	indexers, rss, err := a.indexerClients(ctx)
	if err != nil || len(indexers) == 0 {
		return out, err
	}
	if _, _, err := a.Data(ctx); err != nil {
		return out, nil // no dataset: a search could only fail
	}
	monitors, err := q.ListMonitors(ctx)
	if err != nil {
		return out, err
	}
	enabled := 0
	for _, m := range monitors {
		if m.Enabled == 0 || m.Mode == monitor.ModeNone {
			continue
		}
		enabled++
		if h := a.SettingInt(ctx, SettingSearchInterval); h > 0 {
			out = append(out, worker.Schedule{Kind: KindMonitorSearch, DedupeKey: monitor.SearchDedupeKey(m.ID),
				Payload: monitorSearchPayload{MonitorID: m.ID}, Every: monitor.Interval(m.ID, time.Duration(h)*time.Hour)})
		}
	}
	if m := a.SettingInt(ctx, SettingSweepInterval); m > 0 && enabled > 0 {
		out = append(out, worker.Schedule{Kind: KindWantedSweep, DedupeKey: KindWantedSweep, Payload: wantedSweepPayload{Kind: acquire.WantAll},
			Every: time.Duration(m) * time.Minute, MaxAttempts: 1})
	}
	anyRSS := false
	for _, on := range rss {
		anyRSS = anyRSS || on
	}
	if m := a.SettingInt(ctx, SettingRSSInterval); m > 0 && enabled > 0 && anyRSS {
		out = append(out, worker.Schedule{Kind: KindRSSSync, DedupeKey: KindRSSSync, Payload: struct{}{}, Every: time.Duration(m) * time.Minute})
	}
	return out, nil
}

// InteractiveSearch is a search a person started, kept for a while so that
// a result can be grabbed by its key. It lives in memory only: after a
// restart the search is simply run again.
type InteractiveSearch struct {
	ID        string
	At        time.Time
	ProfileID int64
	Result    acquire.SearchResult
	Library   acquire.Library
}

// SearchTTL is how long an interactive search can be grabbed from.
const SearchTTL = 15 * time.Minute

// KeepSearch stores an interactive search and returns its ID.
func (a *App) KeepSearch(profileID int64, res acquire.SearchResult, lib acquire.Library) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	st := a.acq()
	st.mu.Lock()
	defer st.mu.Unlock()
	now := time.Now()
	for k, s := range st.searches {
		if now.Sub(s.At) > SearchTTL || len(st.searches) >= 32 {
			delete(st.searches, k)
		}
	}
	st.searches[id] = &InteractiveSearch{ID: id, At: now, ProfileID: profileID, Result: res, Library: lib}
	return id
}

// ErrSearchExpired reports an interactive search that is no longer kept.
var ErrSearchExpired = errors.New("the search has expired; search again")

// KeptSearch returns a stored interactive search.
func (a *App) KeptSearch(id string) (*InteractiveSearch, error) {
	st := a.acq()
	st.mu.Lock()
	defer st.mu.Unlock()
	s := st.searches[id]
	if s == nil || time.Since(s.At) > SearchTTL {
		return nil, ErrSearchExpired
	}
	return s, nil
}

// AcquisitionRemoval is what RemoveAcquisition did.
type AcquisitionRemoval struct {
	acquire.RemoveResult
	// SearchQueued: a search of the acquisition's monitor was queued, so
	// that the episodes it held are looked for again.
	SearchQueued bool `json:"search_queued"`
}

// RemoveAcquisition ends an acquisition because a person asked (see
// acquire.Engine.Remove) and queues a search of its monitor, past the floor
// between searches: the episodes it held are wanted again. A release that
// was not put on the blocklist can be chosen again by that search.
func (a *App) RemoveAcquisition(ctx context.Context, id int64, opt acquire.RemoveOptions) (AcquisitionRemoval, error) {
	e, err := a.AcquireEngine(ctx)
	if err != nil {
		return AcquisitionRemoval{}, err
	}
	res, err := e.Remove(ctx, id, opt)
	out := AcquisitionRemoval{RemoveResult: res}
	if err != nil {
		return out, err
	}
	if res.MonitorID > 0 && res.From != acquire.StRetired {
		if m, merr := a.Store.Q().GetMonitor(ctx, res.MonitorID); merr == nil && m.Enabled != 0 {
			if _, _, qerr := a.EnqueueMonitorSearch(ctx, m.ID, true); qerr != nil {
				a.Log.Warn("search after a removal not queued", "monitor_id", m.ID, "error", qerr)
			} else {
				out.SearchQueued = true
			}
		}
	}
	return out, nil
}
