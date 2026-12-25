package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/anidb"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// SettingKeyAniDB is the settings key of the AniDB configuration. It holds
// the account password, so it is not part of SettingDefs and never
// returned by GET /settings.
const SettingKeyAniDB = "anidb"

// SettingAniDBImages turns poster download from AniDB's image host on.
const SettingAniDBImages = "metadata.anidb_images"

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: library.SettingTitleOrder, Type: "lang_list", Default: library.DefaultTitleOrder,
			Description: "Languages, most wanted first, of the title written to tvshow.nfo and of episode titles: the official title in the first language that has one, else the anime's main title. Folder and link names do not change with it."},
		SettingDef{Key: SettingAniDBImages, Type: "bool", Default: false,
			Description: "Download each anime's poster from AniDB's image host and publish it as poster.<ext>. Off by default: the terms for automated image downloads are not known."},
	)
}

// AniDBSettings is the stored AniDB configuration.
type AniDBSettings struct {
	// Enabled is the switch for everything: off, no request of any kind
	// leaves Kura for AniDB.
	Enabled bool `json:"enabled"`
	// HTTPEnabled and UDPEnabled switch the two channels separately.
	HTTPEnabled bool `json:"http_enabled"`
	UDPEnabled  bool `json:"udp_enabled"`
	// The HTTP and the UDP API are registered separately at AniDB, each
	// with its own client name and version.
	HTTPClient        string `json:"http_client"`
	HTTPClientVersion int    `json:"http_client_version"`
	UDPClient         string `json:"udp_client"`
	UDPClientVersion  int    `json:"udp_client_version"`
	Username          string `json:"username"`
	// Password is write-only: accepted by SetAniDBSettings, never returned
	// by the API. Empty in an update keeps the stored one.
	Password        string `json:"password,omitempty"`
	HTTPDailyBudget int    `json:"http_daily_budget"`
	UDPDailyBudget  int    `json:"udp_daily_budget"`
	// UDPLocalPort is the local port of the UDP socket; 0 lets the
	// operating system choose.
	UDPLocalPort int `json:"udp_local_port"`
	// UDPKeepAlive sends a PING on an idle session so a NAT mapping
	// survives. Off by default.
	UDPKeepAlive bool `json:"udp_keepalive"`
	// MetadataBackfill fetches metadata for library anime on a schedule;
	// FileLookups asks for file records by size and ED2K on a schedule.
	MetadataBackfill bool `json:"metadata_backfill"`
	FileLookups      bool `json:"file_lookups"`
}

// DefaultAniDBSettings is the configuration before an operator touched it:
// everything off at the main switch, nothing registered.
func DefaultAniDBSettings() AniDBSettings {
	return AniDBSettings{HTTPEnabled: true, UDPEnabled: true, HTTPDailyBudget: anidb.DefaultHTTPDailyBudget, UDPDailyBudget: anidb.DefaultUDPDailyBudget,
		MetadataBackfill: true, FileLookups: true}
}

// Limits of the budgets an operator may set. The upper bounds keep a typing
// mistake from turning Kura into the kind of client AniDB bans.
const (
	MaxHTTPDailyBudget = 200
	MaxUDPDailyBudget  = 2000
)

var clientName = regexp.MustCompile(`^[A-Za-z0-9]{0,32}$`)

// Validate checks the configuration. Fields maps a field to what is wrong
// with it.
func (s AniDBSettings) Validate() map[string]string {
	bad := map[string]string{}
	if !clientName.MatchString(s.HTTPClient) {
		bad["http_client"] = "letters and digits only, at most 32"
	}
	if !clientName.MatchString(s.UDPClient) {
		bad["udp_client"] = "letters and digits only, at most 32"
	}
	if s.HTTPClientVersion < 0 || s.HTTPClientVersion > 9999 {
		bad["http_client_version"] = "a whole number from 0 to 9999"
	}
	if s.UDPClientVersion < 0 || s.UDPClientVersion > 9999 {
		bad["udp_client_version"] = "a whole number from 0 to 9999"
	}
	if len(s.Username) > 64 || strings.ContainsAny(s.Username, "\r\n\x00") {
		bad["username"] = "at most 64 characters, on one line"
	}
	if len(s.Password) > 256 || strings.ContainsAny(s.Password, "\r\n\x00") {
		bad["password"] = "at most 256 characters, on one line"
	}
	if s.HTTPDailyBudget < 1 || s.HTTPDailyBudget > MaxHTTPDailyBudget {
		bad["http_daily_budget"] = fmt.Sprintf("a whole number from 1 to %d", MaxHTTPDailyBudget)
	}
	if s.UDPDailyBudget < 1 || s.UDPDailyBudget > MaxUDPDailyBudget {
		bad["udp_daily_budget"] = fmt.Sprintf("a whole number from 1 to %d", MaxUDPDailyBudget)
	}
	if s.UDPLocalPort != 0 && (s.UDPLocalPort < 1025 || s.UDPLocalPort > 65535) {
		bad["udp_local_port"] = "0, or a port from 1025 to 65535"
	}
	return bad
}

