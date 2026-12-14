package mapping

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
)

// localData returns the directory holding the real dataset files, or skips.
// KURA_LOCAL_DATA overrides the default <repo>/local.
func localData(t testing.TB) string {
	dir := os.Getenv("KURA_LOCAL_DATA")
	if dir == "" {
		dir = filepath.Join("..", "..", "local")
	}
	for _, name := range []string{"anime-list-master.xml", "animap.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Skipf("real datasets not available (%v); set KURA_LOCAL_DATA", err)
		}
	}
	return dir
}

func statLines(stats map[string]int, prefix string) string {
	var keys []string
	for k := range stats {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&sb, " %s=%d", strings.TrimPrefix(k, prefix), stats[k])
	}
	return sb.String()
}

func refsOf(ms []Match) string {
	var parts []string
	for _, m := range ms {
		var labels []string
		for _, r := range m.Refs {
			labels = append(labels, r.Label())
		}
		parts = append(parts, fmt.Sprintf("aid %d %s part %d/%d [%s %s via %s]",
			m.Refs[0].AID, strings.Join(labels, "+"), m.PartIndex, m.PartCount, m.State, m.Confidence, m.Segment.Source))
	}
	if len(parts) == 0 {
		return "(no match)"
	}
	return strings.Join(parts, "; ")
}

func hasRef(ms []Match, aid int, kind domain.EpKind, number int) bool {
	for _, m := range ms {
		for _, r := range m.Refs {
			if r == (domain.EpisodeRef{AID: aid, Kind: kind, Number: number}) {
				return true
			}
		}
	}
	return false
}

