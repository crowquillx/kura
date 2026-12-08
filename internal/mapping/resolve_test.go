package mapping

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

func fixtureIndex(t testing.TB) (*Effective, *Index) {
	al, am := parseFixtures(t)
	eff := Merge(al, am)
	return eff, NewIndex(eff)
}

func TestMergeConfidence(t *testing.T) {
	eff, _ := fixtureIndex(t)

	// Both sources state the season rows: agreed. Only Anime-Lists has the
	// absolute row, and it rests on defaulttvdbseason="a": default. Animap
	// holds AniDB's episode list for Naruto, so every number it names in no
	// run lands nowhere: the specials and trailers within last, and every
	// number past last, of every kind.
	wantLines(t, "Naruto tvdb", effectiveSegments(eff, 239, "tvdb"),
		"239 R 1- -> tvdb series 78857 absolute 1- 1:1 default [default anime-lists]",
		"239 R 1-35 -> tvdb series 78857 aired s1 1-35 1:1 mapped [agreed animap+anime-lists]",
		"239 R 36-83 -> tvdb series 78857 aired s2 1-48 1:1 mapped [agreed animap+anime-lists]",
		"239 R 84-131 -> tvdb series 78857 aired s3 1-48 1:1 mapped [agreed animap+anime-lists]",
		"239 R 132-179 -> tvdb series 78857 aired s4 1-48 1:1 mapped [agreed animap+anime-lists]",
		"239 R 180-220 -> tvdb series 78857 aired s5 1-41 1:1 mapped [agreed animap+anime-lists]",
		"239 R 221- -> tvdb series 78857 absent [single animap]",
		"239 S 1-2 -> tvdb series 78857 absent [single animap]",
		"239 S 3- -> tvdb series 78857 absent [single animap]",
		"239 C 1-30 -> tvdb series 78857 absent [single animap]",
		"239 C 31- -> tvdb series 78857 absent [single animap]",
		"239 T 1-2 -> tvdb series 78857 absent [single animap]",
		"239 T 3- -> tvdb series 78857 absent [single animap]",
		"239 P 1- -> tvdb series 78857 absent [single animap]",
		"239 O 1- -> tvdb series 78857 absent [single animap]",
	)
	// The Anime-Lists default is split by what Animap says about each
	// episode: stated outright (agreed, state raised to mapped), itself a
	// default (default), or nothing (the open tail). TVDB episode IDs are
	// borrowed from Animap.
	wantLines(t, "Bakemonogatari tvdb", effectiveSegments(eff, 6327, "tvdb"),
		"6327 R 1-1 -> tvdb series 102261 aired s1 1-1 1:1 mapped [agreed animap+anime-lists]",
		"6327 R 2-2 -> tvdb series 102261 aired s1 2-2 1:1 default [default animap+anime-lists]",
		"6327 R 3-12 -> tvdb series 102261 aired s1 3-12 1:1 mapped [agreed animap+anime-lists]",
		"6327 R 13- -> tvdb series 102261 aired s1 13- 1:1 default [default anime-lists]",
		"6327 S 1-3 -> tvdb series 102261 aired s1 13-15 1:1 mapped ids=1124541,1327321,2409291 [agreed animap+anime-lists]",
		"6327 S 4-4 -> tvdb series 102261 aired s0 1-1 1:1 mapped ids=3406651 [agreed animap+anime-lists]",
		"6327 S 5-6 -> tvdb series 102261 absent [single animap]",
	)
	wantLines(t, "Koyomimonogatari tvdb", effectiveSegments(eff, 11827, "tvdb"),
		"11827 R 1-12 -> tvdb series 102261 aired s0 21-32 1:1 mapped ids=5442151,5474009,5483454,5484971,5484972,5484973,5484974,5484976,5484977,5484978,5484979,5484980 [agreed animap+anime-lists]",
		"11827 R 13- -> tvdb series 102261 aired s0 33- 1:1 default [default anime-lists]",
		"11827 C 1-1 -> tvdb series 102261 absent [single animap]",
	)
	wantLines(t, "Nekomonogatari tvdb", effectiveSegments(eff, 9453, "tvdb"),
		"9453 R 1-1 -> tvdb series 102261 aired s0 3-6 1:4 mapped ids=4450835,4450836,4450837,4450838 [agreed animap+anime-lists]",
		"9453 R 2-5 -> tvdb series 102261 aired s0 3-6 1:1 mapped ids=4450835,4450836,4450837,4450838 [agreed animap+anime-lists]",
		"9453 R 6- -> tvdb series 102261 aired s0 6- 1:1 default [default anime-lists]",
		"9453 S 1-3 -> tvdb series 102261 absent [single animap]",
	)
	wantLines(t, "UBW second cour tvdb", effectiveSegments(eff, 10760, "tvdb"),
		"10760 R 1-13 -> tvdb series 278626 aired s1 13-25 1:1 mapped [agreed animap+anime-lists]",
		"10760 R 14- -> tvdb series 278626 aired s1 26- 1:1 default [default anime-lists]",
		"10760 S 1-1 -> tvdb series 278626 aired s0 2-2 1:1 mapped ids=5305883 [agreed animap+anime-lists]",
	)
	// Both sources rest on the default: still default.
	wantLines(t, "Boruto tvdb", effectiveSegments(eff, 12661, "tvdb"),
		"12661 R 1-293 -> tvdb series 321285 aired s1 1-293 1:1 default [default animap+anime-lists]",
		"12661 R 294- -> tvdb series 321285 aired s1 294- 1:1 default [default anime-lists]",
	)
	// Two absences agree.
	wantLines(t, "Pia Carrot tvdb", effectiveSegments(eff, 249, "tvdb"),
		"249 R 1-3 -> tvdb series 349691 aired s1 1-3 1:1 mapped ids=6743472,6743488,6743516 [agreed animap+anime-lists]",
		"249 R 4- -> tvdb series 349691 aired s1 4- 1:1 default [default anime-lists]",
		"249 S 1-3 -> tvdb series 349691 absent [agreed animap+anime-lists]",
	)
	// Anime-Lists cancels regular 1-2 with "-0"; Animap places them. Animap
	// ranks first, and its placement would beat the "-0" anyway; the pair is
	// a conflict. Both place the other-episode rows; Animap also says where
	// other 1 and 4 land: nowhere.
	wantLines(t, "Owarimonogatari 2017 tvdb", effectiveSegments(eff, 13033, "tvdb"),
		"13033 R 1-1 -> tvdb series 102261 aired s5 1-4 1:4 mapped ids=6253102,6277681,6253103,6277689 [conflict animap]",
		"13033 R 2-2 -> tvdb series 102261 aired s5 5-7 1:3 mapped ids=6277745,6277744,6253482 [conflict animap]",
		"13033 R 3- -> tvdb series 102261 aired s5 3- 1:1 default [default anime-lists]",
		"13033 S 1-2 -> tvdb series 102261 absent [single anime-lists]",
		"13033 O 1-1 -> tvdb series 102261 absent [single animap]",
		"13033 O 2-3 -> tvdb series 102261 aired s5 1-2 1:1 mapped [agreed animap+anime-lists]",
		"13033 O 4-4 -> tvdb series 102261 absent [single animap]",
		"13033 O 5-9 -> tvdb series 102261 aired s5 3-7 1:1 mapped [agreed animap+anime-lists]",
	)
	// Anime-Lists reads the three IDs positionally; Animap lists all three
	// for every episode. Animap ranks first and wins, flagged.
	wantLines(t, "Kizumonogatari tmdb", effectiveSegments(eff, 8357, "tmdb"),
		"8357 R 1-3 -> tmdb movie 357786 entry 1-1 1:1 mapped [conflict animap]",
		"8357 R 1-3 -> tmdb movie 362584 entry 1-1 1:1 mapped [conflict animap]",
		"8357 R 1-3 -> tmdb movie 362585 entry 1-1 1:1 mapped [conflict animap]",
	)

	var got []string
	for _, c := range eff.Conflicts {
		got = append(got, segString(&c.Winner)+" ["+c.Winner.Source+"] vs "+segString(&c.Loser)+" ["+c.Loser.Source+"]")
		if c.AID != c.Winner.AID || c.Provider != c.Winner.Provider || c.SrcStart != c.Loser.SrcStart || c.SrcEnd != c.Loser.SrcEnd {
			t.Errorf("conflict header does not match its rows: %+v", c)
		}
	}
	wantLines(t, "conflicts", got,
		// Anime-Lists names one of the movies Animap lists: each movie it
		// lacks is recorded against the one it names.
		"8357 R 1-1 -> tmdb movie 362584 entry 1-1 1:1 mapped [animap] vs 8357 R 1-1 -> tmdb movie 357786 entry 1-1 1:1 mapped [anime-lists]",
		"8357 R 1-1 -> tmdb movie 362585 entry 1-1 1:1 mapped [animap] vs 8357 R 1-1 -> tmdb movie 357786 entry 1-1 1:1 mapped [anime-lists]",
		"8357 R 2-2 -> tmdb movie 357786 entry 1-1 1:1 mapped [animap] vs 8357 R 2-2 -> tmdb movie 362584 entry 1-1 1:1 mapped [anime-lists]",
		"8357 R 2-2 -> tmdb movie 362585 entry 1-1 1:1 mapped [animap] vs 8357 R 2-2 -> tmdb movie 362584 entry 1-1 1:1 mapped [anime-lists]",
		"8357 R 3-3 -> tmdb movie 357786 entry 1-1 1:1 mapped [animap] vs 8357 R 3-3 -> tmdb movie 362585 entry 1-1 1:1 mapped [anime-lists]",
		"8357 R 3-3 -> tmdb movie 362584 entry 1-1 1:1 mapped [animap] vs 8357 R 3-3 -> tmdb movie 362585 entry 1-1 1:1 mapped [anime-lists]",
		"13033 R 1-1 -> tvdb series 102261 aired s5 1-4 1:4 mapped ids=6253102,6277681,6253103,6277689 [animap] vs 13033 R 1-1 -> tvdb series 102261 absent [anime-lists]",
		"13033 R 2-2 -> tvdb series 102261 aired s5 5-7 1:3 mapped ids=6277745,6277744,6253482 [animap] vs 13033 R 2-2 -> tvdb series 102261 absent [anime-lists]",
	)
	if eff.Stats["conflicts"] != 8 || eff.Stats["conflicts.tvdb"] != 2 {
		t.Errorf("conflict stats = %v", eff.Stats)
	}

	// Records are folded per AID.
	_, ix := fixtureIndex(t)
	a, ok := ix.Anime(8357)
	if !ok || a.Type != "Movie" || a.Source != "anime-lists,animap" || a.Last["R"] != 3 || len(a.Titles) != 1 {
		t.Errorf("merged Kizumonogatari record = %+v", a)
	}
}

