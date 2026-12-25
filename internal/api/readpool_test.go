package api

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// holdWriter opens a write transaction, as an import does, and keeps it
// open until the returned function is called. Everything that asks for the
// writer connection waits meanwhile.
func (h *harness) holdWriter() (release func()) {
	h.t.Helper()
	held, let, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- h.rt.Store.Tx(h.ctx, func(q *db.Queries) error {
			// A row is written, so that the transaction holds what a real
			// one holds.
			err := h.rt.Store.Emit(h.ctx, q, "test.held", M{})
			close(held)
			<-let
			return err
		})
	}()
	<-held
	var once sync.Once
	release = func() {
		once.Do(func() {
			close(let)
			h.must(<-done)
		})
	}
	h.t.Cleanup(release)
	return release
}

// impatient is a client that gives up long before a held writer is let go,
// and long after a read that waits for nothing has answered.
func impatient(jar http.CookieJar) *http.Client {
	return &http.Client{Jar: jar, Timeout: 5 * time.Second}
}

func apiKeyOpt(key string) reqOpt { return withHeader(apiKeyHeader, key) }

func (h *harness) newKey(scopes ...string) (id float64, key string) {
	h.t.Helper()
	return h.newKeyWith(h.client, scopes...)
}

func (h *harness) newKeyWith(c *http.Client, scopes ...string) (id float64, key string) {
	h.t.Helper()
	b := h.want(h.doWith(c, "POST", "/auth/api-keys", M{"name": "k", "scopes": scopes}), 201).Body
	return b["id"].(float64), b["key"].(string)
}

func (h *harness) origin() *url.URL {
	u, err := url.Parse(h.ts.URL)
	h.must(err)
	return u
}

// readsOnWriter are the GET routes that still wait for a write transaction,
// with what reads there. A route is added here only with a reason.
var readsOnWriter = map[string]string{}

func init() {
	external := "App.loadExternal reads the stored AniList and ani.zip records on the writer"
	for _, p := range []string{"/anime", "/anime/{id}", "/anime/by-aid/{aid}", "/anime/{id}/episodes", "/anime/{id}/related",
		"/anime/{id}/poster", "/episodes/{id}/still", "/catalog/search", "/catalog/{aid}/poster", "/identifications/{id}/candidates", "/ownership",
		"/wanted", "/calendar", "/calendar.ics", "/anilist/suggestions", "/metadata/status",
		"/presentations/{id}/shows/{show_id}/seasons/{season}/poster"} {
		readsOnWriter[p] = external
	}
	readsOnWriter["/presentations/{id}/shows"] = "built from the inputs a publish is planned from (library.Load)"
	readsOnWriter["/monitors/{id}/wanted"] = "the engine's wanted set decides what is grabbed"
	readsOnWriter[aniListCallbackPath] = "it completes an authorization: it spends the stored state"
	readsOnWriter["/system/tasks"] = "the scheduler's own plan decides what is queued"
}

