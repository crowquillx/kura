package datasets

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "mapping", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func manager(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "kura.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Manager{Store: st, Dir: filepath.Join(dir, "datasets")}
}

func statuses(t *testing.T, m *Manager) string {
	t.Helper()
	rows, err := m.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, r.Source+":"+r.Status)
	}
	return strings.Join(out, " ")
}

func TestImportFileActivateRejectLoad(t *testing.T) {
	ctx := context.Background()
	m := manager(t)
	if _, err := m.Load(ctx); !errors.Is(err, ErrNoActive) {
		t.Fatalf("Load without imports: %v", err)
	}
	write := func(name string, body []byte) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	al := fixture(t, "anime-lists.xml")
	res, err := m.ImportFile(ctx, "anime-lists", write("al.xml", al))
	if err != nil || res.Outcome != OutcomeActivated || res.Counts["anime"] == 0 || len(res.SHA256) != 64 {
		t.Fatalf("first import: %+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(m.Dir, "anime-lists", res.SHA256)); err != nil {
		t.Fatalf("raw file is not stored under its checksum: %v", err)
	}
	// The same bytes again: nothing new.
	if again, err := m.ImportFile(ctx, "anime-lists", write("al.xml", al)); err != nil || again.Outcome != OutcomeUnchanged || again.ImportID != res.ImportID {
		t.Fatalf("same file again: %+v %v", again, err)
	}
	// A file that does not parse is rejected and the active one stays.
	bad, err := m.ImportFile(ctx, "anime-lists", write("bad.xml", []byte("<not-the-root/>")))
	if err != nil || bad.Outcome != OutcomeRejected || !strings.Contains(bad.Reason, "does not parse") {
		t.Fatalf("unparsable: %+v %v", bad, err)
	}
	// A file that lost more than 10% of its rows is rejected.
	one := []byte(`<?xml version="1.0"?><anime-list><anime anidbid="239" tvdbid="78857" defaulttvdbseason="1"><name>Naruto</name></anime></anime-list>`)
	shrunk, err := m.ImportFile(ctx, "anime-lists", write("small.xml", one))
	if err != nil || shrunk.Outcome != OutcomeRejected || !strings.Contains(shrunk.Reason, "row counts fell") {
		t.Fatalf("shrunken: %+v %v", shrunk, err)
	}
	if got := statuses(t, m); got != "anime-lists:active anime-lists:rejected anime-lists:rejected" {
		t.Fatalf("statuses: %s", got)
	}
	// A changed file of about the same size supersedes the active one.
	grown := []byte(strings.Replace(string(al), "</anime-list>", `<anime anidbid="999999" tvdbid="1" defaulttvdbseason="1"><name>Extra</name></anime></anime-list>`, 1))
	if res, err := m.ImportFile(ctx, "anime-lists", write("al2.xml", grown)); err != nil || res.Outcome != OutcomeActivated {
		t.Fatalf("grown: %+v %v", res, err)
	}
	if got := statuses(t, m); got != "anime-lists:superseded anime-lists:rejected anime-lists:rejected anime-lists:active" {
		t.Fatalf("statuses: %s", got)
	}
	if _, err := m.ImportFile(ctx, "animap", write("am.json", fixture(t, "animap.json"))); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ImportFile(ctx, "nope", "x"); !errors.Is(err, ErrUnknownSource) {
		t.Errorf("unknown source: %v", err)
	}

	l, err := m.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ms := l.Index.FromProvider("tvdb", "78857", 3, 20)
	if len(ms) != 1 || ms[0].Refs[0] != (domain.EpisodeRef{AID: 239, Kind: domain.KindRegular, Number: 103}) {
		t.Fatalf("Naruto S03E20: %+v", ms)
	}
	if len(l.Sources) != 2 || l.Version == "" {
		t.Errorf("loaded: %v %q", l.Sources, l.Version)
	}

	// A mapping override from SQL is applied on load and changes the version.
	if _, err := m.Store.Q().InsertMappingOverride(ctx, overrideSuppressNaruto(m.Store.Now())); err != nil {
		t.Fatal(err)
	}
	l2, err := m.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := l2.Index.FromProvider("tvdb", "78857", 3, 20); len(got) != 0 {
		t.Errorf("override not applied: %+v", got)
	}
	if l2.Version == l.Version {
		t.Error("version did not change with the override")
	}

	// A corrupted stored file is refused.
	active, _ := m.Store.Q().GetActiveDatasetImport(ctx, "animap")
	if err := os.WriteFile(filepath.Join(m.Dir, "animap", active.Sha256), []byte(`{"version":2,"anime":[],"entries":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Load(ctx); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("corrupt file: %v", err)
	}
}

func TestUpdateOverHTTPS(t *testing.T) {
	ctx := context.Background()
	m := manager(t)
	body := fixture(t, "anime-lists.xml")
	var hits, conditional atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"v1"` {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	m.Client = srv.Client()
	m.URLs = map[string]string{"anime-lists": srv.URL + "/anime-list-master.xml"}

	res, err := m.Update(ctx, "anime-lists")
	if err != nil || res.Outcome != OutcomeActivated {
		t.Fatalf("first update: %+v %v", res, err)
	}
	res, err = m.Update(ctx, "anime-lists")
	if err != nil || res.Outcome != OutcomeNotModified || conditional.Load() != 1 {
		t.Fatalf("second update: %+v %v (conditional requests %d)", res, err, conditional.Load())
	}
	if got := statuses(t, m); got != "anime-lists:active" {
		t.Fatalf("statuses: %s", got)
	}

	// Plain http is refused before any request is made.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("plain http server was contacted") }))
	defer plain.Close()
	m.URLs["anime-lists"] = plain.URL
	if _, err := m.Update(ctx, "anime-lists"); !errors.Is(err, ErrNotHTTPS) {
		t.Errorf("http URL: %v", err)
	}
	// So is an https URL that redirects to http.
	redirect := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer redirect.Close()
	m.Client = redirect.Client()
	m.URLs["anime-lists"] = redirect.URL
	if _, err := m.Update(ctx, "anime-lists"); !errors.Is(err, ErrNotHTTPS) {
		t.Errorf("redirect to http: %v", err)
	}
	// A server error leaves the active import alone.
	broken := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusBadGateway) }))
	defer broken.Close()
	m.Client = broken.Client()
	m.URLs["anime-lists"] = broken.URL
	if _, err := m.Update(ctx, "anime-lists"); err == nil {
		t.Error("HTTP 502 was accepted")
	}
	// A declared size over the cap is refused without reading the body.
	huge := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "300000000")
		w.WriteHeader(http.StatusOK)
	}))
	defer huge.Close()
	m.Client = huge.Client()
	m.URLs["anime-lists"] = huge.URL
	if _, err := m.Update(ctx, "anime-lists"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized download: %v", err)
	}
	if got := statuses(t, m); got != "anime-lists:active" {
		t.Fatalf("statuses after failures: %s", got)
	}
}