func TestMergeAuthority(t *testing.T) {
	al, am := parseFixtures(t)

	// A disagreement between two placements, and the rank deciding it.
	edit := func(d *Dataset, aid, season int) *Dataset {
		c := *d
		c.Segments = append([]domain.Segment(nil), d.Segments...)
		for i := range c.Segments {
			if s := &c.Segments[i]; s.AID == aid && s.Kind == "R" && s.Provider == "tvdb" && s.Season == 1 {
				s.Season = season
			}
		}
		return &c
	}
	am2 := edit(am, 10760, 2)
	eff := Merge(al, am2)
	wantLines(t, "default ranks", effectiveSegments(eff, 10760, "tvdb")[:2],
		"10760 R 1-13 -> tvdb series 278626 aired s2 13-25 1:1 mapped [conflict animap]",
		"10760 R 14- -> tvdb series 278626 aired s1 26- 1:1 default [default anime-lists]",
	)
	var c *Conflict
	for i := range eff.Conflicts {
		if eff.Conflicts[i].AID == 10760 {
			c = &eff.Conflicts[i]
		}
	}
	if c == nil || c.Winner.Source != SourceAnimap || c.Loser.Source != SourceAnimeLists ||
		c.SrcStart != 1 || c.SrcEnd != 13 || c.Winner.Season != 2 || c.Loser.Season != 1 || c.Loser.TgtEnd != 25 {
		t.Fatalf("conflict = %+v", c)
	}
	// The order of the arguments does not matter; the table does.
	if got := effectiveSegments(Merge(am2, al), 10760, "tvdb")[0]; got != "10760 R 1-13 -> tvdb series 278626 aired s2 13-25 1:1 mapped [conflict animap]" {
		t.Errorf("argument order changed the winner: %s", got)
	}

	// Animap is first on every edge it covers; Anime-Lists keeps the edges
	// Animap has no data for.
	def := DefaultAuthority()
	for _, edge := range []string{EdgeEntry, EdgeTVDBEp, EdgeMovie} {
		if def[edge][0] != SourceAnimap {
			t.Errorf("%s ranks %v", edge, def[edge])
		}
	}
	if def[EdgeTMDBEp][0] != SourceAnimeLists || def[EdgeAbsolute][0] != SourceAnimeLists {
		t.Errorf("tmdb and absolute rank %v and %v", def[EdgeTMDBEp], def[EdgeAbsolute])
	}

	// With Anime-Lists first, its stated rows win a disagreement, but its
	// default still gives way to Animap's stated placement: a stated
	// placement beats one that rests only on a default, whatever the rank.
	auth := DefaultAuthority()
	auth[EdgeTVDBEp] = []string{SourceAnimeLists, SourceAnimap}
	am3 := edit(am2, 9977, 3)
	eff = MergeWith(Options{Authority: auth}, al, am3)
	wantLines(t, "anime-lists first, stated", effectiveSegments(eff, 9977, "tvdb")[1:2],
		"9977 R 2-13 -> tvdb series 278626 aired s1 1-12 1:1 mapped [conflict anime-lists]",
	)
	wantLines(t, "anime-lists first, default", effectiveSegments(eff, 10760, "tvdb")[:2],
		"10760 R 1-13 -> tvdb series 278626 aired s2 13-25 1:1 mapped [conflict animap]",
		"10760 R 14- -> tvdb series 278626 aired s1 26- 1:1 default [default anime-lists]",
	)
	// And under the default table Animap's stated rows win the same
	// disagreement, while an Animap default gives way to an Anime-Lists
	// stated row.
	eff = Merge(al, am3)
	wantLines(t, "animap first, stated", effectiveSegments(eff, 9977, "tvdb")[1:2],
		"9977 R 2-13 -> tvdb series 278626 aired s3 1-12 1:1 mapped [conflict animap]",
	)
	amDefault := &Dataset{Source: SourceAnimap, Segments: []domain.Segment{{
		AID: 9977, Kind: "R", SrcStart: 2, SrcEnd: 13, Provider: "tvdb", ObjKind: ObjSeries, ExternalID: "278626",
		Ordering: OrderingAired, Season: 4, HasSeason: true, TgtStart: 1, TgtEnd: 12, SrcPerStep: 1, TgtPerStep: 1,
		State: StateDefault, Source: SourceAnimap,
	}}}
	eff = Merge(al, amDefault)
	wantLines(t, "animap default", effectiveSegments(eff, 9977, "tvdb")[1:2],
		"9977 R 2-13 -> tvdb series 278626 aired s1 1-12 1:1 mapped [conflict anime-lists]",
	)

	// One dataset alone: single or default, never agreed.
	eff = Merge(al)
	for _, s := range eff.Segments {
		if s.Confidence != ConfSingle && s.Confidence != ConfDefault {
			t.Fatalf("lone dataset gave confidence %q: %s", s.Confidence, segString(&s.Segment))
		}
		if (s.Confidence == ConfDefault) != (s.State == StateDefault) {
			t.Fatalf("confidence %q with state %q: %s", s.Confidence, s.State, segString(&s.Segment))
		}
	}
	if len(eff.Conflicts) != 0 {
		t.Errorf("lone dataset produced %d conflicts", len(eff.Conflicts))
	}
	if e := Merge(); len(e.Segments) != 0 || len(e.Anime) != 0 {
		t.Errorf("empty merge = %+v", e)
	}
	if e := Merge(nil, al, nil); len(e.Segments) != len(eff.Segments) {
		t.Errorf("nil datasets changed the result")
	}
}

