package api

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
)

func perfTitle(i int) string {
	b := []byte("aaaa")
	for k := 3; k >= 0; k-- {
		b[k] = byte('a' + i%26)
		i /= 26
	}
	return "Kura Perf " + string(b)
}

// perfLibrary is the synthetic library of the importer's performance test:
// animeCount anime of perAnime episodes, two releases of every episode,
// with dataset files that know them.
func perfLibrary(t testing.TB, animeCount, perAnime int) (mem *fsmeta.MemFS, animeLists, animap string) {
	t.Helper()
	mem = fsmeta.NewMemFS()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(mem.AddDir(libRoot))
	must(mem.Mount(mountRoot, 9))
	var xml, js strings.Builder
	xml.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<anime-list>\n")
	js.WriteString(`{"version": 2, "generated_at": "2026-11-30T00:00:00Z", "sources": {"note": "synthetic"}, "attribution": {"license": "ODbL-1.0"}, "anime": [`)
	for i := 1; i <= animeCount; i++ {
		aid, tvdb, title := 100000+i, 9000000+i, perfTitle(i)
		fmt.Fprintf(&xml, "  <anime anidbid=\"%d\" tvdbid=\"%d\" defaulttvdbseason=\"1\" episodeoffset=\"\" tmdbtv=\"\" tmdbseason=\"\" tmdboffset=\"\" tmdbid=\"\" imdbid=\"\">\n    <name>%s</name>\n  </anime>\n", aid, tvdb, title)
		if i > 1 {
			js.WriteString(",")
		}
		fmt.Fprintf(&js, `{"anidb_id": %d, "type": "TV", "tvdb_id": %d, "last": {"regular": %d}, "episodes": [{"kind": "regular", "start": 1, "end": %d, "tvdb": [{"season": 1, "episode": 1}]}]}`,
			aid, tvdb, perAnime, perAnime)
		for ep := 1; ep <= perAnime; ep++ {
			for _, rel := range []struct{ group, res, quality string }{{"GrpA", "1080p", "WEBDL-1080p"}, {"GrpB", "720p", "HDTV-720p"}} {
				target := fmt.Sprintf("%s/__all__/[%s] %s [%s]/[%s] %s - %02d [%s][%08X].mkv", mountRoot, rel.group, title, rel.res, rel.group, title, ep, rel.res, aid*100+ep)
				link := fmt.Sprintf("%s/%s (2020) [tvdbid-%d]/Season 01/%s (2020) - S01E%02d - %03d - Episode [%s]-%s.mkv", libRoot, title, tvdb, title, ep, ep, rel.quality, rel.group)
				must(mem.AddFile(target, int64(700_000_000+ep)))
				must(mem.AddSymlink(link, target))
			}
		}
	}
	xml.WriteString("</anime-list>\n")
	js.WriteString(`], "entries": []}`)
	dir := t.TempDir()
	animeLists, animap = filepath.Join(dir, "anime-lists.xml"), filepath.Join(dir, "animap.json")
	must(os.WriteFile(animeLists, []byte(xml.String()), 0o644))
	must(os.WriteFile(animap, []byte(js.String()), 0o644))
	return mem, animeLists, animap
}

