package mapping

import (
	"reflect"
	"slices"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

// resolveFixture is a small effective mapping with one anime per case of
// ResolveEpisode. Everything in it is synthetic.
func resolveFixture() *Index {
	seg := func(aid int, kind domain.EpKind, a, b int, provider, obj, ext, ordering string, season, t0, t1, sps, tps int, state, conf string, ids []string, sources ...string) EffectiveSegment {
		return EffectiveSegment{Segment: domain.Segment{AID: aid, Kind: kind, SrcStart: a, SrcEnd: b, Provider: provider, ObjKind: obj, ExternalID: ext,
			Ordering: ordering, Season: season, HasSeason: ordering == OrderingAired, TgtStart: t0, TgtEnd: t1, SrcPerStep: sps, TgtPerStep: tps,
			State: state, ProviderEpisodeIDs: ids, Source: sources[0]}, Confidence: conf, Origin: "import", Sources: sources}
	}
	anime := func(aid int, last map[domain.EpKind]int, links ...domain.AnimeLink) domain.AnimeRecord {
		return domain.AnimeRecord{AID: aid, Type: "TV", Last: last, Links: links}
	}
	eff := &Effective{
		Anime: []domain.AnimeRecord{
			anime(100, map[domain.EpKind]int{"R": 12, "S": 2}, domain.AnimeLink{Provider: "tmdb", ObjKind: ObjMovie, ExternalID: "9"}, domain.AnimeLink{Provider: "tmdb", ObjKind: ObjSeries, ExternalID: "500"}),
			anime(200, map[domain.EpKind]int{"R": 2}),
			anime(300, map[domain.EpKind]int{"R": 3}),
			anime(301, map[domain.EpKind]int{"R": 1}),
			anime(400, map[domain.EpKind]int{"R": 12}),
			anime(500, map[domain.EpKind]int{"R": 1}),
			anime(600, map[domain.EpKind]int{"R": 2}),
			anime(700, map[domain.EpKind]int{"R": 1}),
		},
		Segments: []EffectiveSegment{
			// 1:1, with episode IDs, stated by two sources at TVDB.
			seg(100, "R", 1, 12, "tmdb", ObjSeries, "500", OrderingAired, 2, 1, 12, 1, 1, StateMapped, ConfSingle, []string{"9001", "9002"}, SourceAnimeLists),
			seg(100, "R", 1, 12, "tvdb", ObjSeries, "600", OrderingAired, 2, 1, 12, 1, 1, StateMapped, ConfAgreed, nil, SourceAnimeLists, SourceAnimap),
			// A special in season 0, and one the provider does not have.
			seg(100, "S", 1, 1, "tmdb", ObjSeries, "500", OrderingAired, 0, 7, 7, 1, 1, StateMapped, ConfSingle, nil, SourceAnimap),
			seg(100, "S", 2, 2, "tmdb", ObjSeries, "500", "", 0, 0, 0, 1, 1, StateAbsent, ConfSingle, nil, SourceAnimap),
			// One AniDB episode over four provider episodes.
			seg(200, "R", 1, 1, "tmdb", ObjSeries, "501", OrderingAired, 0, 3, 6, 1, 4, StateMapped, ConfAgreed, nil, SourceAnimap),
			// Three AniDB episodes in one provider episode, which an
			// episode of another anime shares.
			seg(300, "R", 1, 3, "tmdb", ObjSeries, "502", OrderingAired, 1, 5, 5, 3, 1, StateMapped, ConfSingle, nil, SourceAnimap),
			seg(301, "R", 1, 1, "tmdb", ObjSeries, "502", OrderingAired, 1, 5, 5, 1, 1, StateMapped, ConfSingle, nil, SourceAnimap),
			// An inherited default.
			seg(400, "R", 1, 0, "tmdb", ObjSeries, "503", OrderingAired, 1, 1, 0, 1, 1, StateDefault, ConfDefault, nil, SourceAnimeLists),
			// A film.
			seg(500, "R", 1, 1, "tmdb", ObjMovie, "73529", OrderingEntry, 0, 0, 0, 1, 1, StateMapped, ConfSingle, nil, SourceAnimap),
			// Filed in two places.
			seg(600, "R", 1, 1, "tmdb", ObjSeries, "504", OrderingAired, 1, 1, 1, 1, 1, StateMapped, ConfSingle, nil, SourceAnimeLists),
			seg(600, "R", 1, 1, "tmdb", ObjSeries, "504", OrderingAired, 0, 9, 9, 1, 1, StateMapped, ConfConflict, nil, SourceAnimap),
			// An absolute numbering only.
			seg(700, "R", 1, 0, "tmdb", ObjSeries, "505", OrderingAbsolute, 0, 1, 0, 1, 1, StateDefault, ConfDefault, nil, SourceAnimeLists),
		},
	}
	return NewIndex(eff)
}

func TestResolveEpisode(t *testing.T) {
	ix := resolveFixture()
	ep := func(ext string, season, number int, id string) Placement {
		return Placement{ExternalID: ext, Season: season, Number: number, EpisodeID: id}
	}
	one := func(p Placement) *Placement { return &p }
	cases := []struct {
		name     string
		ref      domain.EpisodeRef
		provider string
		want     Resolution
	}{
		{"one to one with an episode ID", ref(100, "R", 2), "tmdb",
			Resolution{State: StateMapped, Confidence: ConfSingle, Shape: ShapeOneToOne, Series: one(ep("500", 2, 2, "9002")), Sources: []string{SourceAnimeLists}}},
		{"one to one past the episode IDs", ref(100, "R", 5), "tmdb",
			Resolution{State: StateMapped, Confidence: ConfSingle, Shape: ShapeOneToOne, Series: one(ep("500", 2, 5, "")), Sources: []string{SourceAnimeLists}}},
		{"one to one at the other provider", ref(100, "R", 2), "tvdb",
			Resolution{State: StateMapped, Confidence: ConfAgreed, Shape: ShapeOneToOne, Series: one(ep("600", 2, 2, "")), Sources: []string{SourceAnimeLists, SourceAnimap}}},
		{"special mapped to season 0", ref(100, "S", 1), "tmdb",
			Resolution{State: StateMapped, Confidence: ConfSingle, Shape: ShapeOneToOne, Series: one(ep("500", 0, 7, "")), Sources: []string{SourceAnimap}}},
		{"absent", ref(100, "S", 2), "tmdb",
			Resolution{State: StateAbsent, Confidence: ConfSingle, Shape: ShapeNone, Sources: []string{SourceAnimap}}},
		{"unknown episode", ref(100, "R", 13), "tmdb",
			Resolution{State: StateUnknown, Shape: ShapeNone, Sources: []string{}}},
		{"unknown kind", ref(100, "C", 1), "tmdb",
			Resolution{State: StateUnknown, Shape: ShapeNone, Sources: []string{}}},
		{"unknown at the provider", ref(200, "R", 1), "tvdb",
			Resolution{State: StateUnknown, Shape: ShapeNone, Sources: []string{}}},
		{"unknown anime", ref(999, "R", 1), "tmdb",
			Resolution{State: StateUnknown, Shape: ShapeNone, Sources: []string{}}},
		{"one to many", ref(200, "R", 1), "tmdb",
			Resolution{State: StateMapped, Confidence: ConfAgreed, Shape: ShapeOneToMany, PartIndex: 1, PartCount: 4,
				Episodes: []Placement{ep("501", 0, 3, ""), ep("501", 0, 4, ""), ep("501", 0, 5, ""), ep("501", 0, 6, "")}, Sources: []string{SourceAnimap}}},
		{"many to one, a middle part", ref(300, "R", 2), "tmdb",
			Resolution{State: StateMapped, Confidence: ConfSingle, Shape: ShapeManyToOne, PartIndex: 2, PartCount: 4,
				Episodes: []Placement{ep("502", 1, 5, "")}, Sources: []string{SourceAnimap}}},
		{"many to one across two anime", ref(301, "R", 1), "tmdb",
			Resolution{State: StateMapped, Confidence: ConfSingle, Shape: ShapeManyToOne, PartIndex: 4, PartCount: 4,
				Episodes: []Placement{ep("502", 1, 5, "")}, Sources: []string{SourceAnimap}}},
		{"default", ref(400, "R", 7), "tmdb",
			Resolution{State: StateDefault, Confidence: ConfDefault, Shape: ShapeOneToOne, Series: one(ep("503", 1, 7, "")), Sources: []string{SourceAnimeLists}}},
		{"movie", ref(500, "R", 1), "tmdb",
			Resolution{State: StateMapped, Confidence: ConfSingle, Shape: ShapeOneToOne, MovieID: "73529", Sources: []string{SourceAnimap}}},
		{"filed in two places", ref(600, "R", 1), "tmdb",
			Resolution{State: StateMapped, Confidence: ConfConflict, Shape: ShapeAmbiguous,
				Episodes: []Placement{ep("504", 1, 1, ""), ep("504", 0, 9, "")}, Sources: []string{SourceAnimeLists, SourceAnimap}}},
		{"absolute numbering only", ref(700, "R", 3), "tmdb",
			Resolution{State: StateDefault, Confidence: ConfDefault, Shape: ShapeNone, Sources: []string{SourceAnimeLists}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.want.Provider = c.provider
			if got := ix.ResolveEpisode(c.ref, c.provider); !reflect.DeepEqual(got, c.want) {
				t.Errorf("ResolveEpisode(%v, %s):\n got %+v (series %+v)\nwant %+v (series %+v)", c.ref, c.provider, got, got.Series, c.want, c.want.Series)
			}
		})
	}
}

func TestTMDBSeries(t *testing.T) {
	ix := resolveFixture()
	for aid, want := range map[int]string{100: "500", 200: "", 999: ""} {
		if got := ix.TMDBSeries(aid); got != want {
			t.Errorf("TMDBSeries(%d) = %q, want %q", aid, got, want)
		}
	}
}

func TestTMDBSeason(t *testing.T) {
	ix := resolveFixture()
	type want struct {
		series        string
		season        int
		shared, found bool
	}
	for aid, w := range map[int]want{
		100: {"500", 2, false, true},
		200: {},                     // in season 0
		300: {"502", 1, true, true}, // anime 301 is in the same season
		400: {"503", 1, false, true},
		500: {}, // a film
		600: {}, // filed in two places
		700: {}, // an absolute numbering only
		999: {},
	} {
		series, season, shared, ok := ix.TMDBSeason(aid)
		if got := (want{series, season, shared, ok}); got != w {
			t.Errorf("TMDBSeason(%d) = %+v, want %+v", aid, got, w)
		}
	}
}

func TestTMDBSeasonExact(t *testing.T) {
	ix := resolveFixture()
	type want struct {
		series string
		season int
		ok     bool
	}
	for _, tc := range []struct {
		aid, last int
		want      want
	}{
		{100, 12, want{"500", 2, true}},
		{100, 13, want{}}, // episode 13 is placed nowhere
		{100, 0, want{}},
		{300, 3, want{}}, // three episodes in one, shared with anime 301
		{400, 12, want{"503", 1, true}},
		{200, 2, want{}}, // season 0, one episode over four
		{500, 1, want{}}, // a film
		{600, 1, want{}}, // filed in two places
		{700, 1, want{}}, // an absolute numbering only
		{999, 1, want{}},
	} {
		series, season, ok := ix.TMDBSeasonExact(tc.aid, tc.last)
		if got := (want{series, season, ok}); got != tc.want {
			t.Errorf("TMDBSeasonExact(%d, %d) = %+v, want %+v", tc.aid, tc.last, got, tc.want)
		}
	}
}

func TestTMDBSeriesSeasons(t *testing.T) {
	ix := resolveFixture()
	for _, tc := range []struct {
		series  string
		aid     int
		seasons []int
		places  bool
	}{
		{"500", 100, []int{2}, true},
		{"500", 400, []int{2}, false},
		{"502", 301, []int{1}, true},
		{"501", 200, nil, false}, // season 0 only
		{"505", 700, nil, false}, // absolute only
	} {
		seasons, places := ix.TMDBSeriesSeasons(tc.series, tc.aid)
		if !slices.Equal(seasons, tc.seasons) || places != tc.places {
			t.Errorf("TMDBSeriesSeasons(%s, %d) = %v %v, want %v %v", tc.series, tc.aid, seasons, places, tc.seasons, tc.places)
		}
	}
}