func TestOverrides(t *testing.T) {
	al, am := parseFixtures(t)
	eff := MergeWith(Options{Overrides: []Override{
		// Replace part of a run: the import is cut around the override.
		{Action: "replace", AID: 239, Kind: "R", SrcStart: 100, SrcEnd: 110, Provider: "tvdb", Reason: "test",
			Segments: []domain.Segment{{SrcStart: 100, SrcEnd: 110, ObjKind: ObjSeries, ExternalID: "78857", Ordering: OrderingAired,
				Season: 9, HasSeason: true, TgtStart: 1, TgtEnd: 11, SrcPerStep: 1, TgtPerStep: 1}}},
		// Add without removing.
		{Action: "add", AID: 11827, Provider: "tmdb",
			Segments: []domain.Segment{{Kind: "R", SrcStart: 1, SrcEnd: 12, ObjKind: ObjSeries, ExternalID: "46195", Ordering: OrderingAired,
				Season: 0, HasSeason: true, TgtStart: 22, TgtEnd: 33, SrcPerStep: 1, TgtPerStep: 1, Source: "me"}}},
		// Suppress a whole kind, and a stepped segment that cannot be cut.
		{Action: "suppress", AID: 6327, Kind: "S", Provider: "tvdb"},
		{Action: "suppress", AID: 422, Kind: "R", SrcStart: 2, SrcEnd: 2, Provider: "tvdb"},
		// Ignored, with warnings.
		{Action: "pin", AID: 1, Provider: "tvdb"},
		{Action: "add", AID: 0, Provider: "tvdb"},
		{Action: "add", AID: 5, Provider: "tvdb", Segments: []domain.Segment{{AID: 6, Kind: "R", SrcStart: 1}}},
	}}, al, am)

	wantLines(t, "replace", effectiveSegments(eff, 239, "tvdb"),
		"239 R 1-99 -> tvdb series 78857 absolute 1-99 1:1 default [default anime-lists]",
		"239 R 111- -> tvdb series 78857 absolute 111- 1:1 default [default anime-lists]",
		"239 R 1-35 -> tvdb series 78857 aired s1 1-35 1:1 mapped [agreed animap+anime-lists]",
		"239 R 36-83 -> tvdb series 78857 aired s2 1-48 1:1 mapped [agreed animap+anime-lists]",
		"239 R 84-99 -> tvdb series 78857 aired s3 1-16 1:1 mapped [agreed animap+anime-lists]",
		"239 R 100-110 -> tvdb series 78857 aired s9 1-11 1:1 mapped [verified user]",
		"239 R 111-131 -> tvdb series 78857 aired s3 28-48 1:1 mapped [agreed animap+anime-lists]",
		"239 R 132-179 -> tvdb series 78857 aired s4 1-48 1:1 mapped [agreed animap+anime-lists]",
		"239 R 180-220 -> tvdb series 78857 aired s5 1-41 1:1 mapped [agreed animap+anime-lists]",
		"239 R 221- -> tvdb series 78857 absent [single animap]",
		"239 S 1-2 -> tvdb series 78857 absent [single animap]",
		"239 S 3- -> tvdb series 78857 absent [single animap]",
		"239 C 1-30 -> tvdb series 78857 absent [single animap]",
		"239 C 31- -> tvdb series 78857 absent [single animap]",
		"239 T 1-2 -> tvdb series 78857 absent [single animap]",
		"239 T 3- -> tvdb series 78857 absent [single animap]",
		"239 P 1- -> tvdb series 78857 absent [single animap]",
		"239 O 1- -> tvdb series 78857 absent [single animap]",
	)
	wantLines(t, "add", effectiveSegments(eff, 11827, "tmdb"),
		"11827 R 1- -> tmdb series 46195 aired s0 21- 1:1 default [default anime-lists]",
		"11827 R 1-12 -> tmdb series 46195 aired s0 22-33 1:1 mapped [verified me]",
	)
	wantLines(t, "suppress kind", effectiveSegments(eff, 6327, "tvdb"),
		"6327 R 1-1 -> tvdb series 102261 aired s1 1-1 1:1 mapped [agreed animap+anime-lists]",
		"6327 R 2-2 -> tvdb series 102261 aired s1 2-2 1:1 default [default animap+anime-lists]",
		"6327 R 3-12 -> tvdb series 102261 aired s1 3-12 1:1 mapped [agreed animap+anime-lists]",
		"6327 R 13- -> tvdb series 102261 aired s1 13- 1:1 default [default anime-lists]",
	)
	wantLines(t, "suppress inside a 3:1 segment drops it whole", effectiveSegments(eff, 422, "tvdb"),
		"422 R 4- -> tvdb series 70863 aired s0 4- 1:1 default [default anime-lists]",
		"422 T 1-1 -> tvdb series 70863 absent [single animap]",
	)
	wantLines(t, "override warnings", eff.Warnings,
		`override 4: unknown action "pin" ignored`,
		`override 5: needs an AID and a provider, ignored`,
		`override 6: segment for aid 6 tvdb R 1-0 is outside the override or malformed, ignored`,
	)

	ix := NewIndex(eff)
	wantLines(t, "verified lookup", matchStrings(ix.FromProvider("tvdb", "78857", 9, 4)), "239 R103 part 1/1 [mapped verified]")
	wantLines(t, "replaced lookup", matchStrings(ix.FromProvider("tvdb", "78857", 3, 20)))
	for _, s := range eff.Segments {
		if s.Confidence == ConfVerified && s.Origin != OriginOverride {
			t.Errorf("verified segment with origin %q", s.Origin)
		}
	}
}

