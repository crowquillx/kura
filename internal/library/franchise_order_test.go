package library

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

func TestReleaseDate(t *testing.T) {
	withEps := func(m *Meta, dates ...string) *Meta {
		for i, d := range dates {
			m.Episodes[EpisodeKey{domain.KindRegular, i + 1}] = EpisodeMeta{AirDate: d}
		}
		return m
	}
	src := func(m *Meta, s string) *Meta { m.Sources = map[string]string{"start_date": s}; return m }
	for _, c := range []struct {
		name       string
		a          Anime
		date, from string
	}{
		{"a full merged date wins", Anime{Year: 2001, Meta: src(withEps(meta("X", "2002-10-03"), "2002-10-10"), "anilist")}, "2002-10-03", "anilist"},
		{"a year is refined by the first episode", Anime{Meta: src(withEps(meta("X", "2019"), "2019-04-06", "2019-04-13"), "anidb")}, "2019-04-06", "first_episode"},
		{"a month is refined by the earliest episode", Anime{Meta: withEps(meta("X", "2019-04"), "2019-04-13", "2019-04-06")}, "2019-04-06", "first_episode"},
		{"an episode outside the period does not refine", Anime{Meta: src(withEps(meta("X", "2019-04"), "2018-12-30"), "ani.zip")}, "2019-04", "ani.zip"},
		{"no start date: the first episode", Anime{Year: 2010, Meta: withEps(meta("X", ""), "2011-01-02")}, "2011-01-02", "first_episode"},
		{"a film: its one episode", Anime{Meta: withEps(meta("X", ""), "2016-08-26")}, "2016-08-26", "first_episode"},
		{"no metadata: the dataset year", Anime{Year: 2007}, "2007", "dataset"},
		{"a malformed start date is ignored", Anime{Year: 2007, Meta: meta("X", "soon")}, "2007", "dataset"},
		{"nothing", Anime{}, "", ""},
	} {
		if d, from := ReleaseDate(&c.a); d != c.date || from != c.from {
			t.Errorf("%s: ReleaseDate = %q, %q; want %q, %q", c.name, d, from, c.date, c.from)
		}
	}
	// Specials do not count: a pre-air special is not the start.
	a := Anime{Meta: meta("X", "")}
	a.Meta.Episodes[EpisodeKey{"S", 1}] = EpisodeMeta{AirDate: "2001-01-01"}
	if d, _ := ReleaseDate(&a); d != "" {
		t.Errorf("a special's air date was read: %q", d)
	}
}

// TestReleaseOrderPlacesALateEarlierMember: in mode release (the default)
// a member that aired between two published ones takes its place, and the
// later season moves, its Season 00 block with it.
func TestReleaseOrderPlacesALateEarlierMember(t *testing.T) {
	all := narutoFranchise()
	in := Inputs{Now: now, Mode: ModeFranchise, Anime: all, Items: []Item{ep(1, 1, "R", 1), ep(8, 3, "R", 7), ep(9, 3, "S", 1)}}
	_, rep := Plan(in)
	in.Layout = apply(Layout{}, rep)

	in.Items = append(in.Items, ep(5, 2, "R", 500))
	des, rep := Plan(in)
	got := paths(des)
	for _, p := range []string{
		"Naruto (2002)/Season 01/Naruto - S01E001 [AniDB Anime=239] [AniDB Episode=1].mkv",
		"Naruto (2002)/Season 02/Naruto_ Shippuden - S02E500 [AniDB Anime=4880] [AniDB Episode=500].mkv",
		"Naruto (2002)/Season 03/Boruto_ Naruto Next Generations - S03E007 [AniDB Anime=12661] [AniDB Episode=7].mkv",
		"Naruto (2002)/Season 00/Boruto_ Naruto Next Generations - S00E2001 [AniDB Anime=12661] [AniDB Episode=S1].mkv",
	} {
		if _, ok := got[p]; !ok {
			t.Errorf("missing %q in %v", p, got)
		}
	}
	if len(rep.NewSeasons) != 1 || rep.NewSeasons[0].AID != 4880 || rep.NewSeasons[0].Season != 2 {
		t.Errorf("new seasons: %+v", rep.NewSeasons)
	}
	want := []ShowReorder{{ShowID: 1, Show: "Naruto (2002)", Moves: []SeasonMove{{AnimeID: 3, AID: 12661, Title: "Boruto_ Naruto Next Generations", From: 2, To: 3}}}}
	if !reflect.DeepEqual(rep.Reordered, want) {
		t.Errorf("reordered: %+v", rep.Reordered)
	}
	if len(rep.OutOfOrder) != 0 || len(rep.OrderHeld) != 0 {
		t.Errorf("out of order %+v, held %+v", rep.OutOfOrder, rep.OrderHeld)
	}
	// Once stored, the next plan changes nothing.
	in.Layout = apply(in.Layout, rep)
	des2, rep2 := Plan(in)
	if len(rep2.Reordered)+len(rep2.NewSeasons)+len(rep2.OutOfOrder) != 0 || !reflect.DeepEqual(des, des2) {
		t.Errorf("second plan: %+v", rep2)
	}
}