// fullHarness is a server with a row behind every GET route that takes an
// ID, and the path values that name those rows.
func fullHarness(t *testing.T) (*harness, func(rt Route) string) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.seed()
	h.setupAndLogin()
	h.addRoots()
	profile := h.defaultProfile()
	id := func(path string, body M) float64 {
		return h.want(h.do("POST", path, body), 201).Body["id"].(float64)
	}
	// Two routes ask the service behind the row; it has nothing to say.
	peer := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(peer.Close)
	st, q, now := h.rt.Store, h.rt.Store.Q(), h.rt.Store.Now()
	rows := writer(h)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := rows.ExecContext(h.ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO anime (id, anidb_aid, main_title, type, created_at, updated_at) VALUES (1, 239, 'Naruto', 'TV Series', ?1, ?1)`, now)
	exec(`INSERT INTO episodes (id, anime_id, kind, number, title) VALUES (1, 1, 'R', 1, 'One')`)
	exec(`INSERT INTO media_assets (id, storage_root_id, rel_path, size, state, first_seen_at, last_seen_at) VALUES (1, 2, 'a/b.mkv', 7, 'available', ?1, ?1)`, now)
	exec(`INSERT INTO identifications (id, asset_id, status, tier, confidence, reason, summary, current, created_at) VALUES (1, 1, 'auto', 'inferred', 1, 'x', 'x', 1, ?1)`, now)
	acq, err := q.InsertAcquisition(h.ctx, db.InsertAcquisitionParams{AnidbAid: 239, Ownership: "managed", State: acquire.StPending, Protocol: "torrent",
		Title: "T", Candidates: "[]", Action: "grab", CreatedAt: now, UpdatedAt: now})
	h.must(err)
	job, _, err := st.Enqueue(h.ctx, "scan_root", "test", M{})
	h.must(err)
	pres := id("/presentations", M{"name": "main", "root_path": t.TempDir(), "mode": "franchise"})
	ids := map[string]any{
		"/indexers/":        id("/indexers", M{"name": "i", "kind": "prowlarr", "base_url": peer.URL, "api_key": "k", "rate_per_minute": 600}),
		"/backends/":        id("/backends", M{"name": "b", "kind": "decypharr-torrent", "base_url": peer.URL, "secret": "s", "download_dir": "/downloads"}),
		"/arr-sources/":     id("/arr-sources", M{"name": "s", "base_url": peer.URL, "api_key": "k"}),
		"/monitors/":        id("/monitors", M{"aid": 239, "mode": "all", "profile_id": profile}),
		"/webhooks/":        id("/webhooks", M{"name": "w", "url": peer.URL + "/x", "kinds": []string{}}),
		"/quality-profiles": profile, "/acquisitions/": acq, "/jobs/": job, "/presentations/": pres, "/api/v3/series/": 78857,
	}
	param := regexp.MustCompile(`\{[a-z_]+\}`)
	query := map[string]string{"/episodes/resolve": "?aid=239&label=1", "/ownership": "?aid=239", "/mapping/lookup": "?aid=239&kind=R&number=1",
		"/catalog/search": "?q=naruto", "/calendar": "?start=2026-01-01&end=2026-01-31", "/presentations/resolve-episode": "?show_imdb=tt9000000001&season=1&episode=1",
		"/api/v3/series/lookup": "?term=tvdb:78857", "/api/v3/episode": "?seriesId=78857", "/radarr/api/v3/movie/lookup": "?term=tmdb:1", "/radarr/api/v3/movie/lookup/tmdb": "?tmdbId=1"}
	return h, func(rt Route) string {
		value := "1"
		for prefix, v := range ids {
			if strings.HasPrefix(rt.Path, prefix) {
				value = fmt.Sprint(v)
			}
		}
		if rt.Path == "/anime/by-aid/{aid}" || rt.Path == "/catalog/{aid}/poster" {
			value = "239"
		}
		return param.ReplaceAllString(rt.Path, value) + query[rt.Path]
	}
}

// writer opens a second connection to the harness's database that can
// write, for rows no route creates.
func writer(h *harness) *sql.DB {
	h.t.Helper()
	d, err := sql.Open("sqlite", "file:"+h.rt.Store.Path()+"?_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)")
	h.must(err)
	h.t.Cleanup(func() { d.Close() })
	return d
}

// TestReadsDoNotWaitForTheWriter holds a write transaction open and calls
// every GET route with an API key, with a session, and from many clients at
// once: all of them answer except those readsOnWriter names.
func TestReadsDoNotWaitForTheWriter(t *testing.T) {
	h, pathOf := fullHarness(t)
	_, full := h.newKey()
	_, compat := h.newKey(ScopeSonarrCompat)
	// A key and a session used just now, and one of each whose last use is
	// old enough to be written again.
	h.clock.Advance(2 * time.Minute)
	release := h.holdWriter()
	defer release()

	var wg sync.WaitGroup
	called := 0
	for _, rt := range h.srv.Routes() {
		if rt.Method != http.MethodGet || rt.Stream {
			continue
		}
		if _, skip := readsOnWriter[rt.Path]; skip {
			continue
		}
		called++
		path := pathOf(rt)
		opts := map[string][]reqOpt{"key": {apiKeyOpt(full)}, "session": nil}
		if rt.SonarrCompat {
			opts = map[string][]reqOpt{"key": {apiKeyOpt(compat)}}
		}
		for who, opt := range opts {
			for i := 0; i < 3; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					jar := h.client.Jar
					if who == "key" {
						jar = nil
					}
					status, body, err := rawGet(impatient(jar), h, path, opt...)
					switch {
					case err != nil:
						t.Errorf("GET %s (%s) waits for the write transaction: %v", rt.Path, who, err)
					case status >= 500 && status != http.StatusBadGateway, status == 401, status == 403, status == 422:
						t.Errorf("GET %s (%s): %d %s", rt.Path, who, status, body)
					}
				}()
			}
		}
	}
	wg.Wait()
	if called < 60 {
		t.Errorf("only %d routes were called", called)
	}
	for p := range readsOnWriter {
		found := false
		for _, rt := range h.srv.Routes() {
			found = found || (rt.Method == http.MethodGet && rt.Path == p)
		}
		if !found {
			t.Errorf("readsOnWriter names %s, which is no GET route", p)
		}
	}
}

// rawGet is a GET that reports a client timeout instead of failing the test.
func rawGet(c *http.Client, h *harness, path string, opts ...reqOpt) (int, string, error) {
	full := Prefix + path
	if strings.HasPrefix(path, SonarrPrefix+"/") || strings.HasPrefix(path, RadarrPrefix+"/") {
		full = path
	}
	req, err := http.NewRequest(http.MethodGet, h.ts.URL+full, nil)
	if err != nil {
		return 0, "", err
	}
	for _, o := range opts {
		o(req)
	}
	res, err := c.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return res.StatusCode, string(b), err
}

// TestEndedCredentialsAreRefusedAtOnce ends a credential in every way there
// is, while other clients keep the read pools busy, and expects the very
// next request with it to be refused. The writer is taken again right after
// the change, so the refusal cannot come from waiting for it.
func TestEndedCredentialsAreRefusedAtOnce(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.setupAndLogin()
	_, busy := h.newKey()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := impatient(nil)
			for {
				select {
				case <-stop:
					return
				default:
					_, _, _ = rawGet(c, h, "/events", apiKeyOpt(busy))
				}
			}
		}()
	}
	defer func() { close(stop); wg.Wait() }()

	login := func() *http.Client {
		c := impatient(newJar())
		h.want(h.doWith(c, "POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
		h.want(h.doWith(c, "GET", "/auth/me", nil), 200)
		return c
	}
	refused := func(what string, c *http.Client, code string, opts ...reqOpt) {
		t.Helper()
		release := h.holdWriter()
		defer release()
		r := h.doWith(c, "GET", "/auth/me", nil, opts...)
		if r.Status != 401 || r.errCode() != code {
			t.Fatalf("%s: the next request got %d %s", what, r.Status, r.Raw)
		}
	}
	for i := 0; i < 15; i++ {
		id, key := h.newKey()
		bare := impatient(nil)
		h.want(h.doWith(bare, "GET", "/auth/me", nil, apiKeyOpt(key)), 200)
		h.want(h.do("DELETE", fmt.Sprintf("/auth/api-keys/%v", id), nil), 204)
		refused("a revoked API key", bare, "invalid_api_key", apiKeyOpt(key))

		c := login()
		cookies := c.Jar.Cookies(h.origin())
		h.want(h.doWith(c, "POST", "/auth/logout", nil), 204)
		stolen := impatient(newJar())
		stolen.Jar.SetCookies(h.origin(), cookies)
		refused("a logged-out session", stolen, "unauthenticated")
	}

	other, own := login(), login()
	h.want(h.doWith(own, "POST", "/auth/password", M{"current_password": adminPass, "new_password": "another password"}), 204)
	refused("another session after a password change", other, "unauthenticated")
	h.want(h.doWith(own, "GET", "/auth/me", nil), 200)
	h.want(h.doWith(impatient(newJar()), "POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 401)
	h.want(h.doWith(own, "POST", "/auth/password", M{"current_password": "another password", "new_password": adminPass}), 204)

	idle := login()
	h.clock.Advance(91 * 24 * time.Hour)
	refused("a session idle for too long", idle, "unauthenticated")
	old := login()
	for i := 0; i < 13; i++ { // kept in use up to its absolute end
		h.clock.Advance(28 * 24 * time.Hour)
		h.want(h.doWith(old, "GET", "/auth/me", nil), 200)
	}
	h.clock.Advance(2 * 24 * time.Hour)
	refused("a session past its absolute end", old, "unauthenticated")

	_, key := h.newKeyWith(login())
	gone := login()
	if _, err := writer(h).ExecContext(h.ctx, `DELETE FROM users`); err != nil {
		t.Fatal(err)
	}
	refused("the session of a deleted user", gone, "unauthenticated")
	refused("the API key of a deleted user", impatient(nil), "invalid_api_key", apiKeyOpt(key))
}

// TestLastUseIsWrittenLater: a request that is to record its session's or
// its key's last use answers while the writer is held; the time is stored
// once the writer is free; and a write that waited does not bring back a
// session that ended meanwhile, nor touch the one that got its row ID.
func TestLastUseIsWrittenLater(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.setupAndLogin()
	keyID, key := h.newKey()
	h.want(h.do("GET", "/auth/me", nil), 200)
	read := func(query string, args ...any) (v string) {
		t.Helper()
		h.must(h.rt.Store.ReadDB().QueryRow(query, args...).Scan(&v))
		return v
	}
	const lastSeen, lastUsed = `SELECT last_seen_at FROM sessions`, `SELECT COALESCE(last_used_at, '') FROM api_keys WHERE id = ?`
	seen0, used0 := read(lastSeen), read(lastUsed, keyID)

	h.clock.Advance(time.Hour)
	release := h.holdWriter()
	c, bare := impatient(h.client.Jar), impatient(nil)
	for i := 0; i < 3; i++ { // the later ones find a write waiting
		h.want(h.doWith(c, "GET", "/auth/me", nil), 200)
		h.want(h.doWith(bare, "GET", "/auth/me", nil, apiKeyOpt(key)), 200)
		h.clock.Advance(2 * time.Minute)
	}
	if read(lastSeen) != seen0 || read(lastUsed, keyID) != used0 {
		t.Fatal("the writer was not held")
	}
	release()
	want := store.FormatTime(h.clock.Now().Add(-3 * time.Minute)) // the last request, not the first
	h.eventually("the last uses to be stored", func() bool { return read(lastSeen) > want && read(lastUsed, keyID) > want })

	// The idle limit counts a use that is still waiting to be written.
	h.clock.Advance(89 * 24 * time.Hour)
	release = h.holdWriter()
	h.want(h.doWith(c, "GET", "/auth/me", nil), 200)
	h.clock.Advance(89 * 24 * time.Hour)
	h.want(h.doWith(c, "GET", "/auth/me", nil), 200)
	release()

	// SQLite gives the ID of the last deleted row to the next one: what is
	// written late names the session by its token.
	st := h.rt.Store
	row := func(token string) db.InsertSessionParams {
		now := st.Now()
		return db.InsertSessionParams{TokenHash: hashToken(token), UserID: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: store.FormatTime(st.Clock().Add(time.Hour))}
	}
	h.want(h.do("POST", "/auth/logout", nil), 204)
	a, err := st.Q().InsertSession(h.ctx, row("a"))
	h.must(err)
	h.must(st.Q().DeleteSession(h.ctx, hashToken("a")))
	b, err := st.Q().InsertSession(h.ctx, row("b"))
	h.must(err)
	if a != b {
		t.Fatalf("the second session has ID %d, the first had %d", b, a)
	}
	before := read(`SELECT last_seen_at FROM sessions WHERE token_hash = ?`, hashToken("b"))
	later := store.FormatTime(st.Clock().Add(time.Minute))
	h.must(st.Q().TouchSession(h.ctx, db.TouchSessionParams{LastSeenAt: later, TokenHash: hashToken("a")}))
	h.must(st.Q().DeleteEndedSession(h.ctx, db.DeleteEndedSessionParams{TokenHash: hashToken("a"), LastSeenAt: before}))
	h.must(st.Q().DeleteEndedSession(h.ctx, db.DeleteEndedSessionParams{TokenHash: hashToken("b"), LastSeenAt: later}))
	if got := read(`SELECT last_seen_at FROM sessions`); got != before {
		t.Errorf("a late write changed another session: %s, was %s", got, before)
	}
}

// TestLaterWrites: one write per key, the newest; a newer one that comes
// while its predecessor runs is not lost; close waits for what is queued,
// but not for ever.
func TestLaterWrites(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	l := newLaterWrites(log)
	start, step := make(chan struct{}), make(chan struct{})
	var got []string
	write := func(name string, wait bool) func(context.Context) error {
		return func(context.Context) error {
			if wait {
				close(start)
				<-step
			}
			got = append(got, name)
			return nil
		}
	}
	t0 := time.Now()
	l.do("a", t0, write("a0", true))
	<-start
	l.do("b", t0, write("b0", false))
	l.do("b", t0.Add(2), write("b2", false))
	l.do("b", t0.Add(1), write("b1", false))
	l.do("a", t0.Add(1), write("a1", false))
	if w := l.waiting("a"); !w.Equal(t0.Add(1)) {
		t.Errorf("waiting: %v", w)
	}
	close(step)
	l.close(5 * time.Second)
	if s := strings.Join(got, " "); s != "a0 b2 a1" {
		t.Errorf("wrote %q, want a0 b2 a1", s)
	}
	l.do("c", t0, write("c", false))
	if !l.waiting("a").IsZero() || !l.waiting("c").IsZero() {
		t.Error("something waits after close")
	}

	l = newLaterWrites(log)
	l.do("x", t0, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	closed := make(chan struct{})
	go func() { l.close(10 * time.Millisecond); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("close waits for a write that does not end")
	}
}

// TestWritesAreReadBack: a client that writes and then reads sees what it
// wrote, while others read all the time.
func TestWritesAreReadBack(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.setupAndLogin()
	_, key := h.newKey()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_, _, _ = rawGet(impatient(nil), h, "/settings", apiKeyOpt(key))
				}
			}
		}()
	}
	defer func() { close(stop); wg.Wait() }()
	profile := h.defaultProfile()
	for i := 1; i <= 25; i++ {
		h.want(h.do("PATCH", "/settings", M{"acquire.failed_block_hours": i}), 200)
		if got := h.rt.SettingInt(h.ctx, "acquire.failed_block_hours"); got != int64(i) {
			t.Fatalf("the setting is %d after %d was stored", got, i)
		}
		on := i%2 == 0
		if i == 1 {
			h.want(h.do("POST", "/monitors", M{"aid": 239, "mode": "all", "profile_id": profile, "enabled": on}), 201)
		} else {
			h.want(h.do("PATCH", "/monitors/1", M{"enabled": on}), 200)
		}
		if m := h.want(h.do("GET", "/monitors/1", nil), 200); m.Body["enabled"] != on {
			t.Fatalf("round %d: the monitor reads back %s", i, m.Raw)
		}
	}
	h.want(h.do("DELETE", "/monitors/1", nil), 204)
	h.want(h.do("GET", "/monitors/1", nil), 404)
}

// TestSlowReadsDoNotStopLogin fills the read pool with slow reads and opens
// 20 event streams: the health check, the caller's own session, the
// settings and a login still answer.
func TestSlowReadsDoNotStopLogin(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.setupAndLogin()
	_, key := h.newKey()
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	for i := 0; i < 20; i++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.ts.URL+Prefix+"/events/stream", nil)
		h.must(err)
		req.Header.Set(apiKeyHeader, key)
		res, err := (&http.Client{}).Do(req)
		h.must(err)
		defer res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("stream %d: %d", i, res.StatusCode)
		}
	}
	// An open result holds its connection, as a slow query does.
	pool := h.rt.Store.ReadDB()
	for i := 0; i < pool.Stats().MaxOpenConnections; i++ {
		rows, err := pool.QueryContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000000000) SELECT i FROM n`)
		h.must(err)
		defer rows.Close()
		if !rows.Next() {
			t.Fatal(rows.Err())
		}
	}
	c := impatient(newJar())
	for i := 0; i < 5; i++ {
		h.want(h.doWith(c, "GET", "/health", nil), 200)
		h.want(h.doWith(c, "GET", "/setup/status", nil), 200)
		h.want(h.doWith(c, "POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
		h.want(h.doWith(c, "GET", "/auth/me", nil), 200)
		h.want(h.doWith(c, "GET", "/settings", nil), 200)
	}
}