func TestToProvider(t *testing.T) {
	_, ix := fixtureIndex(t)
	type tc struct {
		name               string
		ref                domain.EpisodeRef
		provider, ordering string
		want               []string
	}
	for _, c := range []tc{
		{"Naruto 103, both orderings", ref(239, "R", 103), "tvdb", "", []string{
			"tvdb 78857 absolute 103 [default default]",
			"tvdb 78857 aired s3e20 [mapped agreed]",
		}},
		{"Naruto 103, aired", ref(239, "R", 103), "tvdb", OrderingAired, []string{"tvdb 78857 aired s3e20 [mapped agreed]"}},
		{"Naruto 220, last episode", ref(239, "R", 220), "tvdb", OrderingAired, []string{"tvdb 78857 aired s5e41 [mapped agreed]"}},
		// AniDB lists no regular 221: aired, it lands nowhere.
		{"Naruto 221, absolute only", ref(239, "R", 221), "tvdb", "", []string{
			"tvdb 78857 absolute 221 [default default]",
			"tvdb 78857 [absent single]",
		}},
		{"Shippuden 222 on TVDB", ref(4880, "R", 222), "tvdb", OrderingAired, []string{"tvdb 79824 aired s10e26 [mapped single]"}},
		{"Shippuden 222 on TMDB", ref(4880, "R", 222), "tmdb", OrderingAired, []string{"tmdb 31910 aired s11e1 [mapped single]"}},
		{"Shippuden special is absent", ref(4880, "S", 1), "tvdb", "", []string{"tvdb 79824 [absent single]"}},
		{"Bakemonogatari special as a regular episode", ref(6327, "S", 2), "tvdb", "", []string{"tvdb 102261 aired s1e14 ids=1327321 [mapped agreed]"}},
		{"Nekomonogatari 1 is four episodes", ref(9453, "R", 1), "tvdb", "", []string{
			"tvdb 102261 aired s0e3,s0e4,s0e5,s0e6 ids=4450835,4450836,4450837,4450838 [mapped agreed]",
		}},
		{"Nekomonogatari 3", ref(9453, "R", 3), "tvdb", "", []string{"tvdb 102261 aired s0e4 ids=4450836 [mapped agreed]"}},
		{"Koyomimonogatari 12", ref(11827, "R", 12), "tvdb", "", []string{"tvdb 102261 aired s0e32 ids=5484980 [mapped agreed]"}},
		{"Koyomimonogatari 12 on TMDB", ref(11827, "R", 12), "tmdb", "", []string{"tmdb 46195 aired s0e32 [default default]"}},
		{"UBW prologue", ref(9977, "R", 1), "tvdb", "", []string{"tvdb 278626 aired s0e1 ids=4800275 [mapped agreed]"}},
		{"UBW 2", ref(9977, "R", 2), "tvdb", "", []string{"tvdb 278626 aired s1e1 [mapped agreed]"}},
		{"UBW second cour 1", ref(10760, "R", 1), "tvdb", "", []string{"tvdb 278626 aired s1e13 [mapped agreed]"}},
		{"UBW second cour 13", ref(10760, "R", 13), "tvdb", "", []string{"tvdb 278626 aired s1e25 [mapped agreed]"}},
		{"Requiem part 2 of a 3:1", ref(422, "R", 2), "tvdb", "", []string{"tvdb 70863 aired s0e1 ids=355666 [mapped agreed]"}},
		{"movie, positional", ref(7439, "R", 2), "", "", []string{
			"imdb tt2048804 entry 1 [mapped single]",
			"tmdb 73530 entry 1 [mapped single]",
		}},
		{"movie, every episode", ref(900003, "R", 7), "tmdb", "", []string{"tmdb 424242 entry 1 [mapped single]"}},
		{"absent, two sources", ref(249, "S", 2), "tvdb", "", []string{"tvdb 349691 [absent agreed]"}},
		{"absent in a range row", ref(23, "S", 4), "tvdb", "", []string{"tvdb 76885 [absent single]"}},
		{"trailer at 201", ref(1431, "T", 1), "tvdb", "", []string{"tvdb 79032 aired s0e1 [mapped single]"}},
		{"credit at 102", ref(1431, "C", 2), "tvdb", "", []string{"tvdb 79032 aired s0e4 [mapped single]"}},
		{"other at 401", ref(1431, "O", 1), "tvdb", "", []string{"tvdb 79032 aired s0e2 [mapped single]"}},
		{"one special, six episodes", ref(9409, "S", 1), "tvdb", "", []string{
			"tvdb 254653 aired s0e19,s0e20,s0e21,s0e22,s0e23,s0e24 [mapped single]",
		}},
		{"Owarimonogatari 2 is three episodes", ref(13033, "R", 2), "tvdb", "", []string{
			"tvdb 102261 aired s5e5,s5e6,s5e7 ids=6277745,6277744,6253482 [mapped conflict]",
		}},
		{"special under another series", ref(153, "S", 1), "tvdb", "", []string{"tvdb 330514 aired s0e1 ids=8121285 [mapped single]"}},
		{"AniList entry part", ref(2400, "R", 20), "anilist", "", []string{"anilist 395 entry 7 [mapped single]"}},
		{"combined AniList entry", ref(4168, "R", 3), "anilist", "", []string{"anilist 2269 entry 0 [mapped single]"}},
		{"negative offset leaves episode 1 out", ref(1497, "R", 1), "tvdb", "", nil},
		{"negative offset, episode 2", ref(1497, "R", 2), "tvdb", "", []string{"tvdb 81341 aired s0e1 [default default]"}},
		{"unknown anime", ref(1, "R", 1), "", "", nil},
		{"kind without rows", ref(249, "P", 1), "", "", nil},
		{"kind AniDB does not list", ref(239, "P", 1), "", "", []string{"tvdb 78857 [absent single]"}},
		{"unnamed within last", ref(13033, "O", 4), "tvdb", "", []string{"tvdb 102261 [absent single]"}},
		{"episode zero", ref(239, "R", 0), "", "", nil},
	} {
		wantLines(t, c.name, targetStrings(ix.ToProvider(c.ref, c.provider, c.ordering)), c.want...)
	}

	// The full shape of one result.
	got := ix.ToProvider(ref(9453, "R", 1), "tvdb", OrderingAired)
	if len(got) != 1 {
		t.Fatalf("got %d targets", len(got))
	}
	wantEps := []domain.ProviderEpisode{
		{Provider: "tvdb", ExternalID: "102261", Ordering: "aired", Season: 0, Number: 3},
		{Provider: "tvdb", ExternalID: "102261", Ordering: "aired", Season: 0, Number: 4},
		{Provider: "tvdb", ExternalID: "102261", Ordering: "aired", Season: 0, Number: 5},
		{Provider: "tvdb", ExternalID: "102261", Ordering: "aired", Season: 0, Number: 6},
	}
	if !reflect.DeepEqual(got[0].Episodes, wantEps) {
		t.Errorf("episodes = %+v", got[0].Episodes)
	}
	if s := got[0].Segment; s.SrcPerStep != 1 || s.TgtPerStep != 4 || s.Source != SourceAnimap || s.TgtStart != 3 || s.TgtEnd != 6 {
		t.Errorf("segment = %+v", s)
	}
}