// HTTPConfigured and UDPConfigured report whether a channel has what it
// needs to send anything.
func (s AniDBSettings) HTTPConfigured() bool {
	return s.Enabled && s.HTTPEnabled && s.HTTPClient != "" && s.HTTPClientVersion > 0
}

func (s AniDBSettings) UDPConfigured() bool {
	return s.Enabled && s.UDPEnabled && s.UDPClient != "" && s.UDPClientVersion > 0 && s.Username != "" && s.Password != ""
}

// AniDBSettings returns the stored configuration, password included.
// Callers must not log or return Password.
func (a *App) AniDBSettings(ctx context.Context) (AniDBSettings, error) {
	return a.anidbSettings(ctx, a.Store.Setting)
}

// AniDBSettingsForUpdate is AniDBSettings for a caller that changes the
// configuration and stores it again (store.SettingForUpdate).
func (a *App) AniDBSettingsForUpdate(ctx context.Context) (AniDBSettings, error) {
	return a.anidbSettings(ctx, a.Store.SettingForUpdate)
}

func (a *App) anidbSettings(ctx context.Context, read readSetting) (AniDBSettings, error) {
	cfg := DefaultAniDBSettings()
	_, err := read(ctx, SettingKeyAniDB, &cfg)
	cfg.Password = a.OpenSecret(UseAniDBPassword, cfg.Password)
	return cfg, err
}

// ErrInvalidAniDBSettings carries the invalid fields of a configuration.
type ErrInvalidAniDBSettings struct{ Fields map[string]string }

func (e *ErrInvalidAniDBSettings) Error() string { return "the AniDB settings are not valid" }

// SetAniDBSettings validates and stores the configuration. An empty
// password keeps the stored one; clearPassword removes it. A back-off that
// came from the old configuration (a refused login, a refused client) is
// lifted; a ban is not.
func (a *App) SetAniDBSettings(ctx context.Context, cfg AniDBSettings, clearPassword bool) error {
	cur, err := a.AniDBSettingsForUpdate(ctx)
	if err != nil {
		return err
	}
	switch {
	case clearPassword:
		cfg.Password = ""
	case cfg.Password == "":
		cfg.Password = cur.Password
	}
	if bad := cfg.Validate(); len(bad) > 0 {
		return &ErrInvalidAniDBSettings{Fields: bad}
	}
	stored := cfg
	if stored.Password, err = a.SealSecret(UseAniDBPassword, cfg.Password); err != nil {
		return err
	}
	if err := a.Store.SetSetting(ctx, SettingKeyAniDB, stored); err != nil {
		return err
	}
	if err := a.Store.Emit(ctx, a.Store.Q(), "settings.changed", map[string]any{"keys": []string{SettingKeyAniDB}}); err != nil {
		return err
	}
	c := a.anidbClients(ctx)
	if cfg.HTTPClient != cur.HTTPClient || cfg.HTTPClientVersion != cur.HTTPClientVersion {
		if err := c.http.Limiter().ClearSoft(ctx); err != nil {
			return err
		}
	}
	if cfg.UDPClient != cur.UDPClient || cfg.UDPClientVersion != cur.UDPClientVersion || cfg.Username != cur.Username || cfg.Password != cur.Password {
		if err := c.udp.Limiter().ClearSoft(ctx); err != nil {
			return err
		}
	}
	return nil
}

// anidbStore keeps limiter state and the HTTP reply cache in SQL.
type anidbStore struct{ st *store.Store }

