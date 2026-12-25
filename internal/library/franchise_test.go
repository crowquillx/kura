package library

import (
	"bytes"
	"encoding/xml"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/publish"
)

func TestCleanSegmentAndRootSegment(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Frieren: Beyond Journey's End", "Frieren_ Beyond Journey's End"},
		{".hack//Sign", "hack__Sign"},
		{`A/B\C:D*E?F"G<H>I|J`, "A_B_C_D_E_F_G_H_I_J"},
		{"  Trailing dots...  ", "Trailing dots"},
		{"Tab\there", "Tab_here"},
		{"進撃の巨人", "進撃の巨人"},
		{" . ", "Unknown"},
	} {
		if got := CleanSegment(c.in); got != c.want {
			t.Errorf("CleanSegment(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, c := range []struct {
		title string
		year  int
		want  string
	}{
		{"Naruto", 2002, "Naruto (2002)"},
		{"Black Clover (2017)", 2017, "Black Clover (2017)"}, // the year is not doubled
		{"Demon Slayer (2026)", 2019, "Demon Slayer (2026) (2019)"},
		{"No Year", 0, "No Year"},
		{"Frieren: Beyond Journey's End", 2023, "Frieren_ Beyond Journey's End (2023)"},
	} {
		if got := RootSegment(c.title, c.year); got != c.want {
			t.Errorf("RootSegment(%q, %d) = %q, want %q", c.title, c.year, got, c.want)
		}
	}
	long := strings.Repeat("長", 200) // 600 bytes
	if got := RootSegment(long, 2020); len(got) > MaxNameBytes || !strings.HasSuffix(got, " (2020)") || !strings.HasPrefix(got, "長") {
		t.Errorf("long root segment: %d bytes, %q", len(got), got[len(got)-12:])
	}
}

func TestFileTitleDropsSplitPartTokens(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Mushoku Tensei Part 2", "Mushoku Tensei"},
		{"Attack on Titan Season 2", "Attack on Titan Season 2"},
		{"Bakemonogatari", "Bakemonogatari"},
		{"Kizumonogatari Part 1: Tekketsu", "Kizumonogatari Tekketsu"}, // cleaned first, so "Part 1_" is a token
		{"Partner", "Partner"},                                         // not a token
		{"Part 2", "Part 2"},                                           // never emptied
	} {
		if got := FileTitle(c.in); got != c.want {
			t.Errorf("FileTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSeasonZeroNumber(t *testing.T) {
	for _, c := range []struct {
		season int
		kind   domain.EpKind
		n      int
		want   int
		ok     bool
	}{
		{1, "S", 1, 1, true},       // S00E01: special 1 of the first member
		{2, "S", 1, 1001, true},    // the second member's block
		{1, "C", 1, 401, true},     // credits
		{2, "C", 1, 1401, true},    //
		{1, "T", 3, 603, true},     // trailers
		{1, "P", 2, 802, true},     // parodies
		{10, "O", 2, 9902, true},   // S00E9902: "other" 2 of the tenth member
		{100, "S", 5, 99005, true}, // the last block; five digits
		{101, "S", 1, 0, false},    // no block left
		{1, "S", 400, 0, false},    // would be credit 0's number
		{1, "C", 200, 0, false},    // would run into the trailers
		{1, "O", 100, 0, false},    // would run into the next member
		{1, "R", 1, 0, false},      // regular episodes are not in Season 00
		{0, "S", 1, 0, false},
	} {
		got, ok := SeasonZeroNumber(c.season, c.kind, c.n)
		if got != c.want || ok != c.ok {
			t.Errorf("SeasonZeroNumber(%d, %s, %d) = %d, %v; want %d, %v", c.season, c.kind, c.n, got, ok, c.want, c.ok)
		}
	}
	// No two episodes of a show share a number.
	seen := map[int]string{}
	for season := 1; season <= 3; season++ {
		for kind, max := range map[domain.EpKind]int{"S": 399, "C": 199, "T": 199, "P": 99, "O": 99} {
			for n := 1; n <= max; n++ {
				v, ok := SeasonZeroNumber(season, kind, n)
				if !ok {
					t.Fatalf("no number for season %d %s%d", season, kind, n)
				}
				id := strings.Join([]string{string(kind), string(rune('0' + season)), string(rune(n))}, ":")
				if other, dup := seen[v]; dup {
					t.Fatalf("number %d used by %q and %q", v, other, id)
				}
				seen[v] = id
			}
		}
	}
}

// siloLabeled is Silo's labeledEpisodeRe (internal/naming/episode.go).
var siloLabeled = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])s(?:eason)?[ ._-]*(\d{1,4})[ ._-]*(?:e(?:p(?:isode)?)?[ ._-]*|x[ ._-]*e?[ ._-]*)(\d+)`)

func meta(title, start string) *Meta {
	return &Meta{Title: title, StartDate: start, Episodes: map[EpisodeKey]EpisodeMeta{}}
}

func narutoFranchise() []Anime {
	return []Anime{
		{ID: 1, AID: 239, Title: "Naruto", Year: 2002, Group: 239, Last: map[domain.EpKind]int{"R": 220}, Meta: meta("Naruto", "2002-10-03")},
		{ID: 2, AID: 4880, Title: "Naruto Shippuuden", Year: 2007, Group: 239, Last: map[domain.EpKind]int{"R": 500}, Meta: meta("Naruto: Shippuden", "2007-02-15")},
		{ID: 3, AID: 12661, Title: "Boruto: Naruto Next Generations", Year: 2017, Group: 239, Last: map[domain.EpKind]int{"R": 293}, Meta: meta("Boruto: Naruto Next Generations", "2017-04-05")},
		{ID: 4, AID: 144, Title: "Inuyasha", Year: 2000, Last: map[domain.EpKind]int{"R": 167}, Meta: meta("InuYasha", "2000-10-16")},
	}
}

func ep(asset, anime int64, kind domain.EpKind, n int) Item {
	return Item{AssetID: asset, AnimeID: anime, Kind: kind, Number: n, Target: "/media/remote/a" + string(rune('0'+asset%10)) + ".mkv", State: "available", Size: 100}
}

// apply stores what a plan assigned, as StoreLayout does in SQL.
func apply(l Layout, rep Report) Layout {
	ids := map[int]int64{}
	next := int64(len(l.Shows) + 1)
	for _, s := range rep.NewShows {
		ids[s.Ref] = next
		l.Shows = append(l.Shows, StoredShow{ID: next, Folder: s.Folder, Title: s.Title, Year: s.Year})
		next++
	}
	for _, ro := range rep.Reordered {
		for _, m := range ro.Moves {
			for i := range l.Seasons {
				if l.Seasons[i].AnimeID == m.AnimeID {
					l.Seasons[i].Season = m.To
				}
			}
		}
	}
	for _, s := range rep.NewSeasons {
		show := s.ShowID
		if show == 0 {
			show = ids[s.ShowRef]
		}
		l.Seasons = append(l.Seasons, StoredSeason{AnimeID: s.AnimeID, ShowID: show, Season: s.Season, Title: s.Title})
	}
	return l
}

func TestFranchiseLayout(t *testing.T) {
	in := Inputs{Now: now, Mode: ModeFranchise, Anime: narutoFranchise(), Items: []Item{
		ep(1, 1, "R", 1), ep(2, 1, "R", 220), ep(3, 1, "S", 1), ep(4, 1, "C", 2),
		ep(5, 2, "R", 500), ep(6, 2, "S", 3), ep(7, 2, "O", 1),
		ep(8, 3, "R", 7), {AssetID: 9, AnimeID: 3, Kind: "R", Number: 8, Target: "/media/remote/double.mkv", State: "available"},
		{AssetID: 9, AnimeID: 3, Kind: "R", Number: 9, Target: "/media/remote/double.mkv", State: "available"},
		ep(10, 4, "R", 1),
		ep(11, 1, "S", 400), // does not fit the specials range
	}}
	des, rep := Plan(in)
	got := map[string]bool{}
	for _, l := range des.Links {
		got[l.RelPath] = true
	}
	want := []string{
		"Naruto (2002)/Season 01/Naruto - S01E001 [AniDB Anime=239] [AniDB Episode=1].mkv",
		"Naruto (2002)/Season 01/Naruto - S01E220 [AniDB Anime=239] [AniDB Episode=220].mkv",
		"Naruto (2002)/Season 00/Naruto - S00E01 [AniDB Anime=239] [AniDB Episode=S1].mkv",
		"Naruto (2002)/Season 00/Naruto - S00E402 [AniDB Anime=239] [AniDB Episode=C2].mkv",
		// ":" becomes "_" in the member's own title.
		"Naruto (2002)/Season 02/Naruto_ Shippuden - S02E500 [AniDB Anime=4880] [AniDB Episode=500].mkv",
		"Naruto (2002)/Season 00/Naruto_ Shippuden - S00E1003 [AniDB Anime=4880] [AniDB Episode=S3].mkv",
		"Naruto (2002)/Season 00/Naruto_ Shippuden - S00E1901 [AniDB Anime=4880] [AniDB Episode=O1].mkv",
		"Naruto (2002)/Season 03/Boruto_ Naruto Next Generations - S03E007 [AniDB Anime=12661] [AniDB Episode=7].mkv",
		"Naruto (2002)/Season 03/Boruto_ Naruto Next Generations - S03E008-E009 [AniDB Anime=12661] [AniDB Episode=8-9].mkv",
		"InuYasha (2000)/Season 01/InuYasha - S01E001 [AniDB Anime=144] [AniDB Episode=1].mkv",
	}
	if len(got) != len(want) {
		t.Errorf("%d links, want %d: %v", len(got), len(want), got)
	}
	for _, p := range want {
		if !got[p] {
			t.Errorf("missing link %q", p)
		}
	}
	if rep.Shows != 2 || len(rep.NewShows) != 2 || len(rep.NewSeasons) != 4 || len(rep.OutOfOrder) != 0 || rep.UnpublishedKinds["S"] != 1 {
		t.Errorf("report: %+v", rep)
	}
	// Keys are the ones mode "anidb" uses: a conversion moves links.
	for _, l := range des.Links {
		if !strings.HasPrefix(l.Key, "ep:") {
			t.Errorf("key %q", l.Key)
		}
		// Every name parses with the pattern Silo applies, and no component
		// is longer than a file system allows.
		if !siloLabeled.MatchString(l.RelPath) {
			t.Errorf("%q does not carry an SxxEyy token", l.RelPath)
		}
		for _, c := range strings.Split(l.RelPath, "/") {
			if len(c) > MaxNameBytes {
				t.Errorf("component of %d bytes", len(c))
			}
		}
	}
	// A second plan over the stored layout assigns nothing.
	in.Layout = apply(Layout{}, rep)
	des2, rep2 := Plan(in)
	if len(rep2.NewShows)+len(rep2.NewSeasons) != 0 || !reflect.DeepEqual(des, des2) {
		t.Errorf("second plan assigned %+v %+v or changed the tree", rep2.NewShows, rep2.NewSeasons)
	}
}

// TestSeasonNumbersAreStable is the frozen season order of ADR 0015, which
// a presentation still has with season_order = frozen.
func TestSeasonNumbersAreStable(t *testing.T) {
	all := narutoFranchise()
	// First publish: Naruto and Boruto only.
	in := Inputs{Now: now, Mode: ModeFranchise, SeasonOrder: SeasonOrderFrozen, Anime: all, Items: []Item{ep(1, 1, "R", 1), ep(8, 3, "R", 7), ep(9, 3, "S", 1)}}
	des, rep := Plan(in)
	layout := apply(Layout{}, rep)
	first := paths(des)
	if _, ok := first["Naruto (2002)/Season 02/Boruto_ Naruto Next Generations - S02E007 [AniDB Anime=12661] [AniDB Episode=7].mkv"]; !ok {
		t.Fatalf("first plan: %v", first)
	}
	// Shippuuden, which aired between the two, arrives later. Taking its
	// place would renumber Boruto, so it is appended and reported.
	in.Layout = layout
	in.Items = append(in.Items, ep(5, 2, "R", 500))
	des, rep = Plan(in)
	second := paths(des)
	for p, target := range first {
		if second[p] != target {
			t.Errorf("published link moved: %q", p)
		}
	}
	if _, ok := second["Naruto (2002)/Season 03/Naruto_ Shippuden - S03E500 [AniDB Anime=4880] [AniDB Episode=500].mkv"]; !ok {
		t.Errorf("the late member was not appended: %v", second)
	}
	if len(rep.NewSeasons) != 1 || rep.NewSeasons[0].Season != 3 || rep.NewSeasons[0].ShowID != 1 {
		t.Errorf("new seasons: %+v", rep.NewSeasons)
	}
	if len(rep.OutOfOrder) != 3 {
		t.Fatalf("out of order: %+v", rep.OutOfOrder)
	}
	for _, o := range rep.OutOfOrder {
		if o.ShowID != 1 || (o.AID == 4880 && (o.Season != 3 || o.Position != 2)) || (o.AID == 12661 && (o.Season != 2 || o.Position != 3)) {
			t.Errorf("out-of-order entry: %+v", o)
		}
	}
	layout = apply(layout, rep)

	// The explicit renumber: seasons follow the order of first airing, and
	// the Season 00 numbers follow their member.
	numbers := Renumber([]*Anime{&all[0], &all[1], &all[2]})
	if numbers[1] != 1 || numbers[2] != 2 || numbers[3] != 3 {
		t.Fatalf("renumber: %v", numbers)
	}
	for i := range layout.Seasons {
		layout.Seasons[i].Season = numbers[layout.Seasons[i].AnimeID]
	}
	in.Layout = layout
	des, rep = Plan(in)
	third := paths(des)
	for _, p := range []string{
		"Naruto (2002)/Season 02/Naruto_ Shippuden - S02E500 [AniDB Anime=4880] [AniDB Episode=500].mkv",
		"Naruto (2002)/Season 03/Boruto_ Naruto Next Generations - S03E007 [AniDB Anime=12661] [AniDB Episode=7].mkv",
		"Naruto (2002)/Season 00/Boruto_ Naruto Next Generations - S00E2001 [AniDB Anime=12661] [AniDB Episode=S1].mkv",
	} {
		if _, ok := third[p]; !ok {
			t.Errorf("after renumber, missing %q in %v", p, third)
		}
	}
	if len(rep.OutOfOrder) != 0 || len(rep.NewSeasons) != 0 {
		t.Errorf("after renumber: %+v", rep)
	}
}

func TestLateMemberTakesItsPlaceWhenThatRenumbersNothing(t *testing.T) {
	all := narutoFranchise()
	// Stored: Naruto is season 1, Boruto season 3 (a person left room).
	layout := Layout{Shows: []StoredShow{{ID: 1, Folder: "Naruto (2002)", Title: "Naruto", Year: 2002}},
		Seasons: []StoredSeason{{AnimeID: 1, ShowID: 1, Season: 1, Title: "Naruto"}, {AnimeID: 3, ShowID: 1, Season: 3, Title: "Boruto"}}}
	in := Inputs{Now: now, Mode: ModeFranchise, SeasonOrder: SeasonOrderFrozen, Anime: all, Layout: layout, Items: []Item{ep(1, 1, "R", 1), ep(8, 3, "R", 7), ep(5, 2, "R", 500)}}
	_, rep := Plan(in)
	if len(rep.NewSeasons) != 1 || rep.NewSeasons[0].Season != 2 || len(rep.OutOfOrder) != 0 {
		t.Errorf("report: new %+v, out of order %+v", rep.NewSeasons, rep.OutOfOrder)
	}
	// A member earlier than everything stored cannot take season 1.
	layout.Seasons = []StoredSeason{{AnimeID: 2, ShowID: 1, Season: 1, Title: "Shippuden"}}
	in.Layout, in.Items = layout, []Item{ep(1, 1, "R", 1), ep(5, 2, "R", 500)}
	_, rep = Plan(in)
	if len(rep.NewSeasons) != 1 || rep.NewSeasons[0].Season != 2 || len(rep.OutOfOrder) != 2 {
		t.Errorf("earlier member: new %+v, out of order %+v", rep.NewSeasons, rep.OutOfOrder)
	}
}

func TestFrozenNamesAndTitleChanges(t *testing.T) {
	all := narutoFranchise()
	// Published before any metadata: romanised titles.
	layout := Layout{Shows: []StoredShow{{ID: 1, Folder: "Naruto (2002)", Title: "Naruto", Year: 2002}},
		Seasons: []StoredSeason{{AnimeID: 1, ShowID: 1, Season: 1, Title: "Naruto"}, {AnimeID: 2, ShowID: 1, Season: 2, Title: "Naruto Shippuuden"}}}
	in := Inputs{Now: now, Mode: ModeFranchise, Anime: all, Layout: layout, Items: []Item{ep(1, 1, "R", 1), ep(5, 2, "R", 500)}}
	des, rep := Plan(in)
	if _, ok := paths(des)["Naruto (2002)/Season 02/Naruto Shippuuden - S02E500 [AniDB Anime=4880] [AniDB Episode=500].mkv"]; !ok {
		t.Errorf("the stored title was not kept: %v", paths(des))
	}
	if len(rep.TitleChanges) != 1 || rep.TitleChanges[0].What != "season" || rep.TitleChanges[0].Stored != "Naruto Shippuuden" || rep.TitleChanges[0].Current != "Naruto_ Shippuden" {
		t.Errorf("title changes: %+v", rep.TitleChanges)
	}
	// The season's own title, in season.nfo, follows the metadata.
	for _, f := range des.Files {
		if f.RelPath == "Naruto (2002)/Season 02/season.nfo" && !strings.Contains(string(f.Content), "<title>Naruto: Shippuden</title>") {
			t.Errorf("season.nfo: %s", f.Content)
		}
	}
}

func TestGroupsAndProvisionalInFranchiseMode(t *testing.T) {
	in := Inputs{Now: now, Mode: ModeFranchise, Anime: []Anime{
		{ID: 1, AID: 10, Title: "Same Name", Year: 2001, Group: -10},
		{ID: 2, AID: 20, Title: "Same Name", Year: 2001},
		{ID: 3, Title: "By Hand"},
		{ID: 4, AID: 40, Title: "No Date"},
	}, Items: []Item{ep(1, 1, "R", 1), ep(2, 2, "R", 1), ep(3, 3, "R", 1), ep(4, 4, "R", 1)}}
	des, rep := Plan(in)
	got := paths(des)
	for _, p := range []string{
		"Same Name (2001)/Season 01/Same Name - S01E01 [AniDB Anime=10] [AniDB Episode=1].mkv",
		// Two shows with one name and year: the later one carries its ID.
		"Same Name (2001) [anidb-20]/Season 01/Same Name - S01E01 [AniDB Anime=20] [AniDB Episode=1].mkv",
		// A provisional anime has no AniDB identity to state.
		"By Hand/Season 01/By Hand - S01E01.mkv",
		"No Date/Season 01/No Date - S01E01 [AniDB Anime=40] [AniDB Episode=1].mkv",
	} {
		if _, ok := got[p]; !ok {
			t.Errorf("missing %q in %v", p, got)
		}
	}
	if rep.Shows != 4 || rep.ProvisionalShows != 1 {
		t.Errorf("report: %+v", rep)
	}
}

func TestFranchiseSidecars(t *testing.T) {
	all := narutoFranchise()
	jpg := Image{Data: []byte{0xFF, 0xD8, 0xFF, 1}, Ext: "jpg"}
	all[0].OriginalTitle = "ナルト"
	all[0].Meta = &Meta{Title: "Naruto", OriginalTitle: "NARUTO -ナルト-", Plot: "A boy & a fox.", StartDate: "2002-10-03", EndDate: "2007-02-08", Status: "Ended",
		Genres: []string{"Action", "Adventure"}, Studios: []string{"Studio Pierrot"}, Rating: 7.9, RatingSource: "anilist",
		Poster: jpg.Data, PosterExt: "jpg", Fanart: jpg, Banner: Image{Data: []byte("\x89PNG\r\n\x1a\n"), Ext: "png"},
		Episodes: map[EpisodeKey]EpisodeMeta{
			{"R", 1}: {EID: 5, Title: "Enter: Naruto Uzumaki!", AirDate: "2002-10-03", Plot: "First.", Runtime: 23, Thumb: jpg},
			{"S", 1}: {Title: "Find the Crimson Four-Leaf Clover!"},
		}}
	all[1].Meta = &Meta{Title: "Naruto: Shippuden", Plot: "Later.", StartDate: "2007-02-15", Status: "Ended", Genres: []string{"Action", "Comedy"},
		Poster: []byte("\x89PNG\r\n\x1a\n"), PosterExt: "png", Episodes: map[EpisodeKey]EpisodeMeta{}}
	all[2].Meta = &Meta{Title: "Boruto", StartDate: "2017-04-05", Status: "Continuing", Episodes: map[EpisodeKey]EpisodeMeta{}}
	in := Inputs{Now: now, Mode: ModeFranchise, Anime: all, Items: []Item{ep(1, 1, "R", 1), ep(2, 1, "R", 2), ep(3, 1, "S", 1), ep(5, 2, "R", 500), ep(8, 3, "S", 2)}}
	des, _ := Plan(in)
	files := map[string]publish.Sidecar{}
	for _, f := range des.Files {
		files[f.RelPath] = f
	}
	stem := "Naruto (2002)/Season 01/Naruto - S01E001 [AniDB Anime=239] [AniDB Episode=1]"
	want := []string{
		"Naruto (2002)/tvshow.nfo", "Naruto (2002)/poster.jpg", "Naruto (2002)/fanart.jpg", "Naruto (2002)/banner.png",
		"Naruto (2002)/Season 00/season.nfo", "Naruto (2002)/Season 00/poster.jpg",
		"Naruto (2002)/Season 01/season.nfo", "Naruto (2002)/Season 01/poster.jpg",
		"Naruto (2002)/Season 02/season.nfo", "Naruto (2002)/Season 02/poster.png",
		stem + ".nfo", stem + "-thumb.jpg",
		"Naruto (2002)/Season 00/Naruto - S00E01 [AniDB Anime=239] [AniDB Episode=S1].nfo",
	}
	if len(files) != len(want) {
		names := []string{}
		for n := range files {
			names = append(names, n)
		}
		t.Errorf("%d sidecars, want %d: %v", len(files), len(want), names)
	}
	for _, p := range want {
		if _, ok := files[p]; !ok {
			t.Errorf("missing sidecar %q", p)
		}
	}
	// Boruto has a special only: no Season 03 folder, so no season.nfo.
	if _, ok := files["Naruto (2002)/Season 03/season.nfo"]; ok {
		t.Error("a season.nfo for a season without a folder")
	}

	var show struct {
		XMLName   xml.Name `xml:"tvshow"`
		Title     string   `xml:"title"`
		Original  string   `xml:"originaltitle"`
		Sort      string   `xml:"sorttitle"`
		Plot      string   `xml:"plot"`
		Year      int      `xml:"year"`
		Premiered string   `xml:"premiered"`
		Status    string   `xml:"status"`
		Genres    []string `xml:"genre"`
		Studios   []string `xml:"studio"`
		Ratings   []struct {
			Name  string  `xml:"name,attr"`
			Max   int     `xml:"max,attr"`
			Value float64 `xml:"value"`
		} `xml:"ratings>rating"`
		UniqueIDs []string `xml:"uniqueid"`
	}
	if err := xml.Unmarshal(files["Naruto (2002)/tvshow.nfo"].Content, &show); err != nil {
		t.Fatal(err)
	}
	if show.Title != "Naruto" || show.Original != "NARUTO -ナルト-" || show.Plot != "A boy & a fox." || show.Year != 2002 || show.Premiered != "2002-10-03" ||
		show.Status != "Continuing" || !reflect.DeepEqual(show.Genres, []string{"Action", "Adventure", "Comedy"}) || !reflect.DeepEqual(show.Studios, []string{"Studio Pierrot"}) ||
		len(show.Ratings) != 1 || show.Ratings[0].Name != "anilist" || show.Ratings[0].Max != 10 || show.Ratings[0].Value != 7.9 {
		t.Errorf("tvshow.nfo: %+v\n%s", show, files["Naruto (2002)/tvshow.nfo"].Content)
	}
	// No external ID of any kind in a franchise show.
	if len(show.UniqueIDs) != 0 || strings.Contains(string(files["Naruto (2002)/tvshow.nfo"].Content), "tvdb") {
		t.Errorf("IDs in a franchise tvshow.nfo: %s", files["Naruto (2002)/tvshow.nfo"].Content)
	}
	var season struct {
		XMLName   xml.Name `xml:"season"`
		Title     string   `xml:"title"`
		Number    int      `xml:"seasonnumber"`
		Plot      string   `xml:"plot"`
		Premiered string   `xml:"premiered"`
	}
	if err := xml.Unmarshal(files["Naruto (2002)/Season 02/season.nfo"].Content, &season); err != nil {
		t.Fatal(err)
	}
	if season.Title != "Naruto: Shippuden" || season.Number != 2 || season.Plot != "Later." || season.Premiered != "2007-02-15" {
		t.Errorf("season.nfo: %+v", season)
	}
	if !strings.Contains(string(files["Naruto (2002)/Season 00/season.nfo"].Content), "<title>Specials</title>") {
		t.Errorf("Season 00: %s", files["Naruto (2002)/Season 00/season.nfo"].Content)
	}
	var episode struct {
		XMLName xml.Name `xml:"episodedetails"`
		Title   string   `xml:"title"`
		Season  int      `xml:"season"`
		Episode int      `xml:"episode"`
		Aired   string   `xml:"aired"`
		Plot    string   `xml:"plot"`
		Runtime int      `xml:"runtime"`
	}
	if err := xml.Unmarshal(files[stem+".nfo"].Content, &episode); err != nil {
		t.Fatal(err)
	}
	if episode.Title != "Enter: Naruto Uzumaki!" || episode.Season != 1 || episode.Episode != 1 || episode.Aired != "2002-10-03" || episode.Plot != "First." || episode.Runtime != 23 {
		t.Errorf("episode .nfo: %+v", episode)
	}
	// Metadata changes sidecars only: the links are the same without it.
	for i := range in.Anime {
		in.Anime[i].Meta = meta(in.Anime[i].Meta.Title, in.Anime[i].Meta.StartDate)
	}
	bare, _ := Plan(in)
	if !reflect.DeepEqual(bare.Links, des.Links) {
		t.Error("metadata changed a link")
	}
}

func TestMergePrecedence(t *testing.T) {
	order := []string{"en", "x-jat", "ja"}
	anilist := Facts{Source: "anilist", Titles: map[string]string{"en": "Attack on Titan", "x-jat": "Shingeki no Kyojin", "ja": "進撃の巨人"},
		Plot: "AniList plot", StartDate: "2013-04-07", Status: "Ended", Genres: []string{"Action"}, Studios: []string{"WIT"}, Rating: 8.5, PosterURL: "https://img/al.jpg"}
	zip := Facts{Source: "ani.zip", Titles: map[string]string{"en": "Zip Title"}, Plot: "zip plot", PosterURL: "https://img/zip.jpg", FanartURL: "https://img/fan.jpg",
		Episodes: map[EpisodeKey]EpisodeFacts{
			{"R", 1}: {EID: 77, Titles: map[string]string{"en": "To You, in 2000 Years", "ja": "二千年後の君へ"}, AirDate: "2013-04-07", Plot: "zip ep plot", Runtime: 24, ThumbURL: "https://img/e1.jpg"},
			{"R", 2}: {Titles: map[string]string{"x-jat": "Sono Hi"}},
		}}
	dataset := Facts{Source: "dataset", Titles: map[string]string{"x-jat": "Shingeki no Kyojin"}}

	// Without AniDB: AniList for the show, ani.zip for the episodes.
	m := Merge(nil, order, anilist, zip, dataset)
	if m.Title != "Attack on Titan" || m.OriginalTitle != "進撃の巨人" || m.Plot != "AniList plot" || m.PosterURL != "https://img/al.jpg" || m.FanartURL != "https://img/fan.jpg" || m.Rating != 8.5 {
		t.Errorf("merged: %+v", m)
	}
	for field, want := range map[string]string{"title": "anilist", "plot": "anilist", "poster": "anilist", "fanart": "ani.zip", "genres": "anilist", "rating": "anilist"} {
		if m.Sources[field] != want {
			t.Errorf("source of %s = %q, want %q", field, m.Sources[field], want)
		}
	}
	e := m.Episodes[EpisodeKey{"R", 1}]
	if e.Title != "To You, in 2000 Years" || e.EID != 77 || e.AirDate != "2013-04-07" || e.Runtime != 24 || e.ThumbURL == "" || e.Sources["title"] != "ani.zip" {
		t.Errorf("episode: %+v", e)
	}
	if m.Episodes[EpisodeKey{"R", 2}].Title != "Sono Hi" {
		t.Errorf("episode 2: %+v", m.Episodes[EpisodeKey{"R", 2}])
	}
	// The language order decides inside a source: Japanese first.
	if ja := Merge(nil, []string{"ja"}, anilist, zip); ja.Title != "進撃の巨人" || ja.Episodes[EpisodeKey{"R", 1}].Title != "二千年後の君へ" {
		t.Errorf("ja first: %q %q", ja.Title, ja.Episodes[EpisodeKey{"R", 1}].Title)
	}

	// With AniDB: every field AniDB has wins; the others are filled in.
	anidb := &Meta{Title: "AniDB Title", Plot: "AniDB plot", StartDate: "2013-04-06", Episodes: map[EpisodeKey]EpisodeMeta{
		{"R", 1}: {EID: 1, Title: "AniDB ep title", AirDate: "2013-04-06"},
	}}
	m = Merge(anidb, order, anilist, zip, dataset)
	if m.Title != "AniDB Title" || m.Plot != "AniDB plot" || m.StartDate != "2013-04-06" || m.Status != "Ended" || m.PosterURL != "https://img/al.jpg" {
		t.Errorf("with AniDB: %+v", m)
	}
	if m.Sources["title"] != "anidb" || m.Sources["plot"] != "anidb" || m.Sources["status"] != "anilist" || m.Sources["poster"] != "anilist" {
		t.Errorf("sources with AniDB: %v", m.Sources)
	}
	e = m.Episodes[EpisodeKey{"R", 1}]
	if e.Title != "AniDB ep title" || e.EID != 1 || e.AirDate != "2013-04-06" || e.Plot != "zip ep plot" || e.Sources["title"] != "anidb" || e.Sources["plot"] != "ani.zip" {
		t.Errorf("episode with AniDB: %+v", e)
	}
	if anidb.Plot != "AniDB plot" || len(anidb.Episodes) != 1 || anidb.Episodes[EpisodeKey{"R", 1}].Plot != "" {
		t.Error("Merge changed its base")
	}

	// Only the dataset title: that is what is left.
	if m := Merge(nil, order, dataset); m.Title != "Shingeki no Kyojin" || m.Sources["title"] != "dataset" {
		t.Errorf("dataset only: %+v", m)
	}
	if Merge(nil, order) != nil {
		t.Error("no source should give no metadata")
	}
}

func TestStripHTML(t *testing.T) {
	in := "Several hundred years ago,<br><br>humans were <i>nearly</i> exterminated by &quot;Titans&quot;. Tom &amp; Jerry.<br>\n<br>\n(Source: Kodansha USA)"
	want := "Several hundred years ago,\n\nhumans were nearly exterminated by \"Titans\". Tom & Jerry."
	if got := StripHTML(in); got != want {
		t.Errorf("StripHTML = %q, want %q", got, want)
	}
	if got := StripHTML("a < b and c > d"); got != "a < b and c > d" {
		t.Errorf("a comparison was taken for a tag: %q", got)
	}
	for in, want := range map[string]string{
		"The town has one power source: a girl who never sleeps.": "The town has one power source: a girl who never sleeps.",
		"She guards the last resource: water.":                    "She guards the last resource: water.",
		"He finds it (source: a diary) and leaves (again)":        "He finds it (source: a diary) and leaves (again)",
		"A girl never sleeps. (Source: Crunchyroll)":              "A girl never sleeps.",
		"A girl never sleeps.\n\nSource: ANN":                     "A girl never sleeps.",
		"A girl never sleeps.<br>[Written by: Someone (JP)]":      "A girl never sleeps.",
	} {
		if got := StripHTML(in); got != want {
			t.Errorf("StripHTML(%q) = %q, want %q", in, got, want)
		}
	}
}

// A TMDB season poster stands in for an anime's own poster in its season
// folder, and TMDB's specials poster for the first member's in Season 00.
// In mode anidb a season folder gets a poster only from TMDB.
func TestSeasonPostersFromTMDB(t *testing.T) {
	jpg := Image{Data: []byte{0xFF, 0xD8, 0xFF, 1}, Ext: "jpg"}
	season := Image{Data: []byte{0xFF, 0xD8, 0xFF, 2}, Ext: "jpg"}
	specials := Image{Data: []byte("\x89PNG\r\n\x1a\nspecials"), Ext: "png"}
	own := []byte("\x89PNG\r\n\x1a\nshippuden")
	setup := func() []Anime {
		all := narutoFranchise()
		all[0].Meta = &Meta{Title: "Naruto", StartDate: "2002-10-03", Poster: jpg.Data, PosterExt: "jpg", SeasonPoster: season, SpecialsPoster: specials,
			Episodes: map[EpisodeKey]EpisodeMeta{}}
		all[1].Meta = &Meta{Title: "Naruto: Shippuden", StartDate: "2007-02-15", Poster: own, PosterExt: "png", Episodes: map[EpisodeKey]EpisodeMeta{}}
		return all
	}
	items := []Item{ep(1, 1, "R", 1), ep(3, 1, "S", 1), ep(5, 2, "R", 500)}
	plan := func(mode string) map[string][]byte {
		des, _ := Plan(Inputs{Now: now, Mode: mode, Anime: setup(), Items: items})
		out := map[string][]byte{}
		for _, f := range des.Files {
			out[f.RelPath] = f.Content
		}
		return out
	}
	files := plan(ModeFranchise)
	for p, want := range map[string][]byte{
		"Naruto (2002)/poster.jpg":           jpg.Data,
		"Naruto (2002)/Season 00/poster.png": specials.Data,
		"Naruto (2002)/Season 01/poster.jpg": season.Data,
		"Naruto (2002)/Season 02/poster.png": own,
	} {
		if !bytes.Equal(files[p], want) {
			t.Errorf("franchise %s: %q", p, files[p])
		}
	}
	if _, ok := files["Naruto (2002)/Season 00/poster.jpg"]; ok {
		t.Error("Season 00 has two posters")
	}

	var seasonPosters []string
	for p, b := range plan(ModeAniDB) {
		if strings.Contains(p, "/Season 0") && strings.Contains(p, "/poster.") {
			seasonPosters = append(seasonPosters, p)
			if strings.HasSuffix(p, "/Season 00/poster.png") != bytes.Equal(b, specials.Data) || strings.HasSuffix(p, "/Season 01/poster.jpg") != bytes.Equal(b, season.Data) {
				t.Errorf("anidb %s: %q", p, b)
			}
		}
	}
	// Naruto's two season folders; Shippuden has no TMDB poster.
	if len(seasonPosters) != 2 {
		t.Errorf("anidb season posters: %v", seasonPosters)
	}
}

// TestPendingAnimeWaitsForAShow: a franchise none of whose anime has its
// relations read yet does not start a show (ADR 0032); its anime are
// reported instead. An anime that joins a stored show, or a group with one
// anime that is known, is placed as before.
func TestPendingAnimeWaitsForAShow(t *testing.T) {
	items := []Item{ep(1, 1, "R", 1), ep(5, 2, "R", 500), ep(8, 3, "R", 7), ep(10, 4, "R", 1)}
	pending := func(ids ...int64) []Anime {
		all := narutoFranchise()
		for i := range all {
			all[i].Pending = slices.Contains(ids, all[i].ID)
		}
		return all
	}

	// Every Naruto anime pending: no Naruto show, InuYasha placed.
	des, rep := Plan(Inputs{Now: now, Mode: ModeFranchise, Anime: pending(1, 2, 3), Items: items})
	if len(rep.NewShows) != 1 || rep.NewShows[0].Title != "InuYasha" || len(rep.NewSeasons) != 1 {
		t.Errorf("all pending: new shows %+v, seasons %+v", rep.NewShows, rep.NewSeasons)
	}
	var deferred []int
	for _, d := range rep.Deferred {
		deferred = append(deferred, d.AID)
	}
	slices.Sort(deferred)
	if !slices.Equal(deferred, []int{239, 4880, 12661}) {
		t.Errorf("deferred %v", deferred)
	}
	for p := range paths(des) {
		if strings.HasPrefix(p, "Naruto") {
			t.Errorf("a pending anime was published: %q", p)
		}
	}

	// One anime of the franchise known: the show is made, all are placed.
	_, rep = Plan(Inputs{Now: now, Mode: ModeFranchise, Anime: pending(2, 3), Items: items})
	if len(rep.Deferred) != 0 || len(rep.NewShows) != 2 || len(rep.NewSeasons) != 4 {
		t.Errorf("one known: deferred %+v, new shows %+v", rep.Deferred, rep.NewShows)
	}

	// A pending anime whose franchise has a stored show joins it.
	layout := Layout{Shows: []StoredShow{{ID: 1, Folder: "Naruto (2002)", Title: "Naruto", Year: 2002}},
		Seasons: []StoredSeason{{AnimeID: 1, ShowID: 1, Season: 1, Title: "Naruto"}}}
	_, rep = Plan(Inputs{Now: now, Mode: ModeFranchise, Anime: pending(1, 2, 3), Layout: layout, Items: items})
	if len(rep.Deferred) != 0 || len(rep.NewSeasons) != 3 {
		t.Errorf("stored show: deferred %+v, new seasons %+v", rep.Deferred, rep.NewSeasons)
	}

	// A pending anime alone (no group) waits too.
	_, rep = Plan(Inputs{Now: now, Mode: ModeFranchise, Anime: pending(4), Items: items[3:]})
	if len(rep.Deferred) != 1 || rep.Deferred[0].AID != 144 || len(rep.NewShows) != 0 {
		t.Errorf("alone: deferred %+v, new shows %+v", rep.Deferred, rep.NewShows)
	}
}
