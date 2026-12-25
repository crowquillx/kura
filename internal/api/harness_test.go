package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store/storetest"
	"github.com/crowquillx/kura/internal/testfakes"
	"github.com/crowquillx/kura/internal/worker"
)

const (
	libRoot    = "/library"
	mountRoot  = "/mnt/debrid"
	releaseDir = "Naruto.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE"
	release    = mountRoot + "/__all__/" + releaseDir
	show       = "anime/Naruto (2002) [tvdbid-78857]"
	adminUser  = "admin"
	adminPass  = "correct horse battery"
	siloSecret = "sa_test_secret_value_1234"
)

// syncBuffer is a log sink that tests can read while the server writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// clock is the real time plus an offset tests can move.
type clock struct{ offset atomic.Int64 }

func (c *clock) Now() time.Time          { return time.Now().Add(time.Duration(c.offset.Load())) }
func (c *clock) Advance(d time.Duration) { c.offset.Add(int64(d)) }

type harness struct {
	t      *testing.T
	ctx    context.Context
	dir    string
	mem    *fsmeta.MemFS
	rt     *app.App
	srv    *Server
	ts     *httptest.Server
	worker *worker.Worker
	clock  *clock
	logs   *syncBuffer
	client *http.Client
	closed bool
	// setupDone counts calls of Config.OnSetup.
	setupDone atomic.Int64
}

type harnessOptions struct {
	dir     string
	mem     *fsmeta.MemFS
	clock   *clock
	trusted bool
	noStart bool // do not start the worker
	// debounce is the delay of media-server notifications (default 30 ms).
	debounce time.Duration
	// backoff is the worker's wait before a retry (default 20 ms, doubled up
	// to 100 ms). A test that acts while a job waits for its retry sets a long
	// one, and starts the retry itself.
	backoff time.Duration
	// setupToken and allowedHosts go to the server's Config.
	setupToken   string
	allowedHosts []string
	// baseURL is the server's public origin (Config.BaseURL).
	baseURL string
	// appOptions adjusts the application options before it is opened.
	appOptions func(*app.Options)
	// datasets, when set, imports the mapping datasets instead of the
	// fixtures under internal/mapping/testdata.
	datasets func(rt *app.App) error
}

// syntheticDatasets imports the synthetic datasets of testfakes, for
// harnessOptions.datasets.
func syntheticDatasets(t *testing.T) func(*app.App) error {
	return func(rt *app.App) error {
		lists, animap, err := testfakes.WriteDatasets(t.TempDir())
		if err != nil {
			return err
		}
		if _, err := rt.Datasets().ImportFile(context.Background(), "anime-lists", lists); err != nil {
			return err
		}
		_, err = rt.Datasets().ImportFile(context.Background(), "animap", animap)
		return err
	}
}

func newHarness(t *testing.T, o harnessOptions) *harness {
	t.Helper()
	h := &harness{t: t, ctx: context.Background(), dir: o.dir, mem: o.mem, clock: o.clock, logs: &syncBuffer{}}
	if h.dir == "" {
		h.dir = storetest.Dir(t)
	}
	if h.mem == nil {
		h.mem = fsmeta.NewMemFS()
		h.must(h.mem.AddDir(libRoot))
		h.must(h.mem.Mount(mountRoot, 7))
	}
	if h.clock == nil {
		h.clock = &clock{}
	}
	log := slog.New(slog.NewJSONHandler(h.logs, &slog.HandlerOptions{ReplaceAttr: RedactAttr}))
	if o.debounce == 0 {
		o.debounce = 30 * time.Millisecond
	}
	if o.backoff == 0 {
		o.backoff = 20 * time.Millisecond
	}
	appOpts := app.Options{DataDir: h.dir, Log: log, FS: func() (fsmeta.FS, error) { return h.mem, nil }, NotifyDebounce: o.debounce}
	if o.appOptions != nil {
		o.appOptions(&appOpts)
	}
	rt, err := app.Open(h.ctx, appOpts)
	h.must(err)
	h.rt = rt
	rt.Store.Clock = h.clock.Now
	fixtures := filepath.Join("..", "mapping", "testdata")
	if rows, _ := rt.Datasets().Status(h.ctx); len(rows) == 0 && o.datasets != nil {
		h.must(o.datasets(rt))
	} else if len(rows) == 0 {
		_, err = rt.Datasets().ImportFile(h.ctx, "anime-lists", filepath.Join(fixtures, "anime-lists.xml"))
		h.must(err)
		_, err = rt.Datasets().ImportFile(h.ctx, "animap", filepath.Join(fixtures, "animap.json"))
		h.must(err)
	}
	h.must(rt.Reload(h.ctx))
	h.worker = worker.New(worker.Config{Store: rt.Store, Owner: fmt.Sprintf("test:%p", h), Handlers: rt.Handlers(), Before: rt.RecoverAll,
		Poll: 20 * time.Millisecond, BackoffBase: o.backoff, BackoffCap: max(100*time.Millisecond, o.backoff), Log: log})
	rt.SetWake(h.worker.Wake)
	if !o.noStart {
		h.must(h.worker.Start(h.ctx))
	}
	cfg := Config{App: rt, Log: log, Argon2: Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1}, Heartbeat: 50 * time.Millisecond, StreamWriteTimeout: 300 * time.Millisecond, Version: "test", Commit: "abc1234", BuildDate: "2026-12-01T00:00:00Z",
		SetupToken: o.setupToken, BaseURL: o.baseURL, AllowedHosts: o.allowedHosts, OnSetup: func() { h.setupDone.Add(1) }}
	if o.trusted {
		cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	}
	h.srv = New(cfg)
	h.ts = httptest.NewServer(h.srv.Handler())
	jar, _ := cookiejar.New(nil)
	h.client = &http.Client{Jar: jar, Timeout: 30 * time.Second}
	t.Cleanup(h.close)
	return h
}

