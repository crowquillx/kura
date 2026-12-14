package identify

import (
	"reflect"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
)

// seasonFixture: TVDB series 300 holds two AniDB anime of one franchise.
//
//	aid 10 "Saga (2015)" (TV, 25 episodes): S1 = 1-25
//	aid 11 "Saga: Dust Dance" (TV, 8 episodes): S2 = 1-8
func seasonFixture() (*mapping.Index, *TitleIndex) {
	link := []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "300"}}
	s1 := seg(10, domain.KindRegular, 1, 25, 1, 1, mapping.ConfAgreed)
	s2 := seg(11, domain.KindRegular, 1, 8, 2, 1, mapping.ConfAgreed)
	s1.ExternalID, s2.ExternalID = "300", "300"
	eff := &mapping.Effective{
		Anime: []domain.AnimeRecord{
			{AID: 10, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Saga (2015)"}}, Last: map[domain.EpKind]int{"R": 25, "C": 2}, Links: link},
			{AID: 11, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Saga: Dust Dance"}}, Last: map[domain.EpKind]int{"R": 8, "C": 2}, Links: link},
		},
		Segments: []mapping.EffectiveSegment{s1, s2},
	}
	return mapping.NewIndex(eff), NewTitleIndex(eff.Anime)
}

// TestStatedSeasonAgainstTitle: a name whose title is the franchise's and
// whose season is a later anime's contradicts itself. Neither the title
// nor the search context picks the reading that ignores the season.
func TestStatedSeasonAgainstTitle(t *testing.T) {
	ix, titles := seasonFixture()
	folder := "[G] Saga (Complete) [BD][1080p]/"
	cases := []struct {
		name, release string
		context       int
		status        string
		reason        string
		refs          []domain.EpisodeRef
	}{
		{name: "season 2 beside a plain number: review", release: folder + "[G] S2 - 02 - Name [BD][1080p].mkv",
			status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "the search context does not decide it either", release: folder + "[G] S2 - 02 - Name [BD][1080p].mkv", context: 10,
			status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "season 1 agrees with the title", release: folder + "[G] S1 - 02 - Name [BD][1080p].mkv",
			status: StatusAuto, refs: refs(10, "R", 2)},
		{name: "no season: the title decides", release: "[G] Saga - 02 [1080p].mkv",
			status: StatusAuto, refs: refs(10, "R", 2)},
		{name: "SxxEyy reads the season only", release: "[G] Saga - S02E02 [1080p].mkv",
			status: StatusAuto, refs: refs(11, "R", 2)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := input(tc.release)
			if tc.context > 0 {
				in.Context = &Context{AID: tc.context}
			}
			res := Identify(in, ix, titles, Options{})
			if res.Status != tc.status || res.Reason != tc.reason || (tc.refs != nil && !reflect.DeepEqual(res.Refs, tc.refs)) {
				t.Fatalf("%s/%s %v: %s", res.Status, res.Reason, res.Refs, res.Summary)
			}
		})
	}
}

// TestRuleKeepsToItsSeason: a pack holds "S1 - NN" and "S2 - NN" in one
// folder. A rule remembered from a season 2 file pins the sequel for the
// season 2 files and leaves the season 1 files alone; a rule without a
// season pins every file, the old behaviour, which put season 1's files
// into the sequel.
func TestRuleKeepsToItsSeason(t *testing.T) {
	ix, titles := seasonFixture()
	dir := "[G] Saga (Complete) [BD][1080p]"
	s2 := Rule{ScopeKind: "release_folder", ScopeValue: dir, Action: "assign_anime", AID: 11, HasSeason: true, Season: 2}
	any := Rule{ScopeKind: "release_folder", ScopeValue: dir, Action: "assign_anime", AID: 11}
	cases := []struct {
		name, file string
		rule       Rule
		status     string
		refs       []domain.EpisodeRef
	}{
		{name: "season 2 file follows the season 2 rule", file: "[G] S2 - 02 - Name [BD][1080p].mkv", rule: s2,
			status: StatusAuto, refs: refs(11, "R", 2)},
		{name: "season 1 file ignores the season 2 rule", file: "[G] S1 - 02 - Name [BD][1080p].mkv", rule: s2,
			status: StatusAuto, refs: refs(10, "R", 2)},
		{name: "season 1 episode past the sequel's end stays matched", file: "[G] S1 - 12 - Name [BD][1080p].mkv", rule: s2,
			status: StatusAuto, refs: refs(10, "R", 12)},
		{name: "a file that states no season is covered", file: "[G] Saga - 02 [BD][1080p].mkv", rule: s2,
			status: StatusAuto, refs: refs(11, "R", 2)},
		{name: "a rule without a season covers season 1 too", file: "[G] S1 - 02 - Name [BD][1080p].mkv", rule: any,
			status: StatusAuto, refs: refs(11, "R", 2)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := input(dir + "/" + tc.file)
			in.Rules = []Rule{tc.rule}
			res := Identify(in, ix, titles, Options{})
			if res.Status != tc.status || !reflect.DeepEqual(res.Refs, tc.refs) {
				t.Fatalf("%s/%s %v: %s", res.Status, res.Reason, res.Refs, res.Summary)
			}
		})
	}
}

