package identify

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/parse"
)

func localDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("KURA_LOCAL_DATA")
	if dir == "" {
		dir = filepath.Join("..", "..", "local")
	}
	for _, f := range []string{"anime-list-master.xml", "animap.json", "tanime-debrid-links.tsv"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Skipf("local data not present (%s)", f)
		}
	}
	return dir
}

func loadReal(t *testing.T, dir string) (*mapping.Index, *TitleIndex) {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "anime-list-master.xml"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	al, err := mapping.ParseAnimeLists(f)
	if err != nil {
		t.Fatal(err)
	}
	g, err := os.Open(filepath.Join(dir, "animap.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	am, err := mapping.ParseAnimap(g)
	if err != nil {
		t.Fatal(err)
	}
	eff := mapping.Merge(al, am)
	return mapping.NewIndex(eff), NewTitleIndex(eff.Anime)
}

// TestRealLibrary identifies every asset of the private manifest and checks
// that the links Sonarr got wrong are queued for review with both candidates.
func TestRealLibrary(t *testing.T) {
	dir := localDir(t)
	ix, titles := loadReal(t, dir)
	f, err := os.Open(filepath.Join(dir, "tanime-debrid-links.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	byTarget := map[string][]string{}
	var order []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		link, target, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			continue
		}
		if _, seen := byTarget[target]; !seen {
			order = append(order, target)
		}
		byTarget[target] = append(byTarget[target], link)
	}
	counts := map[string]int{}
	reasons := map[string][]string{}
	wrong := 0
	for _, target := range order {
		rel := strings.TrimPrefix(target, "/mnt/remote/decypharr/__all__/")
		in := Input{Release: parse.ParsePath(rel), HasRelease: true, ReleaseFolder: filepath.Dir(rel)}
		for _, l := range byTarget[target] {
			in.Sources = append(in.Sources, Source{Path: l, Parsed: parse.ParsePath(l)})
		}
		res := Identify(in, ix, titles, Options{})
		counts[res.Status+"/"+string(res.Tier)]++
		if res.Status == StatusReview {
			reasons[res.Reason] = append(reasons[res.Reason], res.Summary)
		}
		if strings.Contains(target, "Naruto.v4.480p.DVD") {
			// A JySzE file numbered N must never be applied to another episode.
			for _, l := range byTarget[target] {
				lp := parse.ParsePath(l)
				if len(lp.AltEpisodes) > 0 && len(in.Release.Episodes) > 0 && lp.AltEpisodes[0].Start != in.Release.Episodes[0].Start {
					wrong++
					if res.Status != StatusReview || res.Reason != ReasonPositionalConflict || len(res.Candidates) < 2 {
						t.Errorf("wrong link not caught: %s -> %s: %s %s", l, rel, res.Status, res.Summary)
					}
				}
			}
		}
	}
	t.Logf("assets %d, by status/tier %v, wrong JySzE links caught %d", len(order), counts, wrong)
	var rs []string
	for r := range reasons {
		rs = append(rs, r)
	}
	sort.Strings(rs)
	for _, r := range rs {
		t.Logf("review %s: %d, e.g. %s", r, len(reasons[r]), reasons[r][0])
		if os.Getenv("KURA_VERBOSE") != "" {
			for _, s := range reasons[r] {
				t.Log("   ", s)
			}
		}
	}
	if wrong != 17 {
		t.Errorf("expected 17 wrong JySzE links, found %d", wrong)
	}
}