// TestReleaseOrderFollowsDatesThatArriveLater: a show published before any
// metadata is in AniDB ID order; the dates put it into release order.
func TestReleaseOrderFollowsDatesThatArriveLater(t *testing.T) {
	all := []Anime{
		{ID: 1, AID: 100, Title: "Sequel", Group: 1, Last: map[domain.EpKind]int{"R": 12}},
		{ID: 2, AID: 200, Title: "First", Group: 1, Last: map[domain.EpKind]int{"R": 12}},
		{ID: 3, AID: 300, Title: "Film", Group: 1, Last: map[domain.EpKind]int{"R": 1}},
	}
	items := []Item{ep(1, 1, "R", 1), ep(2, 2, "R", 1), ep(3, 3, "R", 1)}
	in := Inputs{Now: now, Mode: ModeFranchise, Anime: all, Items: items}
	_, rep := Plan(in)
	in.Layout = apply(Layout{}, rep)
	if n := seasonOf3(in.Layout); n != [3]int{1, 2, 3} {
		t.Fatalf("first layout: %v", n)
	}
	// Dates arrive: First aired in 2010, the film (by its one episode) in
	// 2012, the sequel in 2014.
	all[0].Meta = meta("Sequel", "2014-01-05")
	all[1].Meta = meta("First", "2010")
	all[1].Meta.Episodes[EpisodeKey{"R", 1}] = EpisodeMeta{AirDate: "2010-04-02"}
	all[2].Meta = meta("Film", "")
	all[2].Meta.Episodes[EpisodeKey{"R", 1}] = EpisodeMeta{AirDate: "2012-07-14"}
	des, rep := Plan(in)
	if len(rep.Reordered) != 1 || len(rep.Reordered[0].Moves) != 3 {
		t.Fatalf("reordered: %+v", rep.Reordered)
	}
	in.Layout = apply(in.Layout, rep)
	if n := seasonOf3(in.Layout); n != [3]int{3, 1, 2} {
		t.Errorf("after the dates: %v", n)
	}
	// The show folder and the file-name titles stay as stored.
	for p := range paths(des) {
		if !strings.HasPrefix(p, "Sequel/") {
			t.Errorf("show folder changed: %q", p)
		}
	}
	if _, ok := paths(des)["Sequel/Season 01/First - S01E01 [AniDB Anime=200] [AniDB Episode=1].mkv"]; !ok {
		t.Errorf("links: %v", paths(des))
	}
	if len(rep.TitleChanges) == 0 {
		t.Errorf("the show's derived name changed and should be reported: %+v", rep.TitleChanges)
	}
}

func seasonOf3(l Layout) (out [3]int) {
	for _, s := range l.Seasons {
		out[s.AnimeID-1] = s.Season
	}
	return out
}

// TestReleaseOrderLeavesManualFrozenAndUnhealthyShowsAlone covers the three
// cases in which a plan does not renumber a show that is out of order.
func TestReleaseOrderLeavesManualFrozenAndUnhealthyShowsAlone(t *testing.T) {
	all := narutoFranchise()
	stored := func(order string) Layout {
		return Layout{Shows: []StoredShow{{ID: 1, Folder: "Naruto (2002)", Title: "Naruto", Year: 2002, SeasonOrder: order}},
			Seasons: []StoredSeason{{AnimeID: 3, ShowID: 1, Season: 1, Title: "Boruto"}, {AnimeID: 1, ShowID: 1, Season: 2, Title: "Naruto"}}}
	}
	items := []Item{ep(1, 1, "R", 1), ep(8, 3, "R", 7)}
	for _, c := range []struct {
		name       string
		in         Inputs
		outOfOrder int
		held       bool
	}{
		{"manual", Inputs{Layout: stored(SeasonOrderManual)}, 0, false},
		{"frozen presentation", Inputs{Layout: stored(""), SeasonOrder: SeasonOrderFrozen}, 2, false},
		{"unhealthy mount", Inputs{Layout: stored(SeasonOrderRelease), TargetHealthy: func(target string) bool { return !strings.HasSuffix(target, "a8.mkv") }}, 2, true},
	} {
		in := c.in
		in.Now, in.Mode, in.Anime, in.Items = now, ModeFranchise, all, items
		des, rep := Plan(in)
		if len(rep.Reordered) != 0 || len(rep.OutOfOrder) != c.outOfOrder || (len(rep.OrderHeld) == 1) != c.held {
			t.Errorf("%s: reordered %+v, out of order %+v, held %+v", c.name, rep.Reordered, rep.OutOfOrder, rep.OrderHeld)
		}
		if _, ok := paths(des)["Naruto (2002)/Season 01/Boruto - S01E007 [AniDB Anime=12661] [AniDB Episode=7].mkv"]; !ok {
			t.Errorf("%s: a link moved: %v", c.name, paths(des))
		}
	}
	// A mount marked unavailable on the item holds the show as well.
	in := Inputs{Now: now, Mode: ModeFranchise, Anime: all, Layout: stored(""), Items: []Item{ep(1, 1, "R", 1), ep(8, 3, "R", 7)}}
	in.Items[1].State = "mount_unavailable"
	if _, rep := Plan(in); len(rep.Reordered) != 0 || len(rep.OrderHeld) != 1 {
		t.Errorf("mount_unavailable: %+v %+v", rep.Reordered, rep.OrderHeld)
	}
	// Healthy: the show is put in order.
	in.Items[1].State = "available"
	if _, rep := Plan(in); len(rep.Reordered) != 1 || len(rep.OutOfOrder) != 0 {
		t.Errorf("healthy: %+v %+v", rep.Reordered, rep.OutOfOrder)
	}
}