func (s anidbStore) LoadState(ctx context.Context, channel string) ([]byte, error) {
	v, err := s.st.Q().GetAniDBState(ctx, channel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return []byte(v), err
}

// PeekState is LoadState for a status report: it does not wait for a write
// transaction (anidb.StatePeeker).
func (s anidbStore) PeekState(ctx context.Context, channel string) ([]byte, error) {
	v, err := s.st.Keyed().GetAniDBState(ctx, channel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return []byte(v), err
}

func (s anidbStore) SaveState(ctx context.Context, channel string, value []byte) error {
	return s.st.Q().UpsertAniDBState(ctx, db.UpsertAniDBStateParams{Channel: channel, Value: string(value), UpdatedAt: s.st.Now()})
}

func (s anidbStore) Get(ctx context.Context, aid int) (*anidb.CacheEntry, error) {
	return cachedAniDBReply(ctx, s.st.Q(), aid)
}

// cachedAniDBReply reads one row of the HTTP reply cache; nil when there is
// none.
func cachedAniDBReply(ctx context.Context, q *db.Queries, aid int) (*anidb.CacheEntry, error) {
	r, err := q.GetAniDBHTTPCache(ctx, int64(aid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	at, err := store.ParseTime(r.FetchedAt)
	if err != nil {
		return nil, err
	}
	return &anidb.CacheEntry{AID: aid, FetchedAt: at, NotFound: r.NotFound != 0, Finished: r.Finished != 0, Body: r.Body}, nil
}

func (s anidbStore) Put(ctx context.Context, e anidb.CacheEntry) error {
	body := e.Body
	if body == nil {
		body = []byte{}
	}
	return s.st.Q().UpsertAniDBHTTPCache(ctx, db.UpsertAniDBHTTPCacheParams{Aid: int64(e.AID), FetchedAt: store.FormatTime(e.FetchedAt),
		NotFound: store.Bool(e.NotFound), Finished: store.Bool(e.Finished), Body: body})
}

// storeClock is the limiter clock: the store's clock, so that tests move
// one clock for everything.
type storeClock struct {
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

func (c storeClock) Now() time.Time { return c.now() }

func (c storeClock) Sleep(ctx context.Context, d time.Duration) error { return c.sleep(ctx, d) }

// anidbState holds the long-lived AniDB clients: the UDP client owns the
// one socket and the session, so it must outlive a job.
type anidbState struct {
	mu      sync.Mutex
	stamps  [3]string
	clients *anidbClients
	metrics anidb.Metrics
}

type anidbClients struct {
	http   *anidb.HTTP
	udp    *anidb.UDP
	images *anidb.Images
	cfg    AniDBSettings
}

// anidbConfigs turns a configuration into what the clients are built from.
func (a *App) anidbConfigs(ctx context.Context, cfg AniDBSettings) (anidb.HTTPConfig, anidb.UDPConfig, anidb.ImagesConfig, anidb.Deps) {
	allow := a.SettingBool(ctx, SettingAllowPrivate)
	images := a.SettingBool(ctx, SettingAniDBImages)
	hc := anidb.HTTPConfig{Enabled: cfg.Enabled && cfg.HTTPEnabled, Client: cfg.HTTPClient, ClientVer: cfg.HTTPClientVersion,
		AllowPrivate: allow, DailyBudget: cfg.HTTPDailyBudget}
	uc := anidb.UDPConfig{Enabled: cfg.Enabled && cfg.UDPEnabled, Client: cfg.UDPClient, ClientVer: cfg.UDPClientVersion, User: cfg.Username, Pass: cfg.Password,
		AllowPrivate: allow, DailyBudget: cfg.UDPDailyBudget, LocalPort: cfg.UDPLocalPort, KeepAlive: cfg.UDPKeepAlive}
	ic := anidb.ImagesConfig{Enabled: cfg.HTTPConfigured() && images, Dir: filepath.Join(a.DataDir, "anidb", "images"), AllowPrivate: allow}
	st := &a.anidbSt
	deps := anidb.Deps{State: anidbStore{a.Store}, Cache: anidbStore{a.Store}, Metrics: &st.metrics,
		Clock: storeClock{now: func() time.Time { return a.Store.Clock() }, sleep: anidb.RealClock().Sleep}}
	if a.opts.TuneAniDB != nil {
		a.opts.TuneAniDB(&hc, &uc, &ic, &deps)
	}
	return hc, uc, ic, deps
}

// anidbClients returns the clients for the stored configuration, building
// them anew when it changed. Unconfigured clients are returned too: their
// every call answers ErrNotConfigured or ErrDisabled and sends nothing.
func (a *App) anidbClients(ctx context.Context) *anidbClients {
	cfg, err := a.AniDBSettings(ctx)
	if err != nil {
		a.Log.Error("read AniDB settings", "error", err)
		cfg = DefaultAniDBSettings()
	}
	hc, uc, ic, deps := a.anidbConfigs(ctx, cfg)
	// One stamp per channel: a change that does not concern the UDP client
	// must not cost it its socket and its session.
	stamps := [3]string{fmt.Sprintf("%+v", hc), fmt.Sprintf("%+v", uc), fmt.Sprintf("%+v", ic)}
	st := &a.anidbSt
	st.mu.Lock()
	defer st.mu.Unlock()
	old := st.clients
	if old != nil && st.stamps == stamps {
		if old.cfg != cfg {
			// A change that concerns no client (a schedule switch).
			old = &anidbClients{http: old.http, udp: old.udp, images: old.images, cfg: cfg}
			st.clients = old
		}
		return old
	}
	next := &anidbClients{cfg: cfg}
	if old != nil && st.stamps[0] == stamps[0] {
		next.http = old.http
	} else {
		next.http = anidb.NewHTTP(hc, deps)
	}
	if old != nil && st.stamps[1] == stamps[1] {
		next.udp = old.udp
	} else {
		if old != nil {
			// The old client holds the socket and maybe a session. The
			// logout is one more packet through the same limiter, before
			// the new client sends anything.
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			if err := old.udp.Close(c); err != nil {
				a.Log.Debug("AniDB logout", "error", err)
			}
			cancel()
		}
		next.udp = anidb.NewUDP(uc, deps)
	}
	if old != nil && st.stamps[2] == stamps[2] {
		next.images = old.images
	} else {
		next.images = anidb.NewImages(ic, deps)
	}
	st.clients, st.stamps = next, stamps
	return next
}

// closeAniDB logs out and closes the UDP socket, when there is one.
func (a *App) closeAniDB() {
	st := &a.anidbSt
	st.mu.Lock()
	c := st.clients
	st.clients, st.stamps = nil, [3]string{}
	st.mu.Unlock()
	if c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.udp.Close(ctx); err != nil {
		a.Log.Debug("AniDB logout", "error", err)
	}
}

// AniDBMetrics returns the request, cache-hit and back-off counters since
// start-up.
func (a *App) AniDBMetrics() (requests, cacheHits, backoffs []anidb.Count) {
	return a.anidbSt.metrics.Snapshot()
}

// AniDBStatus is the state of the AniDB integration.
type AniDBStatus struct {
	Enabled        bool `json:"enabled"`
	HTTPConfigured bool `json:"http_configured"`
	UDPConfigured  bool `json:"udp_configured"`
	ImagesEnabled  bool `json:"images_enabled"`
	// State is "disabled", "not_configured", "ok" or "backoff"; Banned is
	// true when a channel is in the back-off that follows a ban reply.
	State       string              `json:"state"`
	Banned      bool                `json:"banned"`
	HTTP        anidb.LimiterStatus `json:"http"`
	UDP         anidb.LimiterStatus `json:"udp"`
	Images      anidb.LimiterStatus `json:"images"`
	UDPSession  bool                `json:"udp_session"`
	CacheSize   AniDBCacheSize      `json:"cache"`
	Metadata    AniDBMetadataCounts `json:"metadata"`
	FileLookups map[string]int64    `json:"file_lookups"`
	// FoundBy counts the found lookups by who supplied the record:
	// "anizip-files" or "anidb-udp".
	FoundBy map[string]int64 `json:"file_lookups_found_by"`
	// AniZipFiles is ani.zip's file-record channel, which is asked before
	// the UDP API.
	AniZipFiles AniZipFilesStatus `json:"anizip_files"`
	// QueueLength is the work waiting for a turn: anime whose metadata is
	// due plus file lookups that are due.
	QueueLength int64         `json:"queue_length"`
	Requests    []anidb.Count `json:"requests"`
	CacheHits   []anidb.Count `json:"cache_hits"`
	Backoffs    []anidb.Count `json:"backoffs"`
}

// AniDBCacheSize is the size of the HTTP reply cache.
type AniDBCacheSize struct {
	Entries int64 `json:"entries"`
	Bytes   int64 `json:"bytes"`
}

// AniDBMetadataCounts counts stored and due anime metadata.
type AniDBMetadataCounts struct {
	Anime int64 `json:"anime"`
	Due   int64 `json:"due"`
	// DueCovered is how many of the due anime ani.zip already covers; the
	// backfill takes them last.
	DueCovered int64 `json:"due_covered"`
}

// AniDBStatus reports the limiters, the cache and the queues. It sends
// nothing.
func (a *App) AniDBStatus(ctx context.Context) (AniDBStatus, error) {
	c := a.anidbClients(ctx)
	out := AniDBStatus{Enabled: c.cfg.Enabled, HTTPConfigured: c.cfg.HTTPConfigured(), UDPConfigured: c.cfg.UDPConfigured(),
		ImagesEnabled: c.cfg.HTTPConfigured() && a.SettingBool(ctx, SettingAniDBImages), UDPSession: c.udp.LoggedIn(), FileLookups: map[string]int64{}}
	var err error
	if out.HTTP, err = c.http.Limiter().Status(ctx); err != nil {
		return out, err
	}
	if out.UDP, err = c.udp.Limiter().Status(ctx); err != nil {
		return out, err
	}
	if out.Images, err = c.images.Limiter().Status(ctx); err != nil {
		return out, err
	}
	out.Banned = out.HTTP.Banned || out.UDP.Banned || out.Images.Banned
	switch {
	case !out.Enabled:
		out.State = "disabled"
	case out.HTTP.BackoffUntil != nil || out.UDP.BackoffUntil != nil:
		out.State = "backoff"
	case !out.HTTPConfigured && !out.UDPConfigured:
		out.State = "not_configured"
	default:
		out.State = "ok"
	}
	q := a.Store.R()
	size, err := q.AniDBHTTPCacheSize(ctx)
	if err != nil {
		return out, err
	}
	out.CacheSize = AniDBCacheSize{Entries: size.Entries, Bytes: size.Bytes}
	if out.Metadata.Anime, err = q.CountAniDBAnime(ctx); err != nil {
		return out, err
	}
	cands, err := a.metadataCandidates(ctx, c, q)
	if err != nil {
		return out, err
	}
	out.Metadata.Due = int64(len(cands))
	for _, cand := range cands {
		if cand.Covered {
			out.Metadata.DueCovered++
		}
	}
	rows, err := q.CountAniDBFileLookupsByState(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.FileLookups[r.State] = r.N
	}
	srcs, err := q.CountFoundAniDBFileLookupsBySource(ctx)
	if err != nil {
		return out, err
	}
	out.FoundBy = map[string]int64{}
	for _, r := range srcs {
		out.FoundBy[r.Source] = r.N
	}
	if out.AniZipFiles, err = a.AniZipFilesStatus(ctx); err != nil {
		return out, err
	}
	// "due" is what AniDB's UDP API would be asked now: with the ani.zip
	// channel on, only what ani.zip holds no record for.
	due, err := q.CountDueAniDBFileLookups(ctx, db.CountDueAniDBFileLookupsParams{Now: store.NullString(a.Store.Now()), AnizipFirst: store.Bool(out.AniZipFiles.Enabled)})
	if err != nil {
		return out, err
	}
	out.FileLookups["due"] = due
	out.QueueLength = out.Metadata.Due + due + out.AniZipFiles.Lookups["due"]
	out.Requests, out.CacheHits, out.Backoffs = a.AniDBMetrics()
	return out, nil
}

// AniDBHealth is the little the public health check says about AniDB.
type AniDBHealth struct {
	State        string     `json:"state"`
	Banned       bool       `json:"banned"`
	BackoffUntil *time.Time `json:"backoff_until"`
}

// AniDBHealth reports whether the integration is in use and whether a
// back-off is in force, from the settings and the two limiter rows alone.
func (a *App) AniDBHealth(ctx context.Context) AniDBHealth {
	c := a.anidbClients(ctx)
	h, herr := c.http.Limiter().Status(ctx)
	u, uerr := c.udp.Limiter().Status(ctx)
	if herr != nil || uerr != nil {
		return AniDBHealth{State: "unknown"}
	}
	out := AniDBHealth{State: "ok", Banned: h.Banned || u.Banned}
	for _, until := range []*time.Time{h.BackoffUntil, u.BackoffUntil} {
		if until != nil && (out.BackoffUntil == nil || until.After(*out.BackoffUntil)) {
			out.BackoffUntil = until
		}
	}
	switch {
	case !c.cfg.Enabled:
		out.State = "disabled"
	case out.BackoffUntil != nil:
		out.State = "backoff"
	case !c.cfg.HTTPConfigured() && !c.cfg.UDPConfigured():
		out.State = "not_configured"
	}
	return out
}

// AniDBTestResult is the outcome of TestAniDB.
type AniDBTestResult struct {
	OK   bool          `json:"ok"`
	UDP  AniDBTestStep `json:"udp_ping"`
	Auth AniDBTestStep `json:"udp_auth"`
	HTTP AniDBTestStep `json:"http"`
	AID  int           `json:"http_aid"`
	Stat AniDBStatus   `json:"status"`
	// Draft is true when the test ran with a configuration from the
	// request instead of the stored one.
	Draft bool `json:"draft"`
}

// AniDBTestStep is one step of the test.
type AniDBTestStep struct {
	// Outcome is "ok", "skipped" or "failed".
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
}

// AniDBTestAID is the anime the HTTP test asks for: a small, old entry.
const AniDBTestAID = 1

func anidbStep(err error, okDetail string) AniDBTestStep {
	switch {
	case err == nil:
		return AniDBTestStep{Outcome: "ok", Detail: okDetail}
	case errors.Is(err, anidb.ErrNotConfigured), errors.Is(err, anidb.ErrDisabled):
		return AniDBTestStep{Outcome: "skipped", Detail: err.Error()}
	}
	return AniDBTestStep{Outcome: "failed", Detail: err.Error()}
}

// TestAniDB sends a UDP PING, a UDP AUTH and one HTTP request for a fixed
// anime, each through its limiter and its back-off like any other request:
// a test can be refused by a ban or by the budget, and it cannot get
// around the 24-hour rule for the same anime (a second test within a day
// is answered from the cache).
func (a *App) TestAniDB(ctx context.Context) (AniDBTestResult, error) {
	c := a.anidbClients(ctx)
	return a.testAniDB(ctx, c.http, c.udp)
}

func (a *App) testAniDB(ctx context.Context, hc *anidb.HTTP, uc *anidb.UDP) (AniDBTestResult, error) {
	res := AniDBTestResult{AID: AniDBTestAID}
	res.UDP = anidbStep(uc.Ping(ctx), "300 PONG")
	if res.UDP.Outcome == "failed" {
		res.Auth = AniDBTestStep{Outcome: "skipped", Detail: "the PING failed"}
	} else {
		res.Auth = anidbStep(uc.Auth(ctx), "login accepted")
	}
	_, info, err := hc.Anime(ctx, AniDBTestAID, false)
	switch {
	case errors.Is(err, anidb.ErrNotFound):
		res.HTTP = AniDBTestStep{Outcome: "ok", Detail: "the API answered: no such anime"}
	case err == nil && info.FromCache:
		res.HTTP = AniDBTestStep{Outcome: "ok", Detail: "answered from the cache; the same anime is not requested twice within a day"}
	default:
		res.HTTP = anidbStep(err, "anime received")
	}
	res.OK = res.UDP.Outcome == "ok" && res.Auth.Outcome == "ok" && res.HTTP.Outcome == "ok"
	var serr error
	res.Stat, serr = a.AniDBStatus(ctx)
	return res, serr
}

// TestAniDBDraft runs the same three steps with a configuration that is
// not stored: the operator tries a client name or a password before saving
// it. An empty password in the draft stands for the stored one. Nothing is
// stored, and nothing gets around the limiters: the draft clients share the
// persisted state, the queue and the reply cache of each channel with the
// stored ones, so a ban, a back-off and the daily budget hold, and a
// refusal the draft earns (a bad login) backs the channel off like any
// other. The stored UDP client is logged out first, because both would
// use the one local port; it logs in again when next needed.
func (a *App) TestAniDBDraft(ctx context.Context, cfg AniDBSettings) (AniDBTestResult, error) {
	cur, err := a.AniDBSettings(ctx)
	if err != nil {
		return AniDBTestResult{}, err
	}
	if cfg.Password == "" {
		cfg.Password = cur.Password
	}
	if bad := cfg.Validate(); len(bad) > 0 {
		return AniDBTestResult{}, &ErrInvalidAniDBSettings{Fields: bad}
	}
	if cfg == cur {
		return a.TestAniDB(ctx)
	}
	a.closeAniDB()
	hc, uc, _, deps := a.anidbConfigs(ctx, cfg)
	udp := anidb.NewUDP(uc, deps)
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := udp.Close(c); err != nil {
			a.Log.Debug("AniDB logout", "error", err)
		}
	}()
	res, err := a.testAniDB(ctx, anidb.NewHTTP(hc, deps), udp)
	res.Draft = true
	return res, err
}