func TestFromProvider(t *testing.T) {
	_, ix := fixtureIndex(t)
	type tc struct {
		name           string
		provider, id   string
		season, number int
		want           []string
	}
	for _, c := range []tc{
		{"Naruto S01E03", "tvdb", "78857", 1, 3, []string{"239 R3 part 1/1 [mapped agreed]"}},
		{"Naruto S03E20", "tvdb", "78857", 3, 20, []string{"239 R103 part 1/1 [mapped agreed]"}},
		{"Naruto S05E41", "tvdb", "78857", 5, 41, []string{"239 R220 part 1/1 [mapped agreed]"}},
		{"Naruto S05E42 does not exist", "tvdb", "78857", 5, 42, nil},
		{"Naruto on TMDB, inherited", "tmdb", "46260", 3, 20, []string{"239 R103 part 1/1 [default default]"}},
		{"Shippuden TVDB S10E26", "tvdb", "79824", 10, 26, []string{"4880 R222 part 1/1 [mapped single]"}},
		{"Shippuden TMDB S10E26 does not exist", "tmdb", "31910", 10, 26, nil},
		{"Shippuden TMDB S11E01", "tmdb", "31910", 11, 1, []string{"4880 R222 part 1/1 [mapped single]"}},
		// The open default of regular episodes runs past episode 12 and
		// would claim S01E13; the anime is known to end at 12, so it yields.
		{"Bakemonogatari S01E13 is special 1", "tvdb", "102261", 1, 13, []string{"6327 S1 part 1/1 [mapped agreed]"}},
		{"Bakemonogatari S00E01 is special 4", "tvdb", "102261", 0, 1, []string{"6327 S4 part 1/1 [mapped agreed]"}},
		// One-to-many: S00E04 is the second quarter of Nekomonogatari 1 and
		// all of Nekomonogatari 3.
		{"Monogatari S00E03", "tvdb", "102261", 0, 3, []string{
			"9453 R1 part 1/4 [mapped agreed]",
			"9453 R2 part 1/1 [mapped agreed]",
		}},
		{"Monogatari S00E04", "tvdb", "102261", 0, 4, []string{
			"9453 R1 part 2/4 [mapped agreed]",
			"9453 R3 part 1/1 [mapped agreed]",
		}},
		{"Monogatari S00E06", "tvdb", "102261", 0, 6, []string{
			"9453 R1 part 4/4 [mapped agreed]",
			"9453 R5 part 1/1 [mapped agreed]",
		}},
		{"Kizumonogatari II", "tvdb", "102261", 0, 19, []string{"8357 R2 part 1/1 [mapped agreed]"}},
		{"Koyomimonogatari 1", "tvdb", "102261", 0, 21, []string{"11827 R1 part 1/1 [mapped agreed]"}},
		{"Koyomimonogatari 12", "tvdb", "102261", 0, 32, []string{"11827 R12 part 1/1 [mapped agreed]"}},
		// Two readings of one TVDB episode, in two AniDB episode types.
		{"Owarimonogatari S05E02", "tvdb", "102261", 5, 2, []string{
			"13033 R1 part 2/4 [mapped conflict]",
			"13033 O3 part 1/1 [mapped agreed]",
		}},
		{"Owarimonogatari S05E07", "tvdb", "102261", 5, 7, []string{
			"13033 R2 part 3/3 [mapped conflict]",
			"13033 O9 part 1/1 [mapped agreed]",
		}},
		{"UBW S00E01 is the prologue", "tvdb", "278626", 0, 1, []string{"9977 R1 part 1/1 [mapped agreed]"}},
		{"UBW S00E02 is the second cour's special", "tvdb", "278626", 0, 2, []string{"10760 S1 part 1/1 [mapped agreed]"}},
		{"UBW S01E12 ends the first cour", "tvdb", "278626", 1, 12, []string{"9977 R13 part 1/1 [mapped agreed]"}},
		{"UBW S01E13 starts the second", "tvdb", "278626", 1, 13, []string{"10760 R1 part 1/1 [mapped agreed]"}},
		{"UBW S01E25", "tvdb", "278626", 1, 25, []string{"10760 R13 part 1/1 [mapped agreed]"}},
		// Nothing but open tails: both are reported, neither is picked.
		{"UBW S01E26, past both cours", "tvdb", "278626", 1, 26, []string{
			"9977 R26 part 1/1 [default default]",
			"10760 R14 part 1/1 [default default]",
		}},
		// Many-to-one: three AniDB parts are one TVDB episode.
		{"Requiem", "tvdb", "70863", 0, 1, []string{"422 R1+R2+R3 part 1/1 [mapped agreed]"}},
		{"trailer", "tvdb", "79032", 0, 1, []string{"1431 T1 part 1/1 [mapped single]"}},
		{"other", "tvdb", "79032", 0, 2, []string{"1431 O1 part 1/1 [mapped single]"}},
		{"credit", "tvdb", "79032", 0, 5, []string{"1431 C3 part 1/1 [mapped single]"}},
		{"six episodes, one special", "tvdb", "254653", 0, 22, []string{"9409 S1 part 4/6 [mapped single]"}},
		{"special under another series", "tvdb", "330514", 0, 1, []string{"153 S1 part 1/1 [mapped single]"}},
		{"range with text", "tvdb", "76885", 0, 2, []string{"23 S1 part 1/1 [mapped single]"}},
		{"offset with text", "tvdb", "318893", 0, 3, []string{"12091 S2 part 1/1 [mapped single]"}},
		{"offset with text, the hole", "tvdb", "318893", 0, 2, nil},
		{"open range", "tvdb", "347734", 3, 5, []string{"14086 R24 part 1/1 [mapped single]"}},
		{"a movie ID is not a series", "tmdb", "73530", 0, 1, nil},
		{"unknown series", "tvdb", "1", 1, 1, nil},
	} {
		wantLines(t, c.name, matchStrings(ix.FromProvider(c.provider, c.id, c.season, c.number)), c.want...)
	}

	// The full shape of the many-to-one and one-to-many results.
	got := ix.FromProvider("tvdb", "70863", 0, 1)
	if len(got) != 1 || !reflect.DeepEqual(got[0].Refs, []domain.EpisodeRef{ref(422, "R", 1), ref(422, "R", 2), ref(422, "R", 3)}) ||
		got[0].PartIndex != 1 || got[0].PartCount != 1 || got[0].Segment.SrcPerStep != 3 {
		t.Errorf("many-to-one = %+v", got)
	}
	got = ix.FromProvider("tvdb", "102261", 0, 5)
	if len(got) != 2 || !reflect.DeepEqual(got[0].Refs, []domain.EpisodeRef{ref(9453, "R", 1)}) || got[0].PartIndex != 3 || got[0].PartCount != 4 ||
		!reflect.DeepEqual(got[1].Refs, []domain.EpisodeRef{ref(9453, "R", 4)}) || got[1].PartIndex != 1 || got[1].PartCount != 1 {
		t.Errorf("one-to-many = %+v", got)
	}
}