// TestStatedSeasonHints: on a season split, a hint may pick the reading that
// follows the stated season (a catalogue that files this exact file under
// that anime, or a search made for it), never the one that ignores it.
func TestStatedSeasonHints(t *testing.T) {
	ix, titles := seasonFixture()
	const name = "[G] Saga S2 [BD][1080p]/[G] Saga S2 - 02 [BD][1080p].mkv"
	const size = 3_000_000_000
	seadex := func(aids ...int) []ManifestEntry {
		return []ManifestEntry{{Provider: "seadex", Name: "[G] Saga S2 - 02 [BD][1080p].mkv", Size: size, AIDs: aids, Note: "best"}}
	}
	cases := []struct {
		name     string
		context  int
		manifest []ManifestEntry
		status   string
		reason   string
		refs     []domain.EpisodeRef
	}{
		{name: "a search for the season's anime picks it", context: 11, status: StatusAuto, refs: refs(11, "R", 2)},
		{name: "a catalogue filing the file under the season's anime picks it", manifest: seadex(11), status: StatusAuto, refs: refs(11, "R", 2)},
		{name: "a search for the title's anime does not", context: 10, status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "a catalogue filing it under the title's anime does not", manifest: seadex(10), status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "a catalogue naming both does not", manifest: seadex(10, 11), status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "the catalogue against the search: the season's reading", context: 10, manifest: seadex(11), status: StatusAuto, refs: refs(11, "R", 2)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := input(name)
			in.Size, in.Manifest = size, tc.manifest
			if tc.context > 0 {
				in.Context = &Context{AID: tc.context}
			}
			res := Identify(in, ix, titles, Options{})
			if res.Status != tc.status || res.Reason != tc.reason || (tc.refs != nil && !reflect.DeepEqual(res.Refs, tc.refs)) {
				t.Fatalf("%s/%s %v: %s", res.Status, res.Reason, res.Refs, res.Summary)
			}
		})
	}
}

// TestStatedSeasonCredits: a credit names no provider number, but the
// season it states belongs to an anime. "S2 - NCOP 01" under the
// franchise title is not the first anime's credit: a catalogue or search
// for the second anime settles it, nothing else does. A credit of the
// title's own season keeps the title.
func TestStatedSeasonCredits(t *testing.T) {
	ix, titles := seasonFixture()
	const dir = "[G] Saga S2 [BD][1080p]/"
	const size = 100_000_000
	cases := []struct {
		name, file string
		dir        string
		manifest   []int
		status     string
		reason     string
		refs       []domain.EpisodeRef
	}{
		{name: "season 2 credit with the catalogue for season 2", file: "[G] Saga S2 - NCOP 01 [BD][1080p].mkv", manifest: []int{11},
			status: StatusAuto, refs: refs(11, "C", 1)},
		{name: "season 2 credit without a hint: review, not the first anime", file: "[G] Saga S2 - NCOP 01 [BD][1080p].mkv",
			status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "season 1 credit: the title decides", file: "[G] Saga S1 - NCOP 01 [BD][1080p].mkv",
			status: StatusAuto, refs: refs(10, "C", 1)},
		{name: "credit in a folder that states the season", file: "[G] Saga - NCOP 01 [BD][1080p].mkv",
			status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "credit with no season anywhere: the title decides", dir: "[G] Saga [BD][1080p]/", file: "[G] Saga - NCOP 01 [BD][1080p].mkv",
			status: StatusAuto, refs: refs(10, "C", 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			folder := dir
			if tc.dir != "" {
				folder = tc.dir
			}
			in := input(folder + tc.file)
			in.Size = size
			if tc.manifest != nil {
				in.Manifest = []ManifestEntry{{Provider: "seadex", Name: tc.file, Size: size, AIDs: tc.manifest}}
			}
			res := Identify(in, ix, titles, Options{})
			if res.Status != tc.status || res.Reason != tc.reason || (tc.refs != nil && !reflect.DeepEqual(res.Refs, tc.refs)) {
				t.Fatalf("%s/%s %v: %s", res.Status, res.Reason, res.Refs, res.Summary)
			}
		})
	}
}