func (h *harness) close() {
	if h.closed {
		return
	}
	h.closed = true
	h.srv.Close()
	h.ts.CloseClientConnections()
	h.ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = h.worker.Shutdown(ctx)
	_ = h.rt.Close()
}

func (h *harness) must(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

// link adds a release file and a Sonarr-style link to it.
func (h *harness) link(linkRel, target string, size int64) {
	h.t.Helper()
	if _, err := h.mem.Lstat(h.ctx, target); err != nil {
		h.must(h.mem.AddFile(target, size))
	}
	h.must(h.mem.AddSymlink(filepath.Join(libRoot, linkRel), target))
}

// seed: a correct link (episode 1), the wrong link (S01E03 -> file 103) and
// a file linked from two names (S01E04 and S03E21 -> file 104).
func (h *harness) seed() {
	h.link(show+"/Season 01/Naruto (2002) - S01E01 - 001 - Enter Naruto Uzumaki! [DVD v4]-JySzE.mkv", release+"/Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1001)
	h.link(show+"/Season 01/Naruto (2002) - S01E03 - 003 - Sasuke and Sakura Friends or Foes [DVD v4]-JySzE.mkv", release+"/Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1103)
	h.link(show+"/Season 03/Naruto (2002) - S03E21 - 104 - Run Idate Run! [DVD v4]-JySzE.mkv", release+"/Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1104)
}

func newJar() http.CookieJar {
	jar, _ := cookiejar.New(nil)
	return jar
}

type reqOpt func(*http.Request)

func withHeader(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }
func withHost(host string) reqOpt   { return func(r *http.Request) { r.Host = host } }
func noOrigin() reqOpt              { return func(r *http.Request) { r.Header.Del("Origin") } }

type response struct {
	Status int
	Header http.Header
	Raw    []byte
	Body   map[string]any
}

// errCode returns the error code of an error response.
func (r response) errCode() string {
	e, _ := r.Body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

// do sends a request with the harness client (cookie jar). Requests that
// change state carry the Origin a browser would send.
func (h *harness) do(method, path string, body any, opts ...reqOpt) response {
	h.t.Helper()
	return h.doWith(h.client, method, path, body, opts...)
}

func (h *harness) doWith(c *http.Client, method, path string, body any, opts ...reqOpt) response {
	h.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		h.must(err)
		rd = bytes.NewReader(raw)
	}
	full := Prefix + path
	if strings.HasPrefix(path, SonarrPrefix+"/") || strings.HasPrefix(path, RadarrPrefix+"/") {
		// The Sonarr- and Radarr-compatible APIs are not under /api/v1.
		full = path
	}
	req, err := http.NewRequest(method, h.ts.URL+full, rd)
	h.must(err)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", h.ts.URL)
	}
	for _, o := range opts {
		o(req)
	}
	res, err := c.Do(req)
	h.must(err)
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	h.must(err)
	out := response{Status: res.StatusCode, Header: res.Header, Raw: raw}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		_ = json.Unmarshal(raw, &out.Body)
	}
	return out
}

// want fails unless the response has the status.
func (h *harness) want(r response, status int) response {
	h.t.Helper()
	if r.Status != status {
		h.t.Fatalf("status %d, want %d: %s", r.Status, status, r.Raw)
	}
	return r
}

func (h *harness) setupAndLogin() {
	h.t.Helper()
	h.want(h.do("POST", "/setup", M{"username": adminUser, "password": adminPass}), 201)
	h.want(h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
}

// waitJob polls a job until it leaves the queue and returns it.
func (h *harness) waitJob(id float64) map[string]any {
	h.t.Helper()
	return h.waitJobWithin(id, 30*time.Second, 15*time.Millisecond)
}

func (h *harness) waitJobWithin(id float64, timeout, poll time.Duration) map[string]any {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		j := h.want(h.do("GET", fmt.Sprintf("/jobs/%d", int64(id)), nil), 200).Body
		switch j["state"] {
		case "succeeded", "failed", "cancelled":
			return j
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("job %v did not finish: %v", id, j)
		}
		time.Sleep(poll)
	}
}

// runJob posts to an enqueueing route and waits for the job to succeed.
func (h *harness) runJob(path string, body any) map[string]any {
	h.t.Helper()
	return h.runJobWithin(path, body, 30*time.Second, 15*time.Millisecond)
}

func (h *harness) runJobWithin(path string, body any, timeout, poll time.Duration) map[string]any {
	h.t.Helper()
	r := h.want(h.do("POST", path, body), 202)
	j := h.waitJobWithin(r.Body["job_id"].(float64), timeout, poll)
	if j["state"] != "succeeded" {
		h.t.Fatalf("job from %s: %v", path, j)
	}
	return j
}

func (h *harness) addRoots() (libID, mountID float64) {
	h.t.Helper()
	lib := h.want(h.do("POST", "/storage/roots", M{"name": "reference", "kind": "library", "path": libRoot, "media_path": "/media/library"}), 201)
	mnt := h.want(h.do("POST", "/storage/roots", M{"name": "debrid", "kind": "mount", "path": mountRoot, "media_path": "/media/remote", "sentinel": "__all__"}), 201)
	return lib.Body["id"].(float64), mnt.Body["id"].(float64)
}

func items(r response) []map[string]any {
	var out []map[string]any
	list, _ := r.Body["items"].([]any)
	for _, it := range list {
		out = append(out, it.(map[string]any))
	}
	return out
}

// eventually polls cond for up to ten seconds.
func (h *harness) eventually(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// waitImported waits until an acquisition is available and its import settled.
func (h *harness) waitImported(what string, id any) {
	h.t.Helper()
	h.eventually(what, func() bool {
		a := h.want(h.do("GET", fmt.Sprintf("/acquisitions/%v", id), nil), 200).Body
		return a["state"] == "available" && a["import_step"] == "settled"
	})
}

// fakeSilo records the scan requests it receives.
type fakeSilo struct {
	mu       sync.Mutex
	ts       *httptest.Server
	requests []siloRequest
	// fail makes the next n scan requests answer 503.
	fail int
	// failPath makes every scan request for that path answer 503.
	failPath string
}

type siloRequest struct {
	Method, Path, Auth, ContentType string
	Body                            map[string]any
}

func newFakeSilo(t *testing.T) *fakeSilo {
	f := &fakeSilo{}
	f.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req := siloRequest{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"), ContentType: r.Header.Get("Content-Type")}
		_ = json.Unmarshal(raw, &req.Body)
		f.mu.Lock()
		f.requests = append(f.requests, req)
		failing := f.fail > 0 && r.URL.Path == "/api/v2/scan"
		if failing {
			f.fail--
		}
		if p, _ := req.Body["path"].(string); f.failPath != "" && p == f.failPath && r.URL.Path == "/api/v2/scan" {
			failing = true
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Header.Get("Authorization") != "Bearer "+siloSecret:
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"type":"https://silo.invalid/problems/invalid_token","title":"Invalid token"}`)
		case failing:
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"title":"dependency unavailable"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/scan/capabilities":
			fmt.Fprint(w, `{"state":"available"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/scan":
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"status":"accepted","mode":"subtree","library_id":"7"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.ts.Close)
	return f
}

func (f *fakeSilo) scans() []siloRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []siloRequest
	for _, r := range f.requests {
		if r.Path == "/api/v2/scan" {
			out = append(out, r)
		}
	}
	return out
}