func TestFromAbsolute(t *testing.T) {
	_, ix := fixtureIndex(t)
	type tc struct {
		name         string
		provider, id string
		absolute     int
		want         []string
	}
	for _, c := range []tc{
		{"Naruto 103", "tvdb", "78857", 103, []string{"239 R103 part 1/1 [default default]"}},
		{"Shippuden 250", "tvdb", "79824", 250, []string{"4880 R250 part 1/1 [default default]"}},
		{"Shippuden 250 on TMDB", "tmdb", "31910", 250, []string{"4880 R250 part 1/1 [default default]"}},
		{"Dragon Ball Heroes 3, before any season row", "tvdb", "347734", 3, []string{"14086 R3 part 1/1 [default default]"}},
		// No absolute rows: walk the seasons.
		{"Boruto 200, one season", "tvdb", "321285", 200, []string{"12661 R200 part 1/1 [default derived]"}},
		{"Boruto 293", "tvdb", "321285", 293, []string{"12661 R293 part 1/1 [default derived]"}},
		{"Boruto 294, past the known end", "tvdb", "321285", 294, []string{"12661 R294 part 1/1 [default derived]"}},
		{"three seasons, first", "tvdb", "999010", 12, []string{"900010 R12 part 1/1 [mapped derived]"}},
		{"three seasons, second", "tvdb", "999010", 13, []string{"900010 R13 part 1/1 [mapped derived]"}},
		{"three seasons, third in another anime", "tvdb", "999010", 30, []string{"900011 R6 part 1/1 [mapped derived]"}},
		{"three seasons, last", "tvdb", "999010", 34, []string{"900011 R10 part 1/1 [mapped derived]"}},
		{"three seasons, past the end", "tvdb", "999010", 35, nil},
		// Season 1 of this series holds a first cour (1-12), a second cour
		// (13-25) and specials do not count: absolute 20 is S01E20.
		{"UBW 20", "tvdb", "278626", 20, []string{"10760 R8 part 1/1 [mapped derived]"}},
		// Monogatari has seasons 1 and 5 in the fixture and nothing between.
		{"gap in seasons", "tvdb", "102261", 20, nil},
		{"zero", "tvdb", "78857", 0, nil},
		{"unknown series", "tvdb", "1", 5, nil},
	} {
		wantLines(t, c.name, matchStrings(ix.FromAbsolute(c.provider, c.id, c.absolute)), c.want...)
	}
}

