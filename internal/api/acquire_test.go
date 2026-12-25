package api

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/testfakes"
)

const (
	e2eToken = "decypharr-api-token-0123456789"
	e2eKey   = "prowlarr-api-key-0123456789"
	relSubs  = "[SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234].mkv"
	relErai  = "[Erai-raws] Kura no Shiro - 03v2 [1080p][Multiple Subtitle].mkv"
	relDub   = "[AniLibria] Kura no Shiro (01-04) [WEBRip 1080p] [RUS Dub]"
	relZoku  = "[SubsPlease] Kura no Shiro Zoku - 03 (1080p) [0000AAAA].mkv"
	relBatch = "[Kulot] Kura no Shiro (01-04) [BD 1080p HEVC FLAC] [Batch]"
)

func hx(c byte) string { return strings.Repeat(string(c), 40) }

func nyaaItem(title string, hash byte, id, files int, size int64) testfakes.Item {
	return testfakes.Item{Title: title, InfoHash: hx(hash), Size: size, Files: files, Seeders: 10, IndexerID: 1, Indexer: "Nyaa", NyaaID: id,
		Published: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
}

func kulotFiles() []testfakes.FakeFile {
	var out []testfakes.FakeFile
	for n := 1; n <= 4; n++ {
		out = append(out, testfakes.FakeFile{Name: fmt.Sprintf("[Kulot] Kura no Shiro - %02d [BD 1080p HEVC FLAC].mkv", n), Size: int64(1_000_000_000 + n)})
	}
	return out
}

// has reports whether a JSON list holds a string.
func has(list any, want string) bool {
	l, _ := list.([]any)
	return slices.Contains(l, any(want))
}

func rejectionCodes(decision any) []string {
	d, _ := decision.(map[string]any)
	l, _ := d["rejections"].([]any)
	out := []string{}
	for _, r := range l {
		out = append(out, r.(map[string]any)["code"].(string))
	}
	return out
}

// TestAcquisitionThroughTheAPI drives the whole acquisition flow over HTTP
// with the job worker running: configuration, an interactive search, a
// monitor search that falls back after a cache miss, import, publish, the
// media-server notification, and an upgrade that retargets the same link.
func TestAcquisitionThroughTheAPI(t *testing.T) {
	mem := fsmeta.NewMemFS()
	if err := mem.AddDir(libRoot); err != nil {
		t.Fatal(err)
	}
	if err := mem.Mount(mountRoot, 7); err != nil {
		t.Fatal(err)
	}
	dec := testfakes.NewDecypharr(e2eToken, mem, "/downloads", mountRoot)
	t.Cleanup(dec.Close)
	prow := testfakes.NewProwlarr(e2eKey, nyaaItem(relErai, 'b', 102, 1, 710<<20), nyaaItem(relSubs, 'a', 101, 1, 700<<20),
		nyaaItem(relDub, 'd', 104, 4, 3<<30), nyaaItem(relZoku, 'e', 105, 1, 700<<20))
	t.Cleanup(prow.Close)
	sea := testfakes.NewSeaDex()
	t.Cleanup(sea.Close)
	dec.Torrent(hx('b'), relErai, false, testfakes.FakeFile{Name: relErai, Size: 710 << 20})
	dec.Torrent(hx('a'), relSubs, true, testfakes.FakeFile{Name: relSubs, Size: 700 << 20})
	dec.Torrent(hx('e'), relZoku, true, testfakes.FakeFile{Name: relZoku, Size: 700 << 20})
	dec.Torrent(hx('c'), relBatch, true, kulotFiles()...)
	silo := newFakeSilo(t)

	h := newHarness(t, harnessOptions{mem: mem,
		appOptions: func(o *app.Options) {
			o.TuneIndexer = func(c *indexer.Config) { c.RatePerMinute, c.CacheTTL = -1, -1 }
			o.TuneSeaDex = func(c *seadex.Client) { c.HTTP().Sleep = func(context.Context, time.Duration) error { return nil } }
		},
		datasets: syntheticDatasets(t)})
	h.rt.SetAcquireHook(nil, func(s *acquire.Settings) { s.PollInterval, s.Polls = 5*time.Millisecond, 3 })
	h.setupAndLogin()
	h.addRoots()
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.MkdirAll(pubRoot, 0o755))
	h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201)
	h.want(h.do("PATCH", "/settings", M{"publish.auto": true}), 200)
	h.want(h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": silo.ts.URL, "api_key": siloSecret}), 200)

	// --- Backends: the secret goes in and never comes out. ---
	if r := h.do("POST", "/backends", M{"name": "decypharr", "kind": "decypharr-torrent", "base_url": dec.Server.URL, "secret": e2eToken, "download_dir": "/downloads", "category": ""}); r.Status != 422 {
		t.Fatalf("a Decypharr backend without a category: %d %s", r.Status, r.Raw)
	}
	be := h.want(h.do("POST", "/backends", M{"name": "decypharr", "kind": "decypharr-torrent", "base_url": dec.Server.URL, "secret": e2eToken, "download_dir": "/downloads"}), 201)
	if strings.Contains(string(be.Raw), e2eToken) || be.Body["secret_set"] != true || be.Body["category"] != "kura" {
		t.Fatalf("backend: %s", be.Raw)
	}
	beID := int64(be.Body["id"].(float64))
	if r := h.want(h.do("POST", fmt.Sprintf("/backends/%d/test", beID), nil), 200); r.Body["ok"] != true || r.Body["version"] != "v4.3.2" {
		t.Fatalf("backend test: %s", r.Raw)
	}
	if r := h.want(h.do("GET", fmt.Sprintf("/backends/%d/capabilities", beID), nil), 200); r.Body["cache_probe"] != "by_submit" || r.Body["manifest_full_paths"] != false {
		t.Fatalf("capabilities: %s", r.Raw)
	}
	// A change without the secret keeps it.
	if r := h.want(h.do("PATCH", fmt.Sprintf("/backends/%d", beID), M{"priority": 5}), 200); r.Body["secret_set"] != true {
		t.Fatalf("patch: %s", r.Raw)
	}
	if r := h.want(h.do("POST", fmt.Sprintf("/backends/%d/test", beID), nil), 200); r.Body["ok"] != true {
		t.Fatalf("the secret was lost by a patch: %s", r.Raw)
	}

	// --- Indexers ---
	ix := h.want(h.do("POST", "/indexers", M{"name": "prowlarr", "kind": "prowlarr", "base_url": prow.Server.URL, "api_key": e2eKey}), 201)
	if strings.Contains(string(ix.Raw), e2eKey) || ix.Body["api_key_set"] != true {
		t.Fatalf("indexer: %s", ix.Raw)
	}
	ixID := int64(ix.Body["id"].(float64))
	if r := h.want(h.do("POST", fmt.Sprintf("/indexers/%d/test", ixID), nil), 200); r.Body["ok"] != true {
		t.Fatalf("indexer test: %s", r.Raw)
	}
	if r := h.want(h.do("GET", fmt.Sprintf("/indexers/%d/capabilities", ixID), nil), 200); r.Body["rss"] != true {
		t.Fatalf("indexer capabilities: %s", r.Raw)
	}
	bad := h.want(h.do("POST", "/indexers", M{"name": "wrong", "kind": "prowlarr", "base_url": prow.Server.URL, "api_key": "not-the-key-not-the-key", "enabled": false}), 201)
	if r := h.want(h.do("POST", fmt.Sprintf("/indexers/%d/test", int64(bad.Body["id"].(float64))), nil), 200); r.Body["ok"] != false || r.Body["code"] != "auth" {
		t.Fatalf("a wrong key: %s", r.Raw)
	}
	h.want(h.do("DELETE", fmt.Sprintf("/indexers/%d", int64(bad.Body["id"].(float64))), nil), 204)

	// --- Quality profiles ---
	def := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	doc := def.Body["document"].(map[string]any)
	if v := h.want(h.do("POST", "/quality-profiles/validate", M{"document": M{"schema_version": 1, "sources": []string{"laserdisc"}}}), 200); v.Body["valid"] != false {
		t.Fatalf("validate: %s", v.Raw)
	}
	if r := h.do("POST", "/quality-profiles", M{"name": "bad", "document": M{"schema_version": 1, "sources": []string{"bd"}, "nonsense": true}}); r.Status != 422 {
		t.Fatalf("an unknown field in a profile: %d %s", r.Status, r.Raw)
	}
	prof := h.want(h.do("POST", "/quality-profiles", M{"name": "default", "document": doc}), 201)
	profID := int64(prof.Body["id"].(float64))
	ex := h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%d/explain", profID), M{"title": relDub, "episodes": 4, "size": 3 << 30}), 200)
	if got := rejectionCodes(ex.Body["decision"]); !reflect.DeepEqual(got, []string{"audio_language_missing"}) {
		t.Fatalf("explain the dub pack: %v", got)
	}
	attrs := ex.Body["attrs"].(map[string]any)
	if attrs["audio_languages"].(map[string]any)["provenance"] != "parsed" || attrs["subtitle_format"].(map[string]any)["provenance"] != "" {
		t.Fatalf("explain attrs: %v", attrs)
	}
	strict := map[string]any{}
	for k, v := range doc {
		strict[k] = v
	}
	strict["subtitles"] = M{"required_languages": []string{"en"}, "ass": "require", "ass_strict": true, "reject_signs_only": true}
	sp := h.want(h.do("POST", "/quality-profiles", M{"name": "strict ass", "document": strict}), 201)
	spID := int64(sp.Body["id"].(float64))
	ex = h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%d/explain", spID), M{"title": relSubs}), 200)
	if got := rejectionCodes(ex.Body["decision"]); !reflect.DeepEqual(got, []string{"unconfirmed_subtitle_format"}) {
		t.Fatalf("explain under strict ASS: %v", got)
	}
	h.want(h.do("DELETE", fmt.Sprintf("/quality-profiles/%d", spID), nil), 204)

	// --- SeaDex settings ---
	if r := h.want(h.do("GET", "/settings/seadex", nil), 200); r.Body["enabled"] != false || r.Body["base_url"] != seadex.DefaultBaseURL {
		t.Fatalf("seadex defaults: %s", r.Raw)
	}
	h.want(h.do("PUT", "/settings/seadex", M{"enabled": true, "base_url": sea.Server.URL}), 200)
	if r := h.want(h.do("POST", "/settings/seadex/test", M{"anilist_id": testfakes.AniListShiro}), 200); r.Body["ok"] != true || r.Body["found"] != false {
		t.Fatalf("seadex test: %s", r.Raw)
	}

	// --- Monitor and wanted ---
	if r := h.do("POST", "/monitors", M{"aid": 123456, "mode": "all", "profile_id": profID}); r.Status != 422 {
		t.Fatalf("an anime the datasets do not know: %d", r.Status)
	}
	mon := h.want(h.do("POST", "/monitors", M{"aid": testfakes.AIDShiro, "mode": "all", "profile_id": profID}), 201)
	monID := int64(mon.Body["id"].(float64))
	if mon.Body["title"] != "Kura no Shiro" {
		t.Fatalf("monitor: %s", mon.Raw)
	}
	if r := h.do("POST", "/monitors", M{"aid": testfakes.AIDShiro, "mode": "all", "profile_id": profID}); r.Status != 409 || r.errCode() != "already_monitored" {
		t.Fatalf("a second monitor for the same anime: %d %s", r.Status, r.Raw)
	}
	wanted := h.want(h.do("GET", fmt.Sprintf("/monitors/%d/wanted", monID), nil), 200)
	if wanted.Body["total"] != float64(4) || wanted.Body["missing"] != float64(4) {
		t.Fatalf("wanted: %s", wanted.Raw)
	}

	// --- Interactive search: every candidate with its decision. ---
	search := h.want(h.do("POST", "/search", M{"aid": testfakes.AIDShiro}), 200)
	for _, secret := range []string{e2eKey, "magnet:", "apikey", "download_url", "downloadUrl"} {
		if strings.Contains(string(search.Raw), secret) {
			t.Fatalf("the search response holds %q", secret)
		}
	}
	cands := map[string]map[string]any{}
	for _, c := range search.Body["candidates"].([]any) {
		m := c.(map[string]any)
		cands[m["title"].(string)] = m
	}
	if len(cands) != 4 {
		t.Fatalf("%d candidates", len(cands))
	}
	if c := cands[relZoku]; !has(c["flags"], "off_target") || !reflect.DeepEqual(rejectionCodes(c["decision"]), []string{"off_target"}) {
		t.Fatalf("the other season: %v", c)
	}
	if c := cands[relDub]; !reflect.DeepEqual(rejectionCodes(c["decision"]), []string{"audio_language_missing"}) || len(c["coverage"].([]any)) != 4 {
		t.Fatalf("the dub pack: %v", c)
	}
	if c := cands[relErai]; c["chosen"] != true || !has(c["flags"], "chosen") || c["decision"].(map[string]any)["accepted"] != true ||
		len(c["decision"].(map[string]any)["contributions"].([]any)) == 0 {
		t.Fatalf("the v2 release: %v", c)
	}
	if c := cands[relSubs]; c["chosen"] == true || c["decision"].(map[string]any)["accepted"] != true {
		t.Fatalf("the v1 release: %v", c)
	}
	if n := h.want(h.do("GET", "/acquisitions", nil), 200).Body["total"]; n != float64(0) {
		t.Fatalf("an interactive search grabbed something: %v", n)
	}
	// Batches only: the plan holds no per-episode query.
	batchOnly := h.want(h.do("POST", "/search", M{"aid": testfakes.AIDShiro, "only": "batch"}), 200)
	for _, q := range batchOnly.Body["queries"].([]any) {
		if why := q.(map[string]any)["why"]; why != "batch" && why != "title" {
			t.Fatalf("a batch-only search planned %v", q)
		}
	}
	if r := h.do("POST", "/search", M{"aid": testfakes.AIDShiro, "only": "season"}); r.Status != 422 {
		t.Fatalf("an unknown scope: %d %s", r.Status, r.Raw)
	}

	// --- The monitor search: cache miss, fallback, import, publish. ---
	j := h.runJob(fmt.Sprintf("/monitors/%d/search", monID), nil)
	grabbed := j["result"].(map[string]any)["grabbed"].([]any)
	if len(grabbed) != 1 {
		t.Fatalf("search job: %v", j["result"])
	}
	acqID := int64(grabbed[0].(float64))
	h.waitImported("the acquisition to be imported", acqID)
	detail := h.want(h.do("GET", fmt.Sprintf("/acquisitions/%d", acqID), nil), 200)
	for _, secret := range []string{e2eKey, e2eToken, "magnet:", "apikey"} {
		if strings.Contains(string(detail.Raw), secret) {
			t.Fatalf("the acquisition detail holds %q", secret)
		}
	}
	var edges []string
	for _, hrow := range detail.Body["history"].([]any) {
		m := hrow.(map[string]any)
		edges = append(edges, m["from"].(string)+">"+m["to"].(string))
	}
	if want := []string{">pending", "pending>searching", "searching>not_cached", "not_cached>searching", "searching>submitted", "submitted>available"}; !reflect.DeepEqual(edges, want) {
		t.Fatalf("history %v", edges)
	}
	if detail.Body["info_hash"] != hx('a') || detail.Body["ownership"] != "managed" || len(detail.Body["assets"].([]any)) != 1 {
		t.Fatalf("detail: %s", detail.Raw)
	}
	// The schemas the interface reads most say which fields are always
	// there; the answers must keep that promise.
	assertRequired(t, "Acquisition", detail.Body)
	assertRequired(t, "Candidate", cands[relSubs])
	// Each candidate carries what became of it: the best release missed the
	// cache, the next one was taken.
	outcomes := map[string]string{}
	for _, c := range detail.Body["candidates"].([]any) {
		m := c.(map[string]any)
		if o, ok := m["outcome"].(map[string]any); ok {
			outcomes[m["title"].(string)] = o["state"].(string)
			if o["reason"] == "" || o["at"] == "" {
				t.Errorf("outcome of %v: %v", m["title"], o)
			}
		}
	}
	if outcomes[relErai] != "not_cached" || outcomes[relSubs] != "submitted" || len(outcomes) != 2 {
		t.Fatalf("candidate outcomes: %v", outcomes)
	}
	if d := h.want(h.do("GET", "/dashboard", nil), 200).Body; d["acquisitions"].(map[string]any)["not_cached_24h"] != float64(1) || d["pending_upgrades"] != float64(0) {
		t.Errorf("dashboard: %v", d["acquisitions"])
	}
	links := func() map[string]string {
		out := map[string]string{}
		_ = filepath.WalkDir(pubRoot, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type()&fs.ModeSymlink != 0 {
				target, _ := os.Readlink(p)
				rel, _ := filepath.Rel(pubRoot, p)
				out[rel] = target
			}
			return nil
		})
		return out
	}
	epLink := func() (string, string) {
		for p, target := range links() {
			if strings.Contains(p, "S01E03") && strings.Contains(p, "Kura no Shiro [") {
				return p, target
			}
		}
		return "", ""
	}
	linkPath, target := epLink()
	if target != "/media/remote/__all__/"+relSubs+"/"+relSubs {
		t.Fatalf("links %v", links())
	}
	h.eventually("the media server to be told", func() bool { return len(silo.scans()) >= 1 })
	if d, _ := silo.scans()[0].Body["path"].(string); d != filepath.Dir(filepath.Join(pubRoot, linkPath)) {
		t.Fatalf("scan request for %q, link at %q", d, linkPath)
	}
	// The transitions are events, so the event stream carries them.
	if ev := items(h.want(h.do("GET", "/events?kind=acquisition.transition&order=asc&limit=500", nil), 200)); len(ev) != len(edges) {
		t.Fatalf("%d acquisition.transition events, want %d", len(ev), len(edges))
	}
	if r := h.want(h.do("GET", "/blocklist", nil), 200); r.Body["total"] != float64(1) || items(r)[0]["reason"] != "not_cached" {
		t.Fatalf("blocklist: %s", r.Raw)
	}

	// --- A person grabs the other season from the interactive search. ---
	if r := h.do("POST", "/search/grab", M{"search_id": search.Body["search_id"], "key": cands[relSubs]["key"]}); r.Status != 409 {
		t.Fatalf("grabbing what is already on its way or in the library: %d %s", r.Status, r.Raw)
	}
	if r := h.do("POST", "/search/grab", M{"search_id": "nope", "key": "x"}); r.Status != 410 {
		t.Fatalf("an expired search: %d", r.Status)
	}
	g := h.want(h.do("POST", "/search/grab", M{"search_id": search.Body["search_id"], "key": cands[relZoku]["key"]}), 201)
	zokuID := int64(g.Body["acquisition_id"].(float64))
	h.waitImported("the manual grab to be imported", zokuID)
	if a := h.want(h.do("GET", fmt.Sprintf("/acquisitions/%d", zokuID), nil), 200).Body; a["aid"] != float64(testfakes.AIDShiroZoku) || a["action"] != "manual" {
		t.Fatalf("manual grab: %v", a)
	}

	// --- The upgrade: a Blu-ray batch that SeaDex lists as best. ---
	prow.Add(nyaaItem(relBatch, 'c', 103, 4, 4_000_000_010))
	files := map[string]int64{}
	for _, f := range kulotFiles() {
		files[f.Name] = f.Size
	}
	sea.Set(testfakes.AniListShiro, testfakes.SeaDexTorrent{InfoHash: hx('c'), Tracker: "Nyaa", Group: "Kulot", IsBest: true, Files: files})
	h.rt.SeaDexClient(h.ctx, seadex.Config{Enabled: true, BaseURL: "http://unused.invalid"}) // a new client: drops the cached "not listed"
	h.want(h.do("PUT", "/settings/seadex", M{"enabled": true, "base_url": sea.Server.URL, "cache_hours": 1}), 200)
	search2 := h.want(h.do("POST", "/search", M{"aid": testfakes.AIDShiro}), 200)
	var batch map[string]any
	for _, c := range search2.Body["candidates"].([]any) {
		if m := c.(map[string]any); m["title"] == relBatch {
			batch = m
		}
	}
	if batch == nil || !has(batch["flags"], "seadex_best") || batch["chosen"] != true || batch["verdict"].(map[string]any)["action"] != "grab" {
		t.Fatalf("the batch in the second search: %v", batch)
	}
	if c := search2.Body["seadex"].(map[string]any); c["used"] != true || c["listed"] != true {
		t.Fatalf("seadex status: %v", c)
	}
	j = h.runJob(fmt.Sprintf("/monitors/%d/search", monID), nil)
	grabbed = j["result"].(map[string]any)["grabbed"].([]any)
	if len(grabbed) != 1 {
		t.Fatalf("upgrade search job: %v", j["result"])
	}
	upID := int64(grabbed[0].(float64))
	h.waitImported("the upgrade to be imported", upID)
	newPath, newTarget := epLink()
	if newPath != linkPath || newTarget != "/media/remote/__all__/"+relBatch+"/[Kulot] Kura no Shiro - 03 [BD 1080p HEVC FLAC].mkv" {
		t.Fatalf("episode 3 after the upgrade: %q -> %q (was %q)", newPath, newTarget, linkPath)
	}
	h.eventually("the old acquisition to be retired", func() bool {
		return h.want(h.do("GET", fmt.Sprintf("/acquisitions/%d", acqID), nil), 200).Body["state"] == "retired"
	})
	// remove_replaced is off: nothing destructive was asked of the backend.
	if r := h.want(h.do("GET", "/backend-audit", nil), 200); r.Body["total"] != float64(0) || dec.QueueDeletes != 0 || len(dec.DebridRemoves) != 0 {
		t.Fatalf("audit %s; queue deletes %d; debrid removes %v", r.Raw, dec.QueueDeletes, dec.DebridRemoves)
	}
	if r := h.want(h.do("GET", "/acquisitions?state=retired", nil), 200); r.Body["total"] != float64(1) {
		t.Fatalf("retired list: %s", r.Raw)
	}
	if w := h.want(h.do("GET", fmt.Sprintf("/monitors/%d/wanted", monID), nil), 200); w.Body["total"] != float64(0) {
		t.Fatalf("wanted after the upgrade: %s", w.Raw)
	}

	// --- The wanted sweep a person starts. ---
	h.want(h.do("POST", "/wanted/search", M{"kind": "sometimes"}), 400)
	h.want(h.do("POST", "/wanted/search", M{}), 400)
	sweep := h.runJob("/wanted/search", M{"kind": "all"})
	if res := sweep["result"].(map[string]any); res["kind"] != "all" || res["manual"] != true {
		t.Fatalf("wanted sweep: %v", res)
	}

	// --- RSS, blocklist, and the guards on deletes. ---
	rss := h.runJob("/rss/sync", nil)
	if res := rss["result"].(map[string]any); res["items"] != float64(5) || len(res["grabbed"].([]any)) != 0 {
		t.Fatalf("rss: %v", res)
	}
	if st := h.want(h.do("GET", "/rss", nil), 200); st.Body["last_job"] == nil || st.Body["indexers"].([]any)[0].(map[string]any)["last_items"] != float64(5) {
		t.Fatalf("rss status: %s", st.Raw)
	}
	h.want(h.do("POST", fmt.Sprintf("/acquisitions/%d/blocklist", upID), M{"reason": "test"}), 200)
	bl := h.want(h.do("GET", "/blocklist", nil), 200)
	if bl.Body["total"] != float64(2) {
		t.Fatalf("blocklist: %s", bl.Raw)
	}
	h.want(h.do("DELETE", fmt.Sprintf("/blocklist/%d", int64(items(bl)[0]["id"].(float64))), nil), 204)
	if r := h.do("POST", fmt.Sprintf("/acquisitions/%d/cancel", upID), nil); r.Status != 409 {
		t.Fatalf("cancel of an available acquisition: %d", r.Status)
	}
	if r := h.do("POST", fmt.Sprintf("/acquisitions/%d/retry", upID), nil); r.Status != 409 {
		t.Fatalf("retry of an available acquisition: %d", r.Status)
	}
	if r := h.do("DELETE", fmt.Sprintf("/backends/%d", beID), nil); r.Status != 409 || r.errCode() != "backend_in_use" {
		t.Fatalf("deleting a backend in use: %d %s", r.Status, r.Raw)
	}
	if r := h.do("DELETE", fmt.Sprintf("/quality-profiles/%d", profID), nil); r.Status != 409 {
		t.Fatalf("deleting a profile in use: %d", r.Status)
	}
	h.want(h.do("PATCH", fmt.Sprintf("/monitors/%d", monID), M{"mode": "none"}), 200)
	h.want(h.do("DELETE", fmt.Sprintf("/monitors/%d", monID), nil), 204)

	// --- Removal by a person: any state, once. ---
	rm := h.want(h.do("POST", fmt.Sprintf("/acquisitions/%d/remove", upID), M{"blocklist": true, "reason": "another work of the same name"}), 200)
	removal, removed := rm.Body["removal"].(map[string]any), rm.Body["acquisition"].(map[string]any)
	if removal["from"] != "available" || removal["blocklisted"] != true || removal["assets_retired"] == float64(0) || removed["state"] != "retired" {
		t.Fatalf("removal: %s", rm.Raw)
	}
	if hist := removed["history"].([]any); hist[len(hist)-1].(map[string]any)["cause"] != "removed" {
		t.Fatalf("history after the removal: %v", hist[len(hist)-1])
	}
	if r := h.do("POST", fmt.Sprintf("/acquisitions/%d/remove", upID), M{"blocklist": true}); r.Status != 409 || r.errCode() != "state_conflict" {
		t.Fatalf("a second removal: %d %s", r.Status, r.Raw)
	}
	if r := h.do("POST", "/acquisitions/987654/remove", nil); r.Status != 404 {
		t.Fatalf("removal of nothing: %d", r.Status)
	}
	if r := h.do("POST", fmt.Sprintf("/acquisitions/%d/remove", upID), M{"delete_files": true}); r.Status != 400 && r.Status != 422 {
		t.Fatalf("an unknown field: %d", r.Status)
	}

	// --- The guards. ---
	// Nothing on the mount changed except through the backend.
	got := map[string]int64{}
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := mem.ReadDir(h.ctx, dir)
		h.must(err)
		for _, e := range entries {
			if e.Type == fsmeta.TypeDir {
				walk(dir + "/" + e.Name)
				continue
			}
			info, err := mem.Lstat(h.ctx, dir+"/"+e.Name)
			h.must(err)
			got[dir+"/"+e.Name] = info.Size
		}
	}
	walk(mountRoot + "/__all__")
	if !reflect.DeepEqual(got, dec.MountPaths()) {
		t.Fatalf("the mount changed under Kura:\n got  %v\n want %v", got, dec.MountPaths())
	}
	if v := mem.Violations(); len(v) != 0 {
		t.Fatalf("content was opened: %v", v)
	}
	if dec.ConfigCalls != 0 {
		t.Fatal("get_config was called")
	}
	// No secret in the log or in the event log.
	logs := h.logs.String()
	events := h.want(h.do("GET", "/events?limit=500&order=asc", nil), 200)
	for _, secret := range []string{e2eToken, e2eKey, siloSecret} {
		if strings.Contains(logs, secret) {
			t.Fatalf("the log holds a secret (%s...)", secret[:6])
		}
		if strings.Contains(string(events.Raw), secret) {
			t.Fatalf("the event log holds a secret (%s...)", secret[:6])
		}
	}
	// Settings of the engine are typed settings like the others.
	set := h.want(h.do("GET", "/settings", nil), 200)
	if !strings.Contains(string(set.Raw), "acquire.remove_replaced") || !strings.Contains(string(set.Raw), "index.animetosho.enabled") {
		t.Fatalf("settings: %s", set.Raw)
	}
	if r := h.do("PATCH", "/settings", M{"index.animetosho.base_url": "ftp://x"}); r.Status != 422 {
		t.Fatalf("a bad index URL: %d", r.Status)
	}
}