// TestReleaseOrderKeepsAGoneAnimeLast: a stored season whose anime no
// longer exists gets a number after the others.
func TestReleaseOrderKeepsAGoneAnimeLast(t *testing.T) {
	all := narutoFranchise()
	in := Inputs{Now: now, Mode: ModeFranchise, Anime: all, Items: []Item{ep(1, 1, "R", 1), ep(5, 2, "R", 500)},
		Layout: Layout{Shows: []StoredShow{{ID: 1, Folder: "Naruto (2002)", Title: "Naruto", Year: 2002}},
			Seasons: []StoredSeason{{AnimeID: 2, ShowID: 1, Season: 1, Title: "Shippuden"}, {AnimeID: 99, ShowID: 1, Season: 2, Title: "Gone"}, {AnimeID: 1, ShowID: 1, Season: 3, Title: "Naruto"}}}}
	_, rep := Plan(in)
	l := apply(in.Layout, rep)
	got := map[int64]int{}
	for _, s := range l.Seasons {
		got[s.AnimeID] = s.Season
	}
	if !reflect.DeepEqual(got, map[int64]int{1: 1, 2: 2, 99: 3}) {
		t.Errorf("seasons: %v (%+v)", got, rep.Reordered)
	}
}

// TestNFODatesForSilosSorts: Silo sorts shows by <year> (derived from
// <premiered> when absent) and by a full <premiered> date, and reads a
// season's <premiered>. Every NFO takes them from ReleaseDate, so an
// episode's air date fills in for a start date that is only a year, and a
// show stored without a year still gets one.
func TestNFODatesForSilosSorts(t *testing.T) {
	yearOnly := Anime{ID: 1, AID: 1, Title: "Year Only", Meta: meta("Year Only", "2019")}
	yearOnly.Meta.Episodes[EpisodeKey{"R", 1}] = EpisodeMeta{AirDate: "2019-04-06"}
	film := Anime{ID: 2, AID: 2, Title: "Film", Meta: meta("Film", "")}
	film.Meta.Episodes[EpisodeKey{"R", 1}] = EpisodeMeta{AirDate: "2021-08-13"}
	bare := Anime{ID: 3, AID: 3, Title: "Bare", Year: 2015}

	has := func(what string, doc []byte, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(string(doc), w) {
				t.Errorf("%s lacks %s:\n%s", what, w, doc)
			}
		}
	}
	lacks := func(what string, doc []byte, el string) {
		t.Helper()
		if strings.Contains(string(doc), el) {
			t.Errorf("%s has %s:\n%s", what, el, doc)
		}
	}
	// A franchise show stored without a year.
	nfo := FranchiseNFO("Year Only", 0, []*Anime{&film, &yearOnly, &bare}, now)
	has("tvshow.nfo", nfo, "<year>2015</year>", "<premiered>2019-04-06</premiered>")
	// A stored year is kept.
	has("tvshow.nfo with a stored year", FranchiseNFO("Year Only", 2018, []*Anime{&yearOnly}, now), "<year>2018</year>")
	has("season.nfo", MemberSeasonNFO(2, &yearOnly), "<premiered>2019-04-06</premiered>")
	has("season.nfo of a film", MemberSeasonNFO(3, &film), "<premiered>2021-08-13</premiered>")
	lacks("season.nfo with only a year", MemberSeasonNFO(1, &bare), "<premiered>")
	// Mode anidb.
	has("anidb tvshow.nfo", tvShowNFO(yearOnly, now), "<year>2019</year>", "<premiered>2019-04-06</premiered>")
	has("anidb tvshow.nfo of a film", tvShowNFO(film, now), "<year>2021</year>", "<premiered>2021-08-13</premiered>")
	has("anidb season.nfo", SeasonNFO(1, &film), "<premiered>2021-08-13</premiered>")
	lacks("anidb season 2", SeasonNFO(2, &film), "<premiered>")
	lacks("specials", SeasonNFO(0, nil), "<premiered>")
}
