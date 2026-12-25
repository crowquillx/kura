package api

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
)

// TestSourcesOf compares sourcesOf, which looks at one anime's segments,
// with a search through all of them.
func TestSourcesOf(t *testing.T) {
	var sets []*mapping.Dataset
	for _, name := range []string{"animap.json", "anime-lists.xml"} {
		f, err := os.Open(filepath.Join("..", "mapping", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		parse := mapping.ParseAnimap
		if name == "anime-lists.xml" {
			parse = mapping.ParseAnimeLists
		}
		ds, err := parse(f)
		if err != nil {
			t.Fatal(err)
		}
		sets = append(sets, ds)
	}
	eff := mapping.MergeWith(mapping.Options{Overrides: []mapping.Override{{Action: "add", AID: 239, Kind: "R", Provider: "tvdb",
		Segments: []domain.Segment{{SrcStart: 1, SrcEnd: 2, ObjKind: "series", ExternalID: "5", Ordering: "aired", TgtStart: 1, TgtEnd: 2}}}}}, sets...)
	origins := map[string]int{}
	for i := range eff.Segments {
		seg := eff.Segments[i].Segment
		for _, seg := range []domain.Segment{seg, {AID: seg.AID, Kind: seg.Kind, Provider: seg.Provider, Source: "none"}, {AID: seg.AID + 1}} {
			want, origin := []string{}, ""
			if seg.Source != "" {
				want = []string{seg.Source}
			}
			for _, es := range eff.Segments {
				if es.AID == seg.AID && es.Kind == seg.Kind && es.Provider == seg.Provider && es.ExternalID == seg.ExternalID && es.Ordering == seg.Ordering &&
					es.SrcStart == seg.SrcStart && es.SrcEnd == seg.SrcEnd && es.Season == seg.Season && es.TgtStart == seg.TgtStart {
					want, origin = es.Sources, es.Origin
					break
				}
			}
			got, gotOrigin := sourcesOf(eff, seg)
			if !reflect.DeepEqual(got, want) || gotOrigin != origin {
				t.Fatalf("%+v: %v %q, want %v %q", seg, got, gotOrigin, want, origin)
			}
			origins[origin]++
		}
	}
	if origins[mapping.OriginImport] == 0 || origins[mapping.OriginOverride] == 0 || origins[""] == 0 {
		t.Errorf("not every case was compared: %v", origins)
	}
}