func TestRealDatasets(t *testing.T) {
	dir := localData(t)

	var before runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()

	open := func(name string) *os.File {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	al, err := ParseAnimeLists(open("anime-list-master.xml"))
	if err != nil {
		t.Fatalf("ParseAnimeLists: %v", err)
	}
	tAL := time.Since(start)
	am, err := ParseAnimap(open("animap.json"))
	if err != nil {
		t.Fatalf("ParseAnimap: %v", err)
	}
	tAM := time.Since(start) - tAL
	eff := Merge(al, am)
	tMerge := time.Since(start) - tAL - tAM
	ix := NewIndex(eff)
	total := time.Since(start)

	// The bound is on what the parse leaves behind, so the garbage of the
	// parse is collected first. Without the collection the reading is
	// whatever the collector has not reached yet: it depended on what else
	// the machine was running, and went over the bound in a full parallel
	// test run. Both datasets, the merge and the index stay reachable, as
	// they do in the application while an import is activated.
	var after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&after)
	live := (after.HeapAlloc - min(before.HeapAlloc, after.HeapAlloc)) >> 20
	t.Logf("timing: anime-lists %v, animap %v, merge %v, index %v, total %v; total allocated %d MB, live heap %d MB",
		tAL.Round(time.Millisecond), tAM.Round(time.Millisecond), tMerge.Round(time.Millisecond),
		(total - tAL - tAM - tMerge).Round(time.Millisecond), total.Round(time.Millisecond),
		(after.TotalAlloc-before.TotalAlloc)>>20, live)
	if !testing.Short() && total > 3*time.Second && os.Getenv("KURA_SKIP_TIMING") == "" && !raceEnabled {
		t.Errorf("parse + merge + index took %v, want under 3s", total)
	}
	if live > 300 {
		t.Errorf("live heap %d MB, want under 300 MB", live)
	}

	for _, d := range []*Dataset{al, am} {
		t.Logf("%s: anime=%d episodes=%d with_eid=%d links=%d segments=%d warnings=%d",
			d.Source, d.Stats["anime"], d.Stats["episodes"], d.Stats["episodes_with_eid"], d.Stats["links"], d.Stats["segments"], len(d.Warnings))
		t.Logf("%s segments by provider.state:%s", d.Source, statLines(d.Stats, "segments."))
		for i, w := range d.Warnings {
			if i == 15 {
				t.Logf("  ... %d more warnings", len(d.Warnings)-i)
				break
			}
			t.Logf("  warning: %s", w)
		}
	}
	t.Logf("effective: anime=%d episodes=%d segments=%d conflicts=%d", len(eff.Anime), len(eff.Episodes), len(eff.Segments), len(eff.Conflicts))
	t.Logf("effective segments by provider.state:%s", statLines(eff.Stats, "segments."))
	t.Logf("effective segments by confidence:%s", statLines(eff.Stats, "confidence."))
	t.Logf("conflicts by provider:%s", statLines(eff.Stats, "conflicts."))

	if al.Stats["anime"] < 15000 || am.Stats["anime"] < 15000 {
		t.Errorf("anime counts too low: anime-lists %d, animap %d", al.Stats["anime"], am.Stats["anime"])
	}
	if am.Stats["episodes_with_eid"] < 250000 {
		t.Errorf("animap episodes with EID = %d, want over 250000", am.Stats["episodes_with_eid"])
	}

	// Conflicts between the two datasets.
	tvdbConflicts := 0
	for _, c := range eff.Conflicts {
		if c.Provider == "tvdb" {
			tvdbConflicts++
		}
	}
	t.Logf("conflicts between anime-lists and animap: %d in total, %d on TVDB episodes; ten examples:", len(eff.Conflicts), tvdbConflicts)
	shown := 0
	step := len(eff.Conflicts)/10 + 1
	for i := 0; i < len(eff.Conflicts) && shown < 10; i += step {
		c := eff.Conflicts[i]
		t.Logf("  aid %d %s %d-%d %s: %s says %s; %s says %s", c.AID, c.Kind, c.SrcStart, c.SrcEnd, c.Provider,
			c.Winner.Source, describe(&c.Winner), c.Loser.Source, describe(&c.Loser))
		shown++
	}

	// Real lookups.
	type lookup struct {
		name   string
		got    []Match
		aid    int
		number int
	}
	lookups := []lookup{
		{"TVDB 78857 S01E03 (Naruto)", ix.FromProvider("tvdb", "78857", 1, 3), 239, 3},
		{"TVDB 78857 absolute 103 (Naruto)", ix.FromAbsolute("tvdb", "78857", 103), 239, 103},
		{"TVDB 79824 absolute 250 (Naruto Shippuden)", ix.FromAbsolute("tvdb", "79824", 250), 4880, 250},
		{"TVDB 331753 S01E44 (Black Clover)", ix.FromProvider("tvdb", "331753", 1, 44), 12665, 44},
		{"TVDB 321285 absolute 200 (Boruto)", ix.FromAbsolute("tvdb", "321285", 200), 12661, 200},
		{"TVDB 71361 S02E01 (InuYasha)", ix.FromProvider("tvdb", "71361", 2, 1), 144, 28},
	}
	for _, l := range lookups {
		t.Logf("%s -> %s", l.name, refsOf(l.got))
		if !hasRef(l.got, l.aid, domain.KindRegular, l.number) {
			t.Errorf("%s: want aid %d R%d among the matches", l.name, l.aid, l.number)
		}
	}
	// Worked examples from the research notes, on the real data.
	type example struct {
		name   string
		got    []Match
		aid    int
		kind   domain.EpKind
		number int
	}
	for _, e := range []example{
		{"TVDB 267440 S04E17 (Attack on Titan Final Season part 2)", ix.FromProvider("tvdb", "267440", 4, 17), 16177, "R", 1},
		{"TVDB 267440 S04E29 (Attack on Titan Final Season finale)", ix.FromProvider("tvdb", "267440", 4, 29), 17303, "R", 1},
		{"TVDB 70863 S00E01 (Rurouni Kenshin Requiem, 3:1)", ix.FromProvider("tvdb", "70863", 0, 1), 422, "R", 3},
		{"TVDB 102261 S00E04 (Nekomonogatari Kuro, 1:4)", ix.FromProvider("tvdb", "102261", 0, 4), 9453, "R", 1},
		{"TVDB 102261 S01E13 (Bakemonogatari special 1)", ix.FromProvider("tvdb", "102261", 1, 13), 6327, "S", 1},
		{"TVDB 102261 S00E21 (Koyomimonogatari 1)", ix.FromProvider("tvdb", "102261", 0, 21), 11827, "R", 1},
		{"TVDB 278626 S01E13 (UBW second cour 1)", ix.FromProvider("tvdb", "278626", 1, 13), 10760, "R", 1},
		{"TVDB 402033 S02E01 (Link Click 2)", ix.FromProvider("tvdb", "402033", 2, 1), 16531, "R", 1},
	} {
		t.Logf("%s -> %s", e.name, refsOf(e.got))
		if !hasRef(e.got, e.aid, e.kind, e.number) {
			t.Errorf("%s: want aid %d %s%d among the matches", e.name, e.aid, e.kind, e.number)
		}
	}

	// The forward direction for the same episodes.
	for _, ref := range []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 103}, {AID: 4880, Kind: domain.KindRegular, Number: 250}} {
		for _, tg := range ix.ToProvider(ref, "tvdb", "") {
			t.Logf("aid %d %s -> tvdb %s %s %v [%s %s]", ref.AID, ref.Label(), tg.Segment.ExternalID, tg.Segment.Ordering, tg.Episodes, tg.State, tg.Confidence)
		}
	}
	if got := ix.ToProvider(domain.EpisodeRef{AID: 239, Kind: domain.KindRegular, Number: 103}, "tvdb", OrderingAired); len(got) != 1 ||
		len(got[0].Episodes) != 1 || got[0].Episodes[0].Season != 3 || got[0].Episodes[0].Number != 20 {
		t.Errorf("aid 239 R103 aired on TVDB = %+v, want S03E20", got)
	}

	// Property: every mapped 1:1 segment round-trips through both directions.
	checked, segments := 0, 0
	for i := range eff.Segments {
		s := &eff.Segments[i].Segment
		if s.State != StateMapped || !linear(s) || s.ObjKind != ObjSeries {
			continue
		}
		segments++
		end := s.SrcEnd
		if end == 0 {
			end = s.SrcStart + 2
		}
		for _, ep := range []int{s.SrcStart, (s.SrcStart + end) / 2, end} {
			// An open tail past the anime's last known episode yields to
			// other matches by design; see Index.FromProvider.
			if a, ok := ix.Anime(s.AID); ok && s.SrcEnd == 0 && a.Last != nil && ep > a.Last[s.Kind] {
				continue
			}
			ref := domain.EpisodeRef{AID: s.AID, Kind: s.Kind, Number: ep}
			found := false
			for _, tg := range ix.ToProvider(ref, s.Provider, s.Ordering) {
				if tg.Segment.ExternalID != s.ExternalID || tg.Segment.Season != s.Season || tg.Segment.SrcStart != s.SrcStart || tg.Segment.TgtStart != s.TgtStart || !linear(&tg.Segment) {
					continue
				}
				if len(tg.Episodes) != 1 {
					t.Fatalf("%+v: 1:1 segment gave %d episodes for %s", *s, len(tg.Episodes), ref.Label())
				}
				pe := tg.Episodes[0]
				var back []Match
				if pe.Ordering == OrderingAbsolute {
					back = ix.FromAbsolute(pe.Provider, pe.ExternalID, pe.Number)
				} else {
					back = ix.FromProvider(pe.Provider, pe.ExternalID, pe.Season, pe.Number)
				}
				if !hasRef(back, ref.AID, ref.Kind, ref.Number) {
					t.Fatalf("round trip lost aid %d %s: %v -> %s", ref.AID, ref.Label(), pe, refsOf(back))
				}
				found = true
			}
			if !found {
				t.Fatalf("ToProvider did not return segment %+v for %s", *s, ref.Label())
			}
			checked++
		}
	}
	t.Logf("round trip: %d episodes checked over %d mapped 1:1 segments", checked, segments)
}

func describe(s *domain.Segment) string {
	if s.State == StateAbsent {
		return "absent"
	}
	end := fmt.Sprint(s.TgtEnd)
	if s.TgtEnd == 0 {
		end = "open"
	}
	where := s.Ordering
	if s.HasSeason {
		where = fmt.Sprintf("s%d", s.Season)
	}
	return fmt.Sprintf("%s %s %s %d-%s (%d:%d, %s)", s.ObjKind, s.ExternalID, where, s.TgtStart, end, perStep(s.SrcPerStep), perStep(s.TgtPerStep), s.State)
}
