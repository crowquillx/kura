package arr_test

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/arr"
	"github.com/crowquillx/kura/internal/quality"
)

// TestLocalCorpus runs a recorded indexer search through a real Sonarr
// profile, both read from git-ignored files under local/. It is skipped
// when they are absent, asserts little and prints a report: run it with
// -v to compare Kura's decisions with what Sonarr does.
//
// It evaluates the profile only: no episode is resolved, so off_target,
// coverage and the size bounds play no part, and no release has a SeaDex
// mark.
func TestLocalCorpus(t *testing.T) {
	read := func(path string, dst any) bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return true
	}
	var profiles []arr.QualityProfile
	var cfs []arr.CustomFormat
	var results []struct {
		Title   string `json:"title"`
		Indexer string `json:"indexer"`
	}
	if !read("../../local/sonarr-anime-debrid/sad-qp.json", &profiles) || !read("../../local/sonarr-anime-debrid/sad-cf.json", &cfs) ||
		!read("../../local/live-search/prow-cb.json", &results) {
		t.Skip("the local Sonarr profile and search corpus are not here")
	}
	section := arr.Build(quality.ArrOrigin{Instance: "local", Kind: arr.KindSonarr}, profiles[0], cfs, nil)
	nf, ns, nskip, nq := section.Counts()
	t.Logf("profile %q: %d formats, %d specifications, %d skipped, %d allowed qualities; min %d, cutoff %d", profiles[0].Name, nf, ns, nskip, nq,
		section.MinFormatScore, section.CutoffFormatScore)
	for _, s := range section.Skipped {
		t.Errorf("skipped %s: %s", s.Name, s.Reason)
	}
	p := quality.Default()
	p.Arr = &section

	type row struct {
		title string
		d     quality.Decision
	}
	var accepted, rejected []row
	byCode := map[string]int{}
	byFormat := map[string]int{}
	byQuality := map[string]int{}
	seen := map[string]bool{}
	dup := 0
	for _, r := range results {
		if seen[r.Title] {
			dup++
			continue
		}
		seen[r.Title] = true
		d := quality.Evaluate(p, candidate(r.Title))
		byQuality[d.Arr.Quality]++
		if d.Accepted {
			accepted = append(accepted, row{r.Title, d})
			continue
		}
		rejected = append(rejected, row{r.Title, d})
		for _, rej := range d.Rejections {
			byCode[rej.Code]++
			if rej.Code == "format_rejected" {
				byFormat[strings.SplitN(strings.TrimPrefix(rej.Detail, "custom format "), " (score", 2)[0]]++
			}
		}
	}
	hist := func(m map[string]int) string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] || (m[keys[i]] == m[keys[j]] && keys[i] < keys[j]) })
		var parts []string
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
		}
		return strings.Join(parts, "; ")
	}
	t.Logf("%d results, %d distinct titles (%d repeats): %d accepted, %d rejected", len(results), len(seen), dup, len(accepted), len(rejected))
	t.Logf("rejection codes (a release can have several): %s", hist(byCode))
	t.Logf("formats that rejected: %s", hist(byFormat))
	t.Logf("Sonarr qualities: %s", hist(byQuality))
	sort.SliceStable(accepted, func(i, j int) bool { return accepted[i].d.Score > accepted[j].d.Score })
	names := func(d quality.Decision) string {
		var out []string
		for _, f := range d.Arr.Formats {
			out = append(out, fmt.Sprintf("%s %+d", f.Name, f.Score))
		}
		return strings.Join(out, ", ")
	}
	t.Log("top 15 accepted:")
	for i, r := range accepted {
		if i == 15 {
			break
		}
		t.Logf("  %2d. %s | %s | format score %d (%s)", i+1, r.title, r.d.Arr.Quality, r.d.Arr.FormatScore, names(r.d))
	}
	t.Log("15 notable rejections (the first of each kind):")
	kinds := map[string]bool{}
	n := 0
	for _, r := range rejected {
		rej := r.d.Rejections[0]
		kind := rej.Code
		if rej.Code == "format_rejected" {
			kind = rej.Detail[:strings.Index(rej.Detail, " (score")]
		}
		if kinds[kind] || n == 15 {
			continue
		}
		kinds[kind] = true
		n++
		var cs []string
		for _, x := range r.d.Rejections {
			cs = append(cs, x.Code)
		}
		t.Logf("  %s | %s | %s | %s", r.title, r.d.Arr.Quality, strings.Join(cs, ","), rej.Detail)
	}
	if len(accepted) == 0 || len(rejected) == 0 {
		t.Errorf("accepted %d, rejected %d: a profile that takes or refuses everything is not being evaluated", len(accepted), len(rejected))
	}
}
