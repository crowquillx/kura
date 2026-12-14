package library

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/publish"
)

func TestSyntheticIMDb(t *testing.T) {
	for _, c := range []struct {
		salt int
		show int64
		want string
	}{
		{417, 12, "tt9417000012"},
		{0, 1, "tt9000000001"},
		{999, 999_999, "tt9999999999"},
	} {
		got, err := SyntheticIMDb(c.salt, c.show)
		if err != nil || got != c.want || len(got) != 12 || !IsSyntheticIMDb(got) {
			t.Errorf("SyntheticIMDb(%d, %d) = %q, %v; want %q", c.salt, c.show, got, err, c.want)
		}
	}
	for _, c := range []struct {
		salt int
		show int64
	}{{-1, 1}, {1000, 1}, {1, 0}, {1, 1_000_000}} {
		if got, err := SyntheticIMDb(c.salt, c.show); err == nil {
			t.Errorf("SyntheticIMDb(%d, %d) = %q, want an error", c.salt, c.show, got)
		}
	}
	// A real IMDb ID, and anything near the form, is not synthetic.
	for _, id := range []string{"tt0409591", "tt12345678", "tt8417000012", "tt94170000123", "tt941700001", "TT9417000012", "tt9417000012 ", ""} {
		if IsSyntheticIMDb(id) {
			t.Errorf("IsSyntheticIMDb(%q) = true", id)
		}
	}
}

func TestDecodeSeasonZero(t *testing.T) {
	// Every number SeasonZeroNumber gives decodes to what it was made of.
	for season := 1; season <= 100; season += 33 {
		for kind, max := range map[domain.EpKind]int{"S": 399, "C": 199, "T": 199, "P": 99, "O": 99} {
			for n := 1; n <= max; n++ {
				v, ok := SeasonZeroNumber(season, kind, n)
				if !ok {
					t.Fatalf("no number for season %d %s%d", season, kind, n)
				}
				s, k, m, ok := DecodeSeasonZero(v)
				if !ok || s != season || k != kind || m != n {
					t.Fatalf("DecodeSeasonZero(%d) = %d %s %d %v, want %d %s %d", v, s, k, m, ok, season, kind, n)
				}
			}
		}
	}
	// The numbers SeasonZeroNumber never gives decode to nothing.
	for _, v := range []int{0, -1, 400, 600, 800, 900, 1000, 100_000, 100_001} {
		if s, k, n, ok := DecodeSeasonZero(v); ok {
			t.Errorf("DecodeSeasonZero(%d) = %d %s %d", v, s, k, n)
		}
	}
}

func nfoOf(des publish.Desired, rel string) string {
	for _, f := range des.Files {
		if f.RelPath == rel {
			return string(f.Content)
		}
	}
	return ""
}