func TestFromEntryAndLinks(t *testing.T) {
	_, ix := fixtureIndex(t)
	wantLines(t, "positional movie", matchStrings(ix.FromEntry("tmdb", ObjMovie, "73530", 0)), "7439 R2 part 1/1 [mapped single]")
	wantLines(t, "imdb movie", matchStrings(ix.FromEntry("imdb", ObjMovie, "tt2423504", 0)), "7439 R3 part 1/1 [mapped single]")
	wantLines(t, "single movie, episode count unknown", matchStrings(ix.FromEntry("tmdb", ObjMovie, "424242", 0)), "900003 R1 part 1/1 [mapped single]")
	wantLines(t, "movie of three parts", matchStrings(ix.FromEntry("tmdb", ObjMovie, "39977", 0)), "422 R1+R2+R3 part 1/1 [mapped single]")
	wantLines(t, "imdb movie closed by Last", matchStrings(ix.FromEntry("imdb", ObjMovie, "tt0184872", 0)), "422 R1+R2+R3 part 1/1 [mapped single]")
	wantLines(t, "a series ID is not a movie", matchStrings(ix.FromEntry("tmdb", ObjMovie, "46195", 0)))
	wantLines(t, "AniList entry episode", matchStrings(ix.FromEntry("anilist", ObjAnime, "395", 7)), "2400 R20 part 1/1 [mapped single]")
	wantLines(t, "AniList entry episode out of range", matchStrings(ix.FromEntry("anilist", ObjAnime, "395", 14)))
	wantLines(t, "AniList special entry", matchStrings(ix.FromEntry("anilist", ObjAnime, "594", 0)), "239 S2 part 1/1 [mapped single]")
	wantLines(t, "combined AniList entry", matchStrings(ix.FromEntry("anilist", ObjAnime, "2269", 0)),
		"4165 R1 part 1/1 [mapped single]",
		"4168 R1 part 1/1 [mapped single]",
	)
	if got := ix.FromEntry("anilist", ObjAnime, "20", 0); len(got) != 1 || len(got[0].Refs) != 220 || got[0].Refs[219] != ref(239, "R", 220) {
		t.Errorf("whole AniList entry: %d matches", len(got))
	}

	for _, c := range []struct {
		provider, id string
		want         []int
	}{
		{"tvdb", "102261", []int{6327, 8357, 9453, 11827, 13033}},
		{"tvdb", "278626", []int{9977, 10760}},
		{"tvdb", "330514", []int{153}}, // by placement, not by link
		{"tmdb", "46195", []int{6327, 9453, 11827, 13033}},
		{"tmdb", "362584", []int{8357}},
		{"imdb", "tt5084198", []int{8357}},
		{"anilist", "2269", []int{4165, 4168}},
		{"mal", "27821", []int{9977}},
		{"tvdb", "nope", nil},
	} {
		if got := ix.AnimeByExternal(c.provider, c.id); !reflect.DeepEqual(got, c.want) && (len(got) != 0 || len(c.want) != 0) {
			t.Errorf("AnimeByExternal(%s, %s) = %v, want %v", c.provider, c.id, got, c.want)
		}
	}
	if got := ix.AnimeByExternalKind("tmdb", ObjMovie, "46195"); len(got) != 0 {
		t.Errorf("TMDB series ID matched as a movie: %v", got)
	}
	if got := ix.AnimeByExternalKind("tmdb", ObjSeries, "46195"); len(got) != 4 {
		t.Errorf("TMDB series by kind = %v", got)
	}

	want := []domain.AnimeLink{
		{Provider: "tvdb", ObjKind: "series", ExternalID: "278626", Source: SourceAnimeLists},
		{Provider: "tmdb", ObjKind: "series", ExternalID: "61415", Source: SourceAnimeLists},
		{Provider: "mal", ObjKind: "anime", ExternalID: "22297", Source: SourceAnimap},
		{Provider: "mal", ObjKind: "anime", ExternalID: "27821", Source: SourceAnimap},
		{Provider: "anilist", ObjKind: "anime", ExternalID: "19603", Source: SourceAnimap},
	}
	if got := ix.Links(9977); !reflect.DeepEqual(got, want) {
		t.Errorf("Links(9977) = %+v", got)
	}
	if got := ix.Links(1); got != nil {
		t.Errorf("Links(1) = %+v", got)
	}
}

