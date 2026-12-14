package mapping

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

func TestParseAnimeLists(t *testing.T) {
	al, _ := parseFixtures(t)
	if al.Source != SourceAnimeLists {
		t.Errorf("Source = %q", al.Source)
	}

	wantLines(t, "warnings", al.Warnings,
		`aid 900004: tmdbtv="abc" is not numeric, ignored`,
		`aid 900004: mapping row 1 has anidbseason="2", skipped`,
		`aid 900004: mapping row 2 pair "1+2-1" skipped: bad AniDB episode`,
		`aid 900004: mapping row 2 pair "3-x" skipped: bad provider episode`,
		`aid 900004: mapping row 2 pair "4" skipped: bad AniDB episode`,
		`aid 900004: mapping row 3 has end="7" before start=9, range skipped`,
		`aid 900004: mapping row 4 has tvdbseason="s", skipped`,
		`aid 900004: mapping row 5 range 99-102 crosses AniDB episode types, skipped`,
		`aid 900004: mapping row 6 has neither tvdbseason nor tmdbseason, skipped`,
		`aid 900004: episodeoffset="x" is not a number, treated as 0`,
		`aid 900004: tmdbid value "zz" ignored`,
		`aid 900004: imdbid value "nm123" ignored`,
		`anime with anidbid="abc" skipped: not a positive number`,
		`aid 23: duplicate <anime> element skipped`,
	)
	for key, want := range map[string]int{
		"anime_elements": 26, "anime": 24, "tvdb_series": 19, "tvdb_marker": 4, "tvdb_empty": 1,
		"tvdb_marker.movie": 3, "tvdb_marker.ova": 1, "warnings": 14, "defaults_trimmed": 1,
	} {
		if al.Stats[key] != want {
			t.Errorf("Stats[%q] = %d, want %d", key, al.Stats[key], want)
		}
	}

	// Absolute ordering with one aired row per season.
	wantLines(t, "Naruto tvdb", datasetSegments(al, 239, "tvdb"),
		"239 R 1- -> tvdb series 78857 absolute 1- 1:1 default",
		"239 R 1-35 -> tvdb series 78857 aired s1 1-35 1:1 mapped",
		"239 R 36-83 -> tvdb series 78857 aired s2 1-48 1:1 mapped",
		"239 R 84-131 -> tvdb series 78857 aired s3 1-48 1:1 mapped",
		"239 R 132-179 -> tvdb series 78857 aired s4 1-48 1:1 mapped",
		"239 R 180-220 -> tvdb series 78857 aired s5 1-41 1:1 mapped",
	)
	// tmdbseason="a" copies the TVDB placement, so tvdbseason rows are
	// inherited, as defaults.
	wantLines(t, "Naruto tmdb", datasetSegments(al, 239, "tmdb"),
		"239 R 1- -> tmdb series 46260 absolute 1- 1:1 default",
		"239 R 1-35 -> tmdb series 46260 aired s1 1-35 1:1 default",
		"239 R 36-83 -> tmdb series 46260 aired s2 1-48 1:1 default",
		"239 R 84-131 -> tmdb series 46260 aired s3 1-48 1:1 default",
		"239 R 132-179 -> tmdb series 46260 aired s4 1-48 1:1 default",
		"239 R 180-220 -> tmdb series 46260 aired s5 1-41 1:1 default",
	)

	// Naruto Shippuden: TVDB and TMDB seasons diverge at 10-13 and 17-22.
	shTVDB := datasetSegments(al, 4880, "tvdb")
	shTMDB := datasetSegments(al, 4880, "tmdb")
	if len(shTVDB) != 24 || len(shTMDB) != 22 {
		t.Errorf("Shippuden: %d tvdb and %d tmdb segments, want 24 and 22", len(shTVDB), len(shTMDB))
	}
	for _, want := range []string{
		"4880 R 1- -> tvdb series 79824 absolute 1- 1:1 default",
		"4880 R 197-222 -> tvdb series 79824 aired s10 1-26 1:1 mapped",
		"4880 R 243-260 -> tvdb series 79824 aired s12 1-18 1:1 mapped",
		"4880 R 459-500 -> tvdb series 79824 aired s22 1-42 1:1 mapped",
		"4880 S 1-1 -> tvdb series 79824 absent",
	} {
		if !contains(shTVDB, want) {
			t.Errorf("Shippuden tvdb lacks %q in\n  %s", want, strings.Join(shTVDB, "\n  "))
		}
	}
	for _, want := range []string{
		"4880 R 1- -> tmdb series 31910 absolute 1- 1:1 default",
		"4880 R 1-32 -> tmdb series 31910 aired s1 1-32 1:1 mapped",
		"4880 R 197-221 -> tmdb series 31910 aired s10 1-25 1:1 mapped",
		"4880 R 222-242 -> tmdb series 31910 aired s11 1-21 1:1 mapped",
		"4880 R 414-500 -> tmdb series 31910 aired s20 1-87 1:1 mapped",
		"4880 S 1-1 -> tmdb series 31910 absent",
	} {
		if !contains(shTMDB, want) {
			t.Errorf("Shippuden tmdb lacks %q in\n  %s", want, strings.Join(shTMDB, "\n  "))
		}
	}
	for _, s := range shTMDB {
		if strings.Contains(s, " default") && !strings.Contains(s, "absolute") {
			t.Errorf("Shippuden tmdb: tvdbseason-only row leaked past a tmdbseason row: %s", s)
		}
	}

	// Specials filed as regular episodes; the default is cut around nothing
	// because no explicit row covers a regular episode.
	wantLines(t, "Bakemonogatari tvdb", datasetSegments(al, 6327, "tvdb"),
		"6327 R 1- -> tvdb series 102261 aired s1 1- 1:1 default",
		"6327 S 1-3 -> tvdb series 102261 aired s1 13-15 1:1 mapped",
		"6327 S 4-4 -> tvdb series 102261 aired s0 1-1 1:1 mapped",
	)
	// 1-3+4+5+6: one AniDB episode is four TVDB episodes; then 2..5 run 1:1.
	wantLines(t, "Nekomonogatari tvdb", datasetSegments(al, 9453, "tvdb"),
		"9453 R 1-1 -> tvdb series 102261 aired s0 3-6 1:4 mapped",
		"9453 R 2-5 -> tvdb series 102261 aired s0 3-6 1:1 mapped",
		"9453 R 6- -> tvdb series 102261 aired s0 6- 1:1 default",
	)
	// Season 0 with an episode offset.
	wantLines(t, "Koyomimonogatari", datasetSegments(al, 11827, ""),
		"11827 R 1- -> tvdb series 102261 aired s0 21- 1:1 default",
		"11827 R 1- -> tmdb series 46195 aired s0 21- 1:1 default",
	)
	// Split cour: explicit rows first, the default cut around them.
	wantLines(t, "UBW first cour tvdb", datasetSegments(al, 9977, "tvdb"),
		"9977 R 1-1 -> tvdb series 278626 aired s0 1-1 1:1 mapped",
		"9977 R 2-13 -> tvdb series 278626 aired s1 1-12 1:1 mapped",
		"9977 R 14- -> tvdb series 278626 aired s1 14- 1:1 default",
	)
	wantLines(t, "UBW second cour tvdb", datasetSegments(al, 10760, "tvdb"),
		"10760 R 1- -> tvdb series 278626 aired s1 13- 1:1 default",
		"10760 S 1-1 -> tvdb series 278626 aired s0 2-2 1:1 mapped",
	)
	// Movie marker: no TVDB rows; IDs are read positionally.
	wantLines(t, "Mardock Scramble", datasetSegments(al, 7439, ""),
		"7439 R 1-1 -> tmdb movie 73529 entry 1-1 1:1 mapped",
		"7439 R 2-2 -> tmdb movie 73530 entry 1-1 1:1 mapped",
		"7439 R 3-3 -> tmdb movie 122662 entry 1-1 1:1 mapped",
		"7439 R 1-1 -> imdb movie tt1754177 entry 1-1 1:1 mapped",
		"7439 R 2-2 -> imdb movie tt2048804 entry 1-1 1:1 mapped",
		"7439 R 3-3 -> imdb movie tt2423504 entry 1-1 1:1 mapped",
	)
	wantLines(t, "single movie", datasetSegments(al, 900003, ""),
		"900003 R 1- -> tmdb movie 424242 entry 1-1 1:1 mapped",
		"900003 R 1- -> imdb movie tt4242424 entry 1-1 1:1 mapped",
	)
	// A movie marker with a TMDB TV placement, and a parody at 301.
	wantLines(t, "Short Peace", datasetSegments(al, 9125, ""),
		"9125 R 1- -> tmdb series 240745 aired s1 2- 1:1 default",
		"9125 P 1-1 -> tmdb series 240745 aired s1 1-1 1:1 mapped",
		"9125 R 1- -> imdb movie tt3392330 entry 1-1 1:1 mapped",
	)
	if len(datasetSegments(al, 900001, "")) != 0 || len(datasetSegments(al, 900002, "")) != 0 {
		t.Error("entries without IDs must not produce segments")
	}
	// -0 pairs.
	wantLines(t, "Pia Carrot tvdb", datasetSegments(al, 249, "tvdb"),
		"249 R 1- -> tvdb series 349691 aired s1 1- 1:1 default",
		"249 S 1-3 -> tvdb series 349691 absent",
	)
	// A range row with pairs in its text; "not on TVDB" is not inherited by
	// TMDB.
	wantLines(t, "Cowboy Bebop", datasetSegments(al, 23, ""),
		"23 R 1- -> tvdb series 76885 aired s1 1- 1:1 default",
		"23 S 1-3 -> tvdb series 76885 aired s0 2-4 1:1 mapped",
		"23 S 4-4 -> tvdb series 76885 absent",
		"23 R 1- -> tmdb series 30991 aired s1 1- 1:1 default",
		"23 S 1-3 -> tmdb series 30991 aired s0 2-4 1:1 default",
	)
	// Credits at 101+, trailers at 201+, others at 401+.
	wantLines(t, "Kono Minikuku tvdb", datasetSegments(al, 1431, "tvdb"),
		"1431 R 1- -> tvdb series 79032 aired s1 1- 1:1 default",
		"1431 S 1-1 -> tvdb series 79032 absent",
		"1431 C 1-3 -> tvdb series 79032 aired s0 3-5 1:1 mapped",
		"1431 T 1-1 -> tvdb series 79032 aired s0 1-1 1:1 mapped",
		"1431 O 1-1 -> tvdb series 79032 aired s0 2-2 1:1 mapped",
	)
	// Several AniDB episodes are one TVDB episode.
	wantLines(t, "Requiem tvdb", datasetSegments(al, 422, "tvdb"),
		"422 R 1-3 -> tvdb series 70863 aired s0 1-1 3:1 mapped",
		"422 R 4- -> tvdb series 70863 aired s0 4- 1:1 default",
	)
	// An offset without start/end is an open range; pairs override it.
	wantLines(t, "Maidragon tvdb", datasetSegments(al, 12091, "tvdb"),
		"12091 R 1- -> tvdb series 318893 aired s1 1- 1:1 default",
		"12091 S 1-1 -> tvdb series 318893 aired s0 1-1 1:1 mapped",
		"12091 S 2- -> tvdb series 318893 aired s0 3- 1:1 mapped",
	)
	// One AniDB episode listed in several pairs; TMDB has its own rows.
	wantLines(t, "DxD New specials", datasetSegments(al, 9409, ""),
		"9409 R 1- -> tvdb series 254653 aired s2 1- 1:1 default",
		"9409 S 1-1 -> tvdb series 254653 aired s0 19-24 1:6 mapped",
		"9409 R 1- -> tmdb series 45950 aired s2 1- 1:1 default",
		"9409 S 1-1 -> tmdb series 45950 aired s0 10-10 1:1 mapped",
		"9409 S 10-10 -> tmdb series 45950 aired s0 11-11 1:1 mapped",
	)
	// Regular episodes cancelled with -0; others (401+) carry the season.
	wantLines(t, "Owarimonogatari 2017 tvdb", datasetSegments(al, 13033, "tvdb"),
		"13033 R 1-2 -> tvdb series 102261 absent",
		"13033 R 3- -> tvdb series 102261 aired s5 3- 1:1 default",
		"13033 S 1-2 -> tvdb series 102261 absent",
		"13033 O 2-3 -> tvdb series 102261 aired s5 1-2 1:1 mapped",
		"13033 O 5-9 -> tvdb series 102261 aired s5 3-7 1:1 mapped",
	)
	// A range with no end stays open.
	wantLines(t, "Dragon Ball Heroes tvdb", datasetSegments(al, 14086, "tvdb"),
		"14086 R 1- -> tvdb series 347734 absolute 1- 1:1 default",
		"14086 R 7-19 -> tvdb series 347734 aired s2 1-13 1:1 mapped",
		"14086 R 20- -> tvdb series 347734 aired s3 1- 1:1 mapped",
	)
	// A negative offset: episode 1 has no counterpart.
	wantLines(t, "Jungle Taitei tvdb", datasetSegments(al, 1497, "tvdb"),
		"1497 R 2- -> tvdb series 81341 aired s0 1- 1:1 default",
	)
	// Broken rows are skipped; the good pair survives and splits the default.
	wantLines(t, "broken entry", datasetSegments(al, 900004, ""),
		"900004 R 1-4 -> tvdb series 999001 aired s1 1-4 1:1 default",
		"900004 R 5-5 -> tvdb series 999001 aired s1 5-5 1:1 mapped",
		"900004 R 6- -> tvdb series 999001 aired s1 6- 1:1 default",
		"900004 R 1- -> tmdb movie 12 entry 1-1 1:1 mapped",
	)

	var kizu domain.AnimeRecord
	for _, a := range al.Anime {
		if a.AID == 8357 {
			kizu = a
		}
	}
	wantLinks := []domain.AnimeLink{
		{Provider: "tvdb", ObjKind: "series", ExternalID: "102261", Source: SourceAnimeLists},
		{Provider: "tmdb", ObjKind: "movie", ExternalID: "357786", Source: SourceAnimeLists},
		{Provider: "tmdb", ObjKind: "movie", ExternalID: "362584", Source: SourceAnimeLists},
		{Provider: "tmdb", ObjKind: "movie", ExternalID: "362585", Source: SourceAnimeLists},
		{Provider: "imdb", ObjKind: "movie", ExternalID: "tt3138698", Source: SourceAnimeLists},
		{Provider: "imdb", ObjKind: "movie", ExternalID: "tt5084196", Source: SourceAnimeLists},
		{Provider: "imdb", ObjKind: "movie", ExternalID: "tt5084198", Source: SourceAnimeLists},
	}
	if !reflect.DeepEqual(kizu.Links, wantLinks) {
		t.Errorf("Kizumonogatari links = %+v", kizu.Links)
	}
	if len(kizu.Titles) != 1 || kizu.Titles[0].Value != "Kizumonogatari" || kizu.Titles[0].Type != "main" {
		t.Errorf("Kizumonogatari titles = %+v", kizu.Titles)
	}
	wantTypes := map[int]string{7439: "Movie", 900001: "OVA", 239: "", 900002: ""}
	for _, a := range al.Anime {
		if want, ok := wantTypes[a.AID]; ok && a.Type != want {
			t.Errorf("aid %d type = %q, want %q", a.AID, a.Type, want)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestParseAnimeListsErrors(t *testing.T) {
	for name, in := range map[string]string{
		"empty":      "",
		"wrong root": "<animes><anime anidbid=\"1\"/></animes>",
		"truncated":  "<anime-list><anime anidbid=\"1\"><name>x</na",
		"not xml":    "{\"version\": 2}",
	} {
		if ds, err := ParseAnimeLists(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error, got %d anime", name, len(ds.Anime))
		}
	}
	ds, err := ParseAnimeLists(strings.NewReader("<anime-list></anime-list>"))
	if err != nil || len(ds.Anime) != 0 || len(ds.Warnings) != 0 {
		t.Errorf("empty list: %v, %+v", err, ds)
	}
}

func TestParseAnimap(t *testing.T) {
	_, am := parseFixtures(t)
	if am.Source != SourceAnimap || am.Stats["version"] != 2 {
		t.Errorf("Source = %q, version = %d", am.Source, am.Stats["version"])
	}
	wantLines(t, "warnings", am.Warnings,
		`aid 900020: last["bogus"]=1 ignored`,
		`aid 900020: R run 3-1 is not a valid range, skipped`,
		`aid 900020: run 1 has kind "sidestory", skipped`,
		`aid 900020: R run 1-2 has 3 anidb_episode_ids`,
		`aid 900020: R run 1-2 has 1 tvdb episode_ids, IDs dropped`,
		`aid 900020: R run 3-3 has an unusable tvdb target (series 999020, season -1, episode 1)`,
		`anime[15] skipped: json: cannot unmarshal string into Go struct field amAnime.anidb_id of type int`,
		`anime[16] skipped: anidb_id 0 is not positive`,
		`entries[6] skipped: anilist_id 0 is not positive`,
	)

	// One AniDB episode with four targets; then a run of four.
	wantLines(t, "Nekomonogatari", datasetSegments(am, 9453, ""),
		"9453 R 1-1 -> tvdb series 102261 aired s0 3-6 1:4 mapped ids=4450835,4450836,4450837,4450838",
		"9453 R 2-5 -> tvdb series 102261 aired s0 3-6 1:1 mapped ids=4450835,4450836,4450837,4450838",
		"9453 S 1-3 -> tvdb series 102261 absent",
	)
	// Three runs with one target become one many-to-one segment; the movie
	// is one segment too; "tvdb": [] is an absence.
	wantLines(t, "Requiem", datasetSegments(am, 422, ""),
		"422 R 1-3 -> tmdb movie 39977 entry 1-1 1:1 mapped",
		"422 R 1-3 -> tvdb series 70863 aired s0 1-1 3:1 mapped ids=355666",
		"422 T 1-1 -> tvdb series 70863 absent",
	)
	wantLines(t, "Owarimonogatari 2017", datasetSegments(am, 13033, ""),
		"13033 R 1-1 -> tvdb series 102261 aired s5 1-4 1:4 mapped ids=6253102,6277681,6253103,6277689",
		"13033 R 2-2 -> tvdb series 102261 aired s5 5-7 1:3 mapped ids=6277745,6277744,6253482",
		"13033 O 1-1 -> tvdb series 102261 absent",
		"13033 O 2-3 -> tvdb series 102261 aired s5 1-2 1:1 mapped",
		"13033 O 4-4 -> tvdb series 102261 absent",
		"13033 O 5-9 -> tvdb series 102261 aired s5 3-7 1:1 mapped",
	)
	// default: true, and a missing tvdb key (special 5-6 has "tvdb": []).
	wantLines(t, "Bakemonogatari", datasetSegments(am, 6327, ""),
		"6327 R 1-1 -> tvdb series 102261 aired s1 1-1 1:1 mapped",
		"6327 R 2-2 -> tvdb series 102261 aired s1 2-2 1:1 default",
		"6327 R 3-12 -> tvdb series 102261 aired s1 3-12 1:1 mapped",
		"6327 S 1-3 -> tvdb series 102261 aired s1 13-15 1:1 mapped ids=1124541,1327321,2409291",
		"6327 S 4-4 -> tvdb series 102261 aired s0 1-1 1:1 mapped ids=3406651",
		"6327 S 5-6 -> tvdb series 102261 absent",
	)
	// A special filed under another series.
	wantLines(t, "per-target series", datasetSegments(am, 153, ""),
		"153 R 1-2 -> tvdb series 78923 aired s1 1-2 1:1 mapped",
		"153 S 1-1 -> tvdb series 330514 aired s0 1-1 1:1 mapped ids=8121285",
	)
	// Entries: whole kind, a sub-range, and a combined entry.
	wantLines(t, "Naruto entries", datasetSegments(am, 239, "anilist"),
		"239 R 1- -> anilist anime 20 entry 1- 1:1 mapped",
		"239 S 2-2 -> anilist anime 594 entry 1-1 1:1 mapped",
	)
	wantLines(t, "sub-range entry", datasetSegments(am, 2400, ""),
		"2400 R 14-26 -> anilist anime 395 entry 1-13 1:1 mapped",
		"2400 R 14-26 -> mal anime 395 entry 1-13 1:1 mapped",
	)
	wantLines(t, "combined entry", datasetSegments(am, 4168, "anilist"),
		"4168 R 1- -> anilist anime 2269 entry 0- 1:1 mapped",
	)
	// Kizumonogatari: every run lists all three movies.
	wantLines(t, "Kizumonogatari movies", datasetSegments(am, 8357, "tmdb"),
		"8357 R 1-3 -> tmdb movie 357786 entry 1-1 1:1 mapped",
		"8357 R 1-3 -> tmdb movie 362584 entry 1-1 1:1 mapped",
		"8357 R 1-3 -> tmdb movie 362585 entry 1-1 1:1 mapped",
	)

	// Episode records carry AniDB episode IDs.
	var got []domain.EpisodeRecord
	for _, e := range am.Episodes {
		if e.Ref.AID == 9453 && e.Ref.Kind == domain.KindRegular {
			got = append(got, e)
		}
	}
	want := []domain.EpisodeRecord{
		{Ref: ref(9453, "R", 1), EID: 162558, Source: SourceAnimap},
		{Ref: ref(9453, "R", 2), EID: 145828, Source: SourceAnimap},
		{Ref: ref(9453, "R", 3), EID: 145829, Source: SourceAnimap},
		{Ref: ref(9453, "R", 4), EID: 145830, Source: SourceAnimap},
		{Ref: ref(9453, "R", 5), EID: 145831, Source: SourceAnimap},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("episode records = %+v", got)
	}
	if am.Stats["episodes_with_eid"] != 30 {
		t.Errorf("episodes_with_eid = %d, want 30", am.Stats["episodes_with_eid"])
	}

	byAID := map[int]domain.AnimeRecord{}
	for _, a := range am.Anime {
		byAID[a.AID] = a
	}
	naruto := byAID[239]
	if naruto.Type != "TV" || !reflect.DeepEqual(naruto.Last, map[domain.EpKind]int{"R": 220, "S": 2, "C": 30, "T": 2}) {
		t.Errorf("Naruto record = %+v", naruto)
	}
	wantLinks := []domain.AnimeLink{
		{Provider: "tvdb", ObjKind: "series", ExternalID: "78857", Source: SourceAnimap},
		{Provider: "mal", ObjKind: "anime", ExternalID: "20", Source: SourceAnimap},
		{Provider: "mal", ObjKind: "anime", ExternalID: "594", Source: SourceAnimap},
		{Provider: "mal", ObjKind: "anime", ExternalID: "761", Source: SourceAnimap},
		{Provider: "anilist", ObjKind: "anime", ExternalID: "20", Source: SourceAnimap},
		{Provider: "anilist", ObjKind: "anime", ExternalID: "594", Source: SourceAnimap},
	}
	if !reflect.DeepEqual(naruto.Links, wantLinks) {
		t.Errorf("Naruto links = %+v", naruto.Links)
	}
	if byAID[422].Type != "Movie" || byAID[9453].Type != "Special" || byAID[900020].Type != "WEIRD" {
		t.Errorf("types: %q %q %q", byAID[422].Type, byAID[9453].Type, byAID[900020].Type)
	}
	// An anime known only through an entry still gets a record.
	if a, ok := byAID[2400]; !ok || len(a.Links) != 2 {
		t.Errorf("aid 2400 record = %+v", a)
	}
}

func TestParseAnimapErrors(t *testing.T) {
	for name, in := range map[string]string{
		"empty":         "",
		"array":         "[]",
		"version 3":     `{"version": 3, "anime": []}`,
		"anime object":  `{"version": 2, "anime": {}}`,
		"truncated":     `{"version": 2, "anime": [{"anidb_id": 1}`,
		"trailing junk": `{"version": 2, "anime": [}`,
	} {
		if ds, err := ParseAnimap(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error, got %d anime", name, len(ds.Anime))
		}
	}
	ds, err := ParseAnimap(strings.NewReader(`{"anime": [{"anidb_id": 5, "episodes": null}], "entries": null}`))
	if err == nil {
		// "entries": null is not an array.
		t.Errorf("null entries accepted: %+v", ds)
	}
	ds, err = ParseAnimap(strings.NewReader(`{"anime": [{"anidb_id": 5, "episodes": null}]}`))
	if err != nil || len(ds.Anime) != 1 || len(ds.Warnings) != 1 {
		t.Errorf("missing version: err=%v ds=%+v", err, ds)
	}
}

// TestParseAnimapReadingRule checks animap's rule for episodes no run names
// (docs/schema.md, "Reading an episode"): from 1 to the kind's last they
// land nowhere on the row's series; past last they land nowhere only on a
// row with episodes_listed, as numbers AniDB did not list when the file was
// built; past last without the list the file says nothing. On a row with no
// tvdb_id a run without a tvdb member is not on TheTVDB.
func TestParseAnimapReadingRule(t *testing.T) {
	in := `{"version": 2, "anime": [
	  {"anidb_id": 1, "tvdb_id": 100, "last": {"regular": 6, "special": 2},
	   "episodes": [
	     {"kind": "regular", "start": 1, "end": 2, "tvdb": [{"season": 1, "episode": 1}]},
	     {"kind": "regular", "start": 4, "end": 4},
	     {"kind": "special", "start": 2, "end": 2, "tvdb": []}
	   ]},
	  {"anidb_id": 2, "tvdb_id": 200, "last": {"regular": 3}, "episodes_listed": true,
	   "episodes": [
	     {"kind": "regular", "start": 1, "end": 1, "anidb_episode_ids": [11], "tvdb": [{"season": 1, "episode": 1}]},
	     {"kind": "regular", "start": 3, "end": 3, "anidb_episode_ids": [13], "tvdb": [{"season": 1, "episode": 2}]},
	     {"kind": "regular", "start": 5, "end": 5, "anidb_episode_ids": [15]}
	   ]},
	  {"anidb_id": 3, "type": "MOVIE", "last": {"regular": 2},
	   "episodes": [
	     {"kind": "regular", "start": 1, "end": 1, "tmdb_movies": [9]},
	     {"kind": "regular", "start": 2, "end": 2, "tvdb": [{"series": 300, "season": 0, "episode": 4}]}
	   ]}
	]}`
	am, err := ParseAnimap(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	// Regular 3, 5 and 6 and special 1 are within last and named by no
	// run; regular 4 is named without a tvdb member, so it stays unknown,
	// and so does everything past last.
	wantLines(t, "no episodes_listed", datasetSegments(am, 1, "tvdb"),
		"1 R 1-2 -> tvdb series 100 aired s1 1-2 1:1 mapped",
		"1 R 3-3 -> tvdb series 100 absent",
		"1 R 5-6 -> tvdb series 100 absent",
		"1 S 1-1 -> tvdb series 100 absent",
		"1 S 2-2 -> tvdb series 100 absent",
	)
	// With the list, the gap at 2 lands nowhere, regular 5 (listed past
	// last, no landing stated) is unknown, and every other number past last,
	// of every kind, is one AniDB did not list.
	wantLines(t, "episodes_listed", datasetSegments(am, 2, "tvdb"),
		"2 R 1-1 -> tvdb series 200 aired s1 1-1 1:1 mapped",
		"2 R 2-2 -> tvdb series 200 absent",
		"2 R 3-3 -> tvdb series 200 aired s1 2-2 1:1 mapped",
		"2 R 4-4 -> tvdb series 200 absent",
		"2 R 6- -> tvdb series 200 absent",
		"2 S 1- -> tvdb series 200 absent",
		"2 C 1- -> tvdb series 200 absent",
		"2 T 1- -> tvdb series 200 absent",
		"2 P 1- -> tvdb series 200 absent",
		"2 O 1- -> tvdb series 200 absent",
	)
	for _, s := range am.Segments {
		unlisted := s.AID == 2 && s.State == StateAbsent && (s.SrcStart > 3 || s.Kind != domain.KindRegular)
		if unlisted != (s.Note == NoteAnimapUnlisted) {
			t.Errorf("note %q on %s", s.Note, segString(&s))
		}
	}
	// No tvdb_id: the movie run without a tvdb member is not on TheTVDB.
	wantLines(t, "no tvdb_id", datasetSegments(am, 3, "tvdb"),
		"3 R 1-1 -> tvdb series  absent",
		"3 R 2-2 -> tvdb series 300 aired s0 4-4 1:1 mapped",
	)
}
