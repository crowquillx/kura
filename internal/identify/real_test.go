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
	for _, f := range []string{"anime-list-master.xml", "animap.json", "library-links.tsv"} {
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
// the links Sonarr got wrong: a wrong link next to a right one is a source
// finding on an applied claim; a wrong link on its own is queued for review
// with both candidates.
func TestRealLibrary(t *testing.T) {
	dir := localDir(t)
	ix, titles := loadReal(t, dir)
	f, err := os.Open(filepath.Join(dir, "library-links.tsv"))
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
	wrong, findings, lone := 0, 0, 0
	conf := map[float64]int{}
	// The first-pass results of each release folder, for the consensus.
	folders := map[string][]Result{}
	var folderOrder []string
	for _, target := range order {
		rel := strings.TrimPrefix(target, "/mnt/remote/decypharr/__all__/")
		in := Input{Release: parse.ParsePath(rel), HasRelease: true, ReleaseFolder: filepath.Dir(rel)}
		for _, l := range byTarget[target] {
			in.Sources = append(in.Sources, Source{Path: l, Parsed: parse.ParsePath(l)})
		}
		res := Identify(in, ix, titles, Options{})
		if _, seen := folders[in.ReleaseFolder]; !seen {
			folderOrder = append(folderOrder, in.ReleaseFolder)
		}
		folders[in.ReleaseFolder] = append(folders[in.ReleaseFolder], res)
		counts[res.Status+"/"+string(res.Tier)]++
		if res.Status == StatusAuto {
			conf[res.Confidence]++
		}
		findings += len(res.SourceFindings)
		if (len(res.SourceFindings) > 0) != (res.Reason == ReasonSourceLinkConflict) {
			t.Errorf("findings and reason disagree: %s %q %+v", res.Status, res.Reason, res.SourceFindings)
		}
		if res.Status == StatusReview {
			reasons[res.Reason] = append(reasons[res.Reason], res.Summary)
		}
		if strings.Contains(target, "Naruto.v4.480p.DVD") {
			// A JySzE file numbered N must never be applied to another episode.
			for _, l := range byTarget[target] {
				lp := parse.ParsePath(l)
				if len(lp.AltEpisodes) > 0 && len(in.Release.Episodes) > 0 && lp.AltEpisodes[0].Start != in.Release.Episodes[0].Start {
					wrong++
					named := false
					for _, f := range res.SourceFindings {
						named = named || (f.Link == l && f.Kind == FindingWrongLink && len(f.Claims) == 1 && f.Claims[0].Number == lp.AltEpisodes[0].Start &&
							len(f.Is) == 1 && f.Is[0].Number == in.Release.Episodes[0].Start)
					}
					switch {
					case len(byTarget[target]) == 1:
						// Only the wrong link exists: the release name is the lone dissenter.
						lone++
						if res.Status != StatusReview || res.Reason != ReasonPositionalConflict || len(res.Candidates) < 2 {
							t.Errorf("lone wrong link not queued: %s -> %s: %s %s", l, rel, res.Status, res.Summary)
						}
					case res.Status != StatusAuto || res.Confidence != ConfLinkConflict || !named:
						t.Errorf("wrong link next to a right one not reported as a finding: %s -> %s: %s %s %+v", l, rel, res.Status, res.Summary, res.SourceFindings)
					}
				}
			}
		}
	}
	t.Logf("assets %d, by status/tier %v, auto by confidence %v, wrong JySzE links caught %d (%d alone, %d as findings)", len(order), counts, conf, wrong, lone, findings)
	// The release-folder consensus over the same results: the four files
	// with only a wrong link are identified by their own names.
	after, afterReasons, settled := map[string]int{}, map[string]int{}, 0
	for _, folder := range folderOrder {
		first := folders[folder]
		for i, res := range FolderConsensus(folder, first, FolderOptions{}) {
			after[res.Status]++
			switch {
			case res.Status == StatusReview:
				afterReasons[res.Reason]++
			case res.Reason == ReasonFolderConsensus:
				settled++
				if first[i].Reason != ReasonPositionalConflict || res.Confidence != ConfFolderConsensus || len(res.SourceFindings) != 1 || len(res.Refs) != 1 ||
					!strings.Contains(folder, "Naruto.v4.480p.DVD") {
					t.Errorf("folder consensus: %s in %s: %s", first[i].Reason, folder, res.Summary)
				}
			case res.Hash() != first[i].Hash():
				t.Errorf("the consensus changed a result it had no business with: %s", res.Summary)
			}
		}
	}
	t.Logf("after the folder consensus: %v, review %v, settled by consensus %d", after, afterReasons, settled)
	if settled != 4 || after[StatusAuto] != 1113 || after[StatusReview] != 1 || afterReasons[ReasonAmbiguousAnime] != 1 {
		t.Errorf("after the folder consensus: %v, review %v, settled %d", after, afterReasons, settled)
	}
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
	if wrong != 17 || lone != 4 || findings != 13 {
		t.Errorf("expected 17 wrong JySzE links (4 alone, 13 findings), found %d (%d, %d)", wrong, lone, findings)
	}
	if conf[0.95] != 1096 || conf[0.90] != 13 || counts["review/weak"] != 5 || len(reasons[ReasonPositionalConflict]) != 4 || len(reasons[ReasonAmbiguousAnime]) != 1 {
		t.Errorf("counts changed: auto by confidence %v, by status %v", conf, counts)
	}
}