// TestRoundTripFixtures is the property the real-data test also checks: every
// mapped 1:1 segment answers the same in both directions.
func TestRoundTripFixtures(t *testing.T) {
	eff, ix := fixtureIndex(t)
	n := 0
	for i := range eff.Segments {
		s := &eff.Segments[i].Segment
		if s.State != StateMapped || !linear(s) || s.ObjKind != ObjSeries {
			continue
		}
		end := s.SrcEnd
		if end == 0 {
			end = s.SrcStart
		}
		for ep := s.SrcStart; ep <= end; ep++ {
			r := ref(s.AID, s.Kind, ep)
			ok := false
			for _, tg := range ix.ToProvider(r, s.Provider, s.Ordering) {
				for _, pe := range tg.Episodes {
					var back []Match
					if pe.Ordering == OrderingAbsolute {
						back = ix.FromAbsolute(pe.Provider, pe.ExternalID, pe.Number)
					} else {
						back = ix.FromProvider(pe.Provider, pe.ExternalID, pe.Season, pe.Number)
					}
					if hasRef(back, r.AID, r.Kind, r.Number) {
						ok = true
					}
				}
			}
			if !ok {
				t.Errorf("round trip lost %d %s (%s)", r.AID, r.Label(), segString(s))
			}
			n++
		}
	}
	if n < 400 {
		t.Errorf("only %d episodes checked", n)
	}
}

// TestMergeAnimapAbsences checks how Animap's absences meet Anime-Lists'
// placements now that Animap ranks first: a stated absence, or an episode
// within last that no run names, beats a placement and is a conflict; an
// absence read from AniDB's episode list past last gives way to any
// placement without a conflict, and still answers where nothing else does.
func TestMergeAnimapAbsences(t *testing.T) {
	al, err := ParseAnimeLists(strings.NewReader(`<anime-list>
  <anime anidbid="900100" tvdbid="999100" defaulttvdbseason="1" episodeoffset="">
    <name>Synthetic</name>
    <mapping-list>
      <mapping anidbseason="0" tvdbseason="0">;1-5;2-6;3-7;</mapping>
    </mapping-list>
  </anime>
</anime-list>`))
	if err != nil {
		t.Fatal(err)
	}
	am, err := ParseAnimap(strings.NewReader(`{"version": 2, "anime": [
  {"anidb_id": 900100, "tvdb_id": 999100, "last": {"regular": 4, "special": 2}, "episodes_listed": true,
   "episodes": [
     {"kind": "regular", "start": 1, "end": 4, "anidb_episode_ids": [1, 2, 3, 4], "tvdb": [{"season": 1, "episode": 1}]},
     {"kind": "special", "start": 1, "end": 1, "anidb_episode_ids": [11], "tvdb": []}
   ]}
]}`))
	if err != nil {
		t.Fatal(err)
	}
	eff := Merge(al, am)
	wantLines(t, "segments", effectiveSegments(eff, 900100, "tvdb"),
		// Regular 1-4 agree; past last.regular Animap's list absence gives
		// way to Anime-Lists' open default, with no conflict.
		"900100 R 1-4 -> tvdb series 999100 aired s1 1-4 1:1 mapped [agreed animap+anime-lists]",
		"900100 R 5- -> tvdb series 999100 aired s1 5- 1:1 default [default anime-lists]",
		// Special 1 is stated to land nowhere and special 2 is within last
		// and named by no run: Animap wins both. Special 3 is past last on
		// a listed row: Anime-Lists' placement wins it.
		"900100 S 1-1 -> tvdb series 999100 absent [conflict animap]",
		"900100 S 2-2 -> tvdb series 999100 absent [conflict animap]",
		"900100 S 3-3 -> tvdb series 999100 aired s0 7-7 1:1 mapped [single anime-lists]",
		// Past every placement only Animap speaks: AniDB lists no special 4.
		"900100 S 4- -> tvdb series 999100 absent [single animap]",
		"900100 C 1- -> tvdb series 999100 absent [single animap]",
		"900100 T 1- -> tvdb series 999100 absent [single animap]",
		"900100 P 1- -> tvdb series 999100 absent [single animap]",
		"900100 O 1- -> tvdb series 999100 absent [single animap]",
	)
	var got []string
	for _, c := range eff.Conflicts {
		got = append(got, segString(&c.Winner)+" ["+c.Winner.Source+"] vs "+segString(&c.Loser)+" ["+c.Loser.Source+"]")
	}
	wantLines(t, "conflicts", got,
		"900100 S 1-1 -> tvdb series 999100 absent [animap] vs 900100 S 1-1 -> tvdb series 999100 aired s0 5-5 1:1 mapped [anime-lists]",
		"900100 S 2-2 -> tvdb series 999100 absent [animap] vs 900100 S 2-2 -> tvdb series 999100 aired s0 6-6 1:1 mapped [anime-lists]",
	)

	ix := NewIndex(eff)
	for _, c := range []struct {
		ref   domain.EpisodeRef
		state string
	}{
		{ref(900100, "R", 5), StateDefault},
		{ref(900100, "S", 2), StateAbsent},
		{ref(900100, "S", 3), StateMapped},
		{ref(900100, "S", 4), StateAbsent},
	} {
		if r := ix.ResolveEpisode(c.ref, "tvdb"); r.State != c.state {
			t.Errorf("%s: state %s, want %s", c.ref.Label(), r.State, c.state)
		}
	}
}