// TestRoutePerformance times the API routes on the synthetic library of
// 1,000 anime, 25,000 episodes and 50,000 assets, and reports the five
// heaviest. It guards against a route that stops scaling (a generous
// ceiling per request), not against small changes; the figures it logs are
// the ones recorded in docs/testing.md.
func TestRoutePerformance(t *testing.T) {
	if testing.Short() {
		t.Skip("route performance on the synthetic library; skipped under -short")
	}
	if raceEnabled {
		t.Skip("route performance on the synthetic library; the race detector makes the figures meaningless")
	}
	const animeCount, perAnime = 1000, 25
	mem, lists, animap := perfLibrary(t, animeCount, perAnime)
	h := newHarness(t, harnessOptions{mem: mem, datasets: func(rt *app.App) error {
		if _, err := rt.Datasets().ImportFile(t.Context(), "anime-lists", lists); err != nil {
			return err
		}
		_, err := rt.Datasets().ImportFile(t.Context(), "animap", animap)
		return err
	}})
	h.setupAndLogin()
	libID, _ := h.addRoots()
	start := time.Now()
	job := h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/scan", libID), nil), 202)
	jobID := job.Body["job_id"]
	if jobID == nil {
		jobID = job.Body["id"]
	}
	for deadline := time.Now().Add(10 * time.Minute); ; {
		j := h.want(h.do("GET", fmt.Sprintf("/jobs/%v", jobID), nil), 200).Body
		if j["state"] == "succeeded" {
			break
		}
		if j["state"] == "failed" || time.Now().After(deadline) {
			t.Fatalf("scan job: %v", j)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("scan of %d links through the API: %s", animeCount*perAnime*2, time.Since(start).Round(time.Millisecond))
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	pres := h.want(h.do("POST", "/presentations", M{"name": "anime", "root_path": pubRoot, "mode": "anidb"}), 201).Body["id"]
	start = time.Now()
	pub := h.want(h.do("POST", fmt.Sprintf("/presentations/%v/publish", pres), nil), 202)
	for deadline := time.Now().Add(10 * time.Minute); ; {
		j := h.want(h.do("GET", fmt.Sprintf("/jobs/%v", pub.Body["job_id"]), nil), 200).Body
		if j["state"] == "succeeded" {
			break
		}
		if j["state"] == "failed" || time.Now().After(deadline) {
			t.Fatalf("publish job: %v", j)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("publish of %d links through the API: %s", animeCount*perAnime, time.Since(start).Round(time.Millisecond))
	doc := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	profile := h.want(h.do("POST", "/quality-profiles", M{"name": "default", "document": doc.Body["document"]}), 201).Body["id"]
	var monitorID any
	for i := 1; i <= 25; i++ {
		m := h.want(h.do("POST", "/monitors", M{"aid": 100000 + i, "profile_id": profile, "mode": "all"}), 201)
		monitorID = m.Body["id"]
	}
	first := items(h.want(h.do("GET", "/anime?limit=1", nil), 200))
	if len(first) != 1 {
		t.Fatal("no anime after the scan")
	}
	animeID := first[0]["id"]
	if total := h.want(h.do("GET", "/anime?limit=1", nil), 200).Body["total"]; total != float64(animeCount) {
		t.Fatalf("anime in the library: %v", total)
	}

	routes := []struct{ method, path string }{
		{"GET", "/dashboard"},
		{"GET", "/anime?limit=50"},
		{"GET", "/anime?limit=500"},
		{"GET", "/anime?q=Perf%20aab&limit=50"},
		{"GET", fmt.Sprintf("/anime/%v", animeID)},
		{"GET", fmt.Sprintf("/anime/%v/episodes?limit=500", animeID)},
		{"GET", "/anime/by-aid/100500"},
		{"GET", "/identifications?status=review&limit=100"},
		{"GET", "/identifications?status=auto&limit=100"},
		{"GET", "/identifications?status=auto&limit=100&offset=40000"},
		{"GET", "/assets?limit=100"},
		{"GET", "/assets?q=aaab&limit=100"},
		{"GET", "/assets?state=missing&limit=100"},
		{"GET", "/source-findings?limit=100"},
		{"GET", "/events?limit=100"},
		{"GET", "/events/kinds"},
		{"GET", "/monitors"},
		{"GET", fmt.Sprintf("/monitors/%v/wanted", monitorID)},
		{"GET", "/acquisitions?limit=50"},
		{"GET", "/ownership/conflicts"},
		{"GET", "/metadata/status"},
		{"GET", "/jobs?limit=50"},
		{"GET", "/metrics"},
		{"POST", fmt.Sprintf("/presentations/%v/plan", pres)},
	}
	type timing struct {
		route  string
		median time.Duration
		bytes  int
	}
	var results []timing
	const runs = 5
	for _, rt := range routes {
		var took []time.Duration
		var size int
		for i := 0; i < runs; i++ {
			at := time.Now()
			r := h.do(rt.method, rt.path, nil)
			took = append(took, time.Since(at))
			if r.Status != 200 {
				t.Fatalf("%s %s: %d %s", rt.method, rt.path, r.Status, r.Raw[:min(len(r.Raw), 300)])
			}
			size = len(r.Raw)
		}
		sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
		results = append(results, timing{rt.method + " " + rt.path, took[runs/2], size})
	}
	sort.Slice(results, func(i, j int) bool { return results[i].median > results[j].median })
	for i, r := range results {
		mark := ""
		if i < 5 {
			mark = "  <- one of the five heaviest"
		}
		t.Logf("%8s  %7d B  %s%s", r.median.Round(100*time.Microsecond), r.bytes, r.route, mark)
	}
	// The plan of the whole library is the one request allowed seconds;
	// every read of a page must stay well under one.
	for _, r := range results {
		limit := 2 * time.Second
		if strings.Contains(r.route, "/plan") {
			limit = 20 * time.Second
		}
		if r.median > limit {
			t.Errorf("%s took %s (limit %s)", r.route, r.median, limit)
		}
	}
}