// TestSettingsThatCannotBeStored: a refused value is a 422 on its field; a
// database that cannot be written is a server error without its text.
func TestSettingsThatCannotBeStored(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	good := map[string]M{
		"seadex":       {"enabled": true, "base_url": "https://seadex.invalid", "cache_hours": 1},
		"media-server": {"enabled": true, "kind": "silo", "base_url": "http://silo.invalid", "api_key": "k"},
		"tmdb":         {"enabled": false, "api_key": "k"},
	}
	for name, body := range map[string]M{
		"seadex":       {"enabled": true, "base_url": "ftp://x"},
		"media-server": {"enabled": true, "kind": "silo", "base_url": "ftp://x", "api_key": "k"},
		"tmdb":         {"enabled": true, "api_key": "not a key"},
	} {
		if r := h.do("PUT", "/settings/"+name, body); r.Status != 422 || r.errCode() != "validation_failed" {
			t.Errorf("%s with a bad value: %d %s", name, r.Status, r.Raw)
		}
	}
	mustExec(t, h.rawDB(), `CREATE TRIGGER full BEFORE INSERT ON settings BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	for name, body := range good {
		if r := h.do("PUT", "/settings/"+name, body); r.Status != 500 || strings.Contains(string(r.Raw), "disk full") {
			t.Errorf("%s on a full disk: %d %s", name, r.Status, r.Raw)
		}
	}
}

// TestManualDirectoryName: only a ".." element is refused, not a name with
// an ellipsis.
func TestManualDirectoryName(t *testing.T) {
	h, _ := syntheticHarness(t)
	h.must(h.mem.AddFile(mountRoot+"/manual/[Grp] Kura... no Shiro (BD 1080p)/[Grp] Kura no Shiro - 01.mkv", 900<<20))
	backend := h.want(h.do("POST", "/backends", M{"name": "by hand", "kind": "manual", "download_dir": mountRoot + "/manual"}), 201).Body["id"]
	add := func(dir string) response {
		return h.do("POST", "/acquisitions", M{"backend_id": backend, "directory": dir, "aid": testfakes.AIDShiro})
	}
	h.want(add("[Grp] Kura... no Shiro (BD 1080p)"), 201)
	for _, bad := range []string{"..", "../manual", "a/../b"} {
		if r := add(bad); r.Status != 422 {
			t.Errorf("%s: %d %s", bad, r.Status, r.Raw)
		}
	}
}

// TestSettingsWithLockedSecrets: a secret that cannot be sealed because the
// key file is not this database's is a conflict, in every settings route.
func TestSettingsWithLockedSecrets(t *testing.T) {
	first := newHarness(t, harnessOptions{})
	first.setupAndLogin()
	first.want(first.do("PUT", "/settings/tmdb", M{"enabled": false, "api_key": "k"}), 200)
	first.close()
	first.must(os.Remove(filepath.Join(first.dir, "secret.key")))

	h := newHarness(t, harnessOptions{dir: first.dir})
	h.want(h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
	for name, body := range map[string]M{
		"media-server": {"enabled": true, "kind": "silo", "base_url": "http://silo.invalid", "api_key": "k"},
		"tmdb":         {"enabled": false, "api_key": "k"},
		"anidb":        {"password": "p"},
	} {
		if r := h.do("PUT", "/settings/"+name, body); r.Status != 409 || r.errCode() != "secrets_locked" {
			t.Errorf("%s: %d %s", name, r.Status, r.Raw)
		}
	}
}

// TestDashboardReportsAFailedRead: a read error after the first acquisition
// states is an error, not a smaller count.
func TestDashboardReportsAFailedRead(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.setupAndLogin()
	d := h.rawDB()
	for i, st := range []string{"available", "failed", "submitted"} {
		mustExec(t, d, `INSERT INTO acquisitions (anidb_aid, ownership, state, protocol, info_hash, title, created_at, updated_at) VALUES (1, 'external', ?, 'manual', ?, 'x', '', '')`, st, fmt.Sprint(i))
	}
	h.want(h.do("GET", "/dashboard", nil), 200)
	mustExec(t, d, `ALTER TABLE acquisitions RENAME TO acquisitions_stored`)
	// abs() of the smallest integer is an error; the states are read in order.
	mustExec(t, d, `CREATE VIEW acquisitions AS SELECT * FROM acquisitions_stored
		WHERE abs(CASE state WHEN 'submitted' THEN -9223372036854775808 ELSE 1 END) > 0`)
	if r := h.do("GET", "/dashboard", nil); r.Status != 500 {
		t.Errorf("dashboard: %d %s", r.Status, r.Raw)
	}
}
