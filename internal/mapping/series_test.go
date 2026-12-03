package mapping

import (
	"fmt"
	"testing"
)

func placementStrings(ps []SeasonPlacement) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		open := ""
		if p.OpenEnded {
			open = "+"
		}
		out = append(out, fmt.Sprintf("%d %s %s s%d %d%s %s", p.AID, p.Kind, p.Ordering, p.Season, p.Episodes, open, p.Confidence))
	}
	return out
}

func TestSeriesPlacements(t *testing.T) {
	_, ix := fixtureIndex(t)
	// One anime over five aired seasons, and in absolute order by
	// Anime-Lists' default.
	wantLines(t, "Naruto", placementStrings(ix.SeriesPlacements("tvdb", "78857")),
		"239 R aired s1 35 agreed", "239 R aired s2 48 agreed", "239 R aired s3 48 agreed", "239 R aired s4 48 agreed", "239 R aired s5 41 agreed",
		"239 R absolute s0 0+ default")
	// Several anime in one series: the regular episodes of the first in
	// season 1, others in season 0; specials of the first in both.
	got := placementStrings(ix.SeriesPlacements("tvdb", "102261"))
	for _, want := range []string{"6327 R aired s1 12+ default", "6327 S aired s0 1 agreed", "6327 S aired s1 3 agreed", "11827 R aired s0 12+ default"} {
		found := false
		for _, g := range got {
			found = found || g == want
		}
		if !found {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	if ps := ix.SeriesPlacements("tvdb", "0"); len(ps) != 0 {
		t.Errorf("unknown series: %v", ps)
	}
}