func TestShowIDModes(t *testing.T) {
	items := []Item{ep(1, 1, "R", 1), ep(5, 2, "R", 500), ep(10, 4, "R", 1)}
	base := Inputs{Now: now, Mode: ModeFranchise, Anime: narutoFranchise(), Items: items}
	base.Anime[0].TMDBSeries = "46260" // Naruto, the first member of its show
	base.Anime[1].TMDBSeries = "31910"
	_, rep := Plan(base)
	base.Layout = apply(Layout{}, rep)
	// Shows are created in the order of first airing: InuYasha, Naruto.
	const inu, nar = 0, 1
	if base.Layout.Shows[inu].Folder != "InuYasha (2000)" || base.Layout.Shows[nar].Folder != "Naruto (2002)" {
		t.Fatalf("shows: %+v", base.Layout.Shows)
	}
	narID, inuID := base.Layout.Shows[nar].ID, base.Layout.Shows[inu].ID
	const narutoNFO, inuNFO = "Naruto (2002)/tvshow.nfo", "InuYasha (2000)/tvshow.nfo"

	// Mode "none", and no mode at all, write no provider ID.
	none, _ := Plan(base)
	for _, rel := range []string{narutoNFO, inuNFO} {
		if nfo := nfoOf(none, rel); nfo == "" || strings.Contains(nfo, "uniqueid") {
			t.Errorf("mode none: %s: %s", rel, nfo)
		}
	}
	explicit := base
	explicit.ShowIDMode = ShowIDNone
	if des, _ := Plan(explicit); !reflect.DeepEqual(des, none) {
		t.Error(`mode "none" differs from no mode`)
	}

	// Mode "synthetic_imdb" writes the stored ID and never derives one.
	syn := base
	syn.ShowIDMode = ShowIDSyntheticIMDb
	syn.Layout.Shows = append([]StoredShow(nil), base.Layout.Shows...)
	syn.Layout.Shows[nar].SyntheticIMDb = "tt9417000001"
	des, rep := Plan(syn)
	if nfo := nfoOf(des, narutoNFO); !strings.Contains(nfo, `<uniqueid type="imdb" default="true">tt9417000001</uniqueid>`) || strings.Count(nfo, "uniqueid") != 2 {
		t.Errorf("synthetic: %s", nfo)
	}
	if nfo := nfoOf(des, inuNFO); strings.Contains(nfo, "uniqueid") {
		t.Errorf("a show without a stored ID got one: %s", nfo)
	}
	if len(rep.ShowIDErrors) != 1 || rep.ShowIDErrors[0].ShowID != inuID || rep.ShowIDErrors[0].Mode != ShowIDSyntheticIMDb {
		t.Errorf("show ID errors: %+v", rep.ShowIDErrors)
	}
	// Only sidecar contents differ from mode "none": the links, their
	// paths and every other file are the same.
	if !reflect.DeepEqual(des.Links, none.Links) || len(des.Files) != len(none.Files) {
		t.Error("the mode changed links or the set of files")
	}
	for i, f := range des.Files {
		if o := none.Files[i]; f.RelPath != o.RelPath || f.Key != o.Key || (string(f.Content) != string(o.Content) && f.RelPath != narutoNFO) {
			t.Errorf("file %s changed", f.RelPath)
		}
	}

	// Mode "tmdb" writes the TMDB series of the show's first member, and
	// says so when that member has none.
	tm := base
	tm.ShowIDMode = ShowIDTMDB
	des, rep = Plan(tm)
	if nfo := nfoOf(des, narutoNFO); !strings.Contains(nfo, `<uniqueid type="tmdb" default="true">46260</uniqueid>`) || strings.Contains(nfo, "31910") {
		t.Errorf("tmdb: %s", nfo)
	}
	if nfo := nfoOf(des, inuNFO); strings.Contains(nfo, "uniqueid") {
		t.Errorf("tmdb without a link: %s", nfo)
	}
	if len(rep.ShowIDErrors) != 1 || rep.ShowIDErrors[0].Show != "InuYasha (2000)" || !strings.Contains(rep.ShowIDErrors[0].Error, "no TMDB series") {
		t.Errorf("show ID errors: %+v", rep.ShowIDErrors)
	}

	// A show whose franchise a reference library holds is refused, also
	// when the member that is held is not the first.
	owned := tm
	owned.Anime = append([]Anime(nil), tm.Anime...)
	owned.Anime[1].OwnedBy = "shoko"
	des, rep = Plan(owned)
	if nfo := nfoOf(des, narutoNFO); strings.Contains(nfo, "uniqueid") {
		t.Errorf("an owned show got a TMDB ID: %s", nfo)
	}
	found := false
	for _, e := range rep.ShowIDErrors {
		if e.ShowID == narID && strings.HasPrefix(e.Error, "refused") && strings.Contains(e.Error, `"shoko"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("no refusal for the owned show: %+v", rep.ShowIDErrors)
	}

	// A show's own mode beats the presentation's, in both directions.
	over := syn
	over.Layout.Shows = append([]StoredShow(nil), syn.Layout.Shows...)
	over.Layout.Shows[nar].IDMode = ShowIDNone
	over.Layout.Shows[inu].IDMode = ShowIDTMDB
	over.Anime = append([]Anime(nil), syn.Anime...)
	over.Anime[3].TMDBSeries = "35610"
	des, rep = Plan(over)
	if nfo := nfoOf(des, narutoNFO); strings.Contains(nfo, "uniqueid") {
		t.Errorf("override none: %s", nfo)
	}
	if nfo := nfoOf(des, inuNFO); !strings.Contains(nfo, `<uniqueid type="tmdb" default="true">35610</uniqueid>`) || len(rep.ShowIDErrors) != 0 {
		t.Errorf("override tmdb: %s %+v", nfo, rep.ShowIDErrors)
	}

	// A show the plan creates gets its TMDB ID at once and its synthetic
	// ID once it is stored.
	fresh := Inputs{Now: now, Mode: ModeFranchise, Anime: base.Anime, Items: items, ShowIDMode: ShowIDSyntheticIMDb}
	des, rep = Plan(fresh)
	if nfo := nfoOf(des, narutoNFO); strings.Contains(nfo, "uniqueid") || len(rep.ShowIDErrors) != 0 {
		t.Errorf("a new show: %s %+v", nfo, rep.ShowIDErrors)
	}
	fresh.ShowIDMode = ShowIDTMDB
	if des, _ = Plan(fresh); !strings.Contains(nfoOf(des, narutoNFO), ">46260<") {
		t.Error("a new show in mode tmdb has no ID")
	}
}

func TestTMDBLayoutProblem(t *testing.T) {
	// A franchise of TMDB series 10 with TMDB seasons 1 and 2.
	member := func(aid int, series string, season int, placed bool) *Anime {
		return &Anime{AID: aid, TMDBSeries: series, TMDBSeason: season, TMDBPlaced: placed, TMDBSeasons: []int{1, 2}}
	}
	s1, s2 := member(1, "10", 1, true), member(2, "10", 2, true)
	film := member(3, "", 0, false)           // a film TMDB files as a movie
	filmInSeries := member(4, "10", 0, false) // in season 0 of the series only
	splitA := member(5, "10", 0, true)        // half of TMDB's season 1
	otherSeries := member(6, "20", 1, true)   // a sequel TMDB files as its own series
	longShow := member(7, "10", 0, true)      // over several TMDB seasons
	for _, tc := range []struct {
		name    string
		members []*Anime
		seasons []int
		ok      bool
		has     string
	}{
		{"seasons as TMDB's", []*Anime{s1, s2}, []int{1, 2}, true, ""},
		{"a season TMDB does not have yet", []*Anime{s1, s2, film}, []int{1, 2, 3}, true, ""},
		{"a film where TMDB has a season of that number", []*Anime{s1, film, s2}, []int{1, 2, 3}, false, "TMDB's season 2 is not season 2"},
		{"season 0 only, a number TMDB lacks", []*Anime{s1, s2, filmInSeries}, []int{1, 2, 3}, true, ""},
		{"swapped seasons", []*Anime{s2, s1}, []int{1, 2}, false, "season 1 (AniDB anime 2) is TMDB season 2"},
		{"a split cour", []*Anime{splitA}, []int{1}, false, "as one season of its own"},
		{"one anime over several seasons", []*Anime{longShow}, []int{1}, false, "as one season of its own"},
		{"another TMDB series at a season TMDB has", []*Anime{s1, otherSeries}, []int{1, 2}, false, "TMDB's season 2"},
		{"no TMDB series", []*Anime{film}, []int{1}, false, "no TMDB series"},
		{"counts differ", []*Anime{s1, s2}, []int{1}, false, "not known"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := TMDBLayoutProblem(tc.members, tc.seasons)
			if (got == "") != tc.ok || !strings.Contains(got, tc.has) {
				t.Fatalf("TMDBLayoutProblem = %q, want ok=%v containing %q", got, tc.ok, tc.has)
			}
		})
	}
}
