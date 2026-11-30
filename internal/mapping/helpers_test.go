package mapping

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

// segString renders a segment on one line:
//
//	9453 R 1-1 -> tvdb series 102261 aired s0 3-6 1:4 mapped
func segString(s *domain.Segment) string {
	rng := func(a, b int) string {
		if b == 0 {
			return fmt.Sprintf("%d-", a)
		}
		return fmt.Sprintf("%d-%d", a, b)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d %s %s -> %s %s %s", s.AID, s.Kind, rng(s.SrcStart, s.SrcEnd), s.Provider, s.ObjKind, s.ExternalID)
	if s.State == StateAbsent {
		sb.WriteString(" absent")
		return sb.String()
	}
	sb.WriteString(" " + s.Ordering)
	if s.HasSeason {
		fmt.Fprintf(&sb, " s%d", s.Season)
	}
	fmt.Fprintf(&sb, " %s %d:%d %s", rng(s.TgtStart, s.TgtEnd), s.SrcPerStep, s.TgtPerStep, s.State)
	if len(s.ProviderEpisodeIDs) > 0 {
		fmt.Fprintf(&sb, " ids=%s", strings.Join(s.ProviderEpisodeIDs, ","))
	}
	return sb.String()
}

func datasetSegments(d *Dataset, aid int, provider string) []string {
	var out []string
	for i := range d.Segments {
		if s := &d.Segments[i]; s.AID == aid && (provider == "" || s.Provider == provider) {
			out = append(out, segString(s))
		}
	}
	return out
}

func effectiveSegments(e *Effective, aid int, provider string) []string {
	var out []string
	for i := range e.Segments {
		if s := &e.Segments[i]; s.AID == aid && (provider == "" || s.Provider == provider) {
			out = append(out, segString(&s.Segment)+" ["+s.Confidence+" "+strings.Join(s.Sources, "+")+"]")
		}
	}
	return out
}

func wantLines(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s:\n got:\n  %s\nwant:\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func parseFixtures(t testing.TB) (al, am *Dataset) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "anime-lists.xml"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if al, err = ParseAnimeLists(f); err != nil {
		t.Fatalf("ParseAnimeLists: %v", err)
	}
	g, err := os.Open(filepath.Join("testdata", "animap.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if am, err = ParseAnimap(g); err != nil {
		t.Fatalf("ParseAnimap: %v", err)
	}
	return al, am
}

// targetStrings renders ToProvider results, one line per target:
//
//	tvdb 102261 aired s0e3,s0e4 ids=1,2 [mapped agreed]
func targetStrings(ts []Target) []string {
	var out []string
	for _, t := range ts {
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s %s", t.Segment.Provider, t.Segment.ExternalID)
		if t.State != StateAbsent {
			sb.WriteString(" " + t.Segment.Ordering + " ")
			for i, e := range t.Episodes {
				if i > 0 {
					sb.WriteByte(',')
				}
				if e.Provider != t.Segment.Provider || e.ExternalID != t.Segment.ExternalID || e.Ordering != t.Segment.Ordering {
					sb.WriteString("MISMATCH")
				}
				if t.Segment.HasSeason {
					fmt.Fprintf(&sb, "s%de%d", e.Season, e.Number)
				} else {
					fmt.Fprintf(&sb, "%d", e.Number)
				}
			}
		}
		if len(t.EpisodeIDs) > 0 {
			fmt.Fprintf(&sb, " ids=%s", strings.Join(t.EpisodeIDs, ","))
		}
		fmt.Fprintf(&sb, " [%s %s]", t.State, t.Confidence)
		out = append(out, sb.String())
	}
	return out
}

// matchStrings renders reverse lookups, one line per match:
//
//	9453 R1 part 2/4 [mapped agreed]
func matchStrings(ms []Match) []string {
	var out []string
	for _, m := range ms {
		var labels []string
		for _, r := range m.Refs {
			if r.AID != m.Refs[0].AID {
				labels = append(labels, "MISMATCH")
			}
			labels = append(labels, string(r.Kind)+fmt.Sprint(r.Number))
		}
		out = append(out, fmt.Sprintf("%d %s part %d/%d [%s %s]", m.Refs[0].AID, strings.Join(labels, "+"), m.PartIndex, m.PartCount, m.State, m.Confidence))
	}
	return out
}

func ref(aid int, kind domain.EpKind, n int) domain.EpisodeRef {
	return domain.EpisodeRef{AID: aid, Kind: kind, Number: n}
}
