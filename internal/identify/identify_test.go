package identify

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/parse"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func seg(aid int, kind domain.EpKind, s, e int, season, tgt int, conf string) mapping.EffectiveSegment {
	end := 0
	if e != 0 {
		end = tgt + (e - s)
	}
	return mapping.EffectiveSegment{Confidence: conf, Segment: domain.Segment{AID: aid, Kind: kind, SrcStart: s, SrcEnd: e,
		Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "100", Ordering: mapping.OrderingAired, Season: season, HasSeason: true,
		TgtStart: tgt, TgtEnd: end, SrcPerStep: 1, TgtPerStep: 1, State: mapping.StateMapped, Source: "test"}}
}

// fixture: TVDB series 100 holds
//
//	aid 1 "Long Show" (TV, 100 episodes): S1 = 1-35, S2 = 36-83, S3 = 84-100, plus an absolute ordering
//	aid 2 "Long Show Requiem" (Movie, 1 episode) at S00E05, rated "default"
//	aid 3 "Long Show Gaiden" (TV, 3 episodes, 5 specials): special 5 also at S00E05
//	aid 4 "Short Show" (TV, 12 episodes) on TVDB series 200, S1, rated "default"
func fixture() (*mapping.Index, *TitleIndex) {
	link := func(id string) []domain.AnimeLink {
		return []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: id}}
	}
	abs := seg(1, domain.KindRegular, 1, 0, 0, 1, mapping.ConfDefault)
	abs.Ordering, abs.HasSeason, abs.State = mapping.OrderingAbsolute, false, mapping.StateDefault
	short := seg(4, domain.KindRegular, 1, 0, 1, 1, mapping.ConfDefault)
	short.ExternalID, short.State = "200", mapping.StateDefault
	eff := &mapping.Effective{
		Anime: []domain.AnimeRecord{
			{AID: 1, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Long Show"}}, Last: map[domain.EpKind]int{"R": 100, "S": 2, "C": 4}, Links: link("100")},
			{AID: 2, Type: "Movie", Titles: []domain.Title{{Type: "main", Value: "Long Show Requiem"}}, Last: map[domain.EpKind]int{"R": 1}, Links: link("100")},
			{AID: 3, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Long Show Gaiden"}, {Type: "official", Lang: "en", Value: "The Lost Chapter"}}, Last: map[domain.EpKind]int{"R": 3, "S": 5}, Links: link("100")},
			{AID: 4, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Short Show (2020)"}}, Last: map[domain.EpKind]int{"R": 12}, Links: link("200")},
		},
		Segments: []mapping.EffectiveSegment{
			seg(1, domain.KindRegular, 1, 35, 1, 1, mapping.ConfAgreed),
			seg(1, domain.KindRegular, 36, 83, 2, 1, mapping.ConfAgreed),
			seg(1, domain.KindRegular, 84, 100, 3, 1, mapping.ConfSingle),
			abs,
			seg(2, domain.KindRegular, 1, 1, 0, 5, mapping.ConfDefault),
			seg(3, domain.KindSpecial, 5, 5, 0, 5, mapping.ConfSingle),
			short,
		},
	}
	return mapping.NewIndex(eff), NewTitleIndex(eff.Anime)
}

func input(release string, links ...string) Input {
	in := Input{}
	if release != "" {
		in.Release, in.HasRelease = parse.ParsePath(release), true
		if i := strings.LastIndexByte(release, '/'); i > 0 {
			in.ReleaseFolder = release[:i]
		}
	}
	for _, l := range links {
		in.Sources = append(in.Sources, Source{Path: l, Parsed: parse.ParsePath(l)})
	}
	return in
}

func refs(aid int, kind domain.EpKind, nums ...int) []domain.EpisodeRef {
	var out []domain.EpisodeRef
	for _, n := range nums {
		out = append(out, domain.EpisodeRef{AID: aid, Kind: kind, Number: n})
	}
	return out
}

const lib = "Long Show (2001) [tvdbid-100]/"

func sized(size int64, release string, links ...string) Input {
	in := input(release, links...)
	in.Size = size
	return in
}

func seq(from, to int) []int {
	var out []int
	for n := from; n <= to; n++ {
		out = append(out, n)
	}
	return out
}

func TestIdentify(t *testing.T) {
	ix, titles := fixture()
	cases := []struct {
		name       string
		in         Input
		opt        Options
		status     string
		tier       domain.Tier
		conf       float64
		reason     string
		refs       []domain.EpisodeRef
		candidates int // minimum number of candidate sets
		summary    string
		findings   int
		// sizeVerdict, when set, is the verdict the size_plausibility
		// evidence must have; when empty there must be no such evidence.
		sizeVerdict string
	}{
		{
			name:   "link and release agree",
			in:     input("[Grp] Long Show - 40 [720p]/[Grp] Long Show - 40 [720p].mkv", lib+"Season 02/Long Show (2001) - S02E05 - 040 - Title [HDTV-720p]-Grp.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(1, "R", 40), summary: "library link and release name agree",
		},
		{
			name:   "release written as SxxEyy agrees",
			in:     input("Long.Show.S03E02.1080p.WEB-Grp.mkv", lib+"Season 03/Long Show (2001) - S03E02 - 085 - Title.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(1, "R", 85),
		},
		{
			name:   "single source: the release name has no number",
			in:     input("a8f3e2c1d4b5a69788c0d1e2f3a4b5c6/a8f3e2c1d4b5a69788c0d1e2f3a4b5c6.mkv", lib+"Season 01/Long Show (2001) - S01E07 - 007 - Title.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.70, refs: refs(1, "R", 7), summary: "one name only",
		},
		{
			name:   "wrong link: Sonarr says S01E03 but the file is numbered 53",
			in:     input("Long.Show.v4.480p-Grp/Long.Show.053.v4.480p.DVD-Grp.mkv", lib+"Season 01/Long Show (2001) - S01E03 - 003 - Title [DVD v4]-Grp.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonPositionalConflict, candidates: 2, summary: "aid 1 ep 3 per",
		},
		{
			// One origin (the release name) plus a second, independent origin
			// (the right link) agree; the only dissenter is a library link.
			name: "wrong link next to the right link: the identity stands, the link is a finding",
			in: input("Long.Show.v4.480p-Grp/Long.Show.053.v4.480p.DVD-Grp.mkv",
				lib+"Season 01/Long Show (2001) - S01E03 - 003 - Title [DVD v4]-Grp.mkv",
				lib+"Season 02/Long Show (2001) - S02E18 - 053 - Other [DVD v4]-Grp.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.90, reason: ReasonSourceLinkConflict, refs: refs(1, "R", 53), candidates: 2,
			summary: "1 other library link(s) point at this file under another episode", findings: 1,
		},
		{
			// Nearest thing the rule must not read: two links agree with each
			// other and the release name is the dissenter. The file's own
			// name is in doubt, so a person decides.
			name: "two links agree against the release name: review",
			in: input("Long.Show.v4.480p-Grp/Long.Show.053.v4.480p.DVD-Grp.mkv",
				lib+"Season 01/Long Show (2001) - S01E03 - 003 - Title [DVD v4]-Grp.mkv",
				"copy/"+lib+"Season 01/Long Show (2001) - S01E03 - 003 - Title [DVD v4]-Grp.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonPositionalConflict, candidates: 2,
		},
		{
			name: "two wrong links next to the right one: two findings",
			in: input("Long.Show.v4.480p-Grp/Long.Show.053.v4.480p.DVD-Grp.mkv",
				lib+"Season 01/Long Show (2001) - S01E03 - 003 - Title [DVD v4]-Grp.mkv",
				lib+"Season 01/Long Show (2001) - S01E09 - 009 - Title [DVD v4]-Grp.mkv",
				lib+"Season 02/Long Show (2001) - S02E18 - 053 - Other [DVD v4]-Grp.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.90, reason: ReasonSourceLinkConflict, refs: refs(1, "R", 53), findings: 2,
		},
		{
			name: "a 294 MB file that both names call episodes 1-26 is implausible",
			in: sized(294<<20, "Long.Show.S01E001-E026.480p-Grp.mkv",
				lib+"Season 01/Long Show (2001) - S01E01-E26 - 001-026 - Title.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonImplausibleRange, summary: "too small to hold that range", sizeVerdict: VerdictConflicts,
		},
		{
			name: "the same names on a 12 GB file are plausible",
			in: sized(12<<30, "Long.Show.S01E001-E026.480p-Grp.mkv",
				lib+"Season 01/Long Show (2001) - S01E01-E26 - 001-026 - Title.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(1, "R", seq(1, 26)...), sizeVerdict: VerdictNeutral,
		},
		{
			// Three episodes is not "more than three": size is not consulted.
			name:   "a small three-episode file is not checked",
			in:     sized(30<<20, "[Grp] Long Show - 01 ~ 03 [720p].mkv", lib+"Season 01/Long Show (2001) - S01E01-E03 - 001-003 - Title.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(1, "R", 1, 2, 3),
		},
		{
			name: "the floor is configurable, and a negative floor turns the check off",
			in: sized(294<<20, "Long.Show.S01E001-E026.480p-Grp.mkv",
				lib+"Season 01/Long Show (2001) - S01E01-E26 - 001-026 - Title.mkv"),
			opt:    Options{MinBytesPerEpisode: -1},
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(1, "R", seq(1, 26)...),
		},
		{
			name:   "an unknown size is not judged",
			in:     input("Long.Show.S01E001-E026.480p-Grp.mkv", lib+"Season 01/Long Show (2001) - S01E01-E26 - 001-026 - Title.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(1, "R", seq(1, 26)...),
		},
		{
			name:   "multi-episode link and range in the release",
			in:     input("[Grp] Long Show - 01 ~ 03 [720p].mkv", lib+"Season 01/Long Show (2001) - S01E01-E03 - 001-003 - Title.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(1, "R", 1, 2, 3),
		},
		{
			name: "one file linked once per episode matches the release range",
			in: input("[Grp] Long Show - 01-02 [720p].mkv",
				lib+"Season 01/Long Show (2001) - S01E01 - 001 - A.mkv", lib+"Season 01/Long Show (2001) - S01E02 - 002 - B.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(1, "R", 1, 2), summary: "several links",
		},
		{
			name:   "credit file with an anidb tag lands on a credit episode",
			in:     input("Long Show [anidb-1]/[Grp] Long Show - NCOP2 [1080p].mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.70, refs: refs(1, "C", 2),
		},
		{
			name:   "special-kind file is never applied to a regular TV episode",
			in:     input("[Grp] Long Show - NCED1 [1080p].mkv", lib+"Season 01/Long Show (2001) - S01E04 - 004 - Title.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonPositionalConflict,
		},
		{
			name:   "OVA-marked release linked to a regular TV episode needs a person",
			in:     input("[Grp] Long Show - OVA [1080p].mkv", lib+"Season 01/Long Show (2001) - S01E01 - 001 - Title.mkv"),
			status: StatusReview, tier: domain.TierWeak,
		},
		{
			name:   "absent mapping: the season does not exist",
			in:     input("unnamed/unnamed.mkv", lib+"Season 09/Long Show (2001) - S09E01 - Title.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonUnmapped,
		},
		{
			name:   "two anime share S00E05 and nothing breaks the tie",
			in:     input("Some.Feature.Film.2005.1080p-Grp.mkv", lib+"Specials/Long Show (2001) - S00E05 - Feature.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonAmbiguousAnime, candidates: 2, summary: "[2 3]",
		},
		{
			// The release title is the series title plus a subtitle, and one
			// candidate anime carries that subtitle as a dataset title.
			name:   "a candidate's dataset title matches the release subtitle and breaks the tie",
			in:     input("Long.Show.The.Lost.Chapter.2005.1080p.BluRay-Grp.mkv", lib+"Specials/Long Show (2001) - S00E05 - Feature.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.70, refs: refs(3, "S", 5), summary: "matches a title of exactly one candidate anime ([3])",
		},
		{
			// Nearest thing it must not read: a subtitle that no candidate
			// carries. Word overlap is not a match.
			name:   "a subtitle no candidate carries leaves the tie",
			in:     input("Long.Show.Another.Chapter.2005.1080p.BluRay-Grp.mkv", lib+"Specials/Long Show (2001) - S00E05 - Feature.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonAmbiguousAnime, candidates: 2,
		},
		{
			name:   "title match breaks the tie, default mapping lowers confidence below the threshold",
			in:     input("Long Show Requiem (2005) [1080p]-Grp.mkv", lib+"Specials/Long Show (2001) - S00E05 - Feature.mkv"),
			status: StatusReview, tier: domain.TierInferred, conf: 0.60, reason: ReasonBelowThreshold, summary: `rated "default"`,
		},
		{
			name:   "the same file is applied when the threshold is lowered",
			in:     input("Long Show Requiem (2005) [1080p]-Grp.mkv", lib+"Specials/Long Show (2001) - S00E05 - Feature.mkv"),
			opt:    Options{AutoThreshold: 0.55},
			status: StatusAuto, tier: domain.TierInferred, conf: 0.60, refs: refs(2, "R", 1),
		},
		{
			name:   "a release marked Movie agrees with the link on the movie anime",
			in:     input("Long Show Movie (2005) [1080p]-Grp.mkv", lib+"Specials/Long Show (2001) - S00E05 - Feature.mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.95, refs: refs(2, "R", 1),
		},
		{
			name:   "no tag: title match with trailing year removed, default segment agreed by both readings",
			in:     input("[Grp] Short Show - 05 [1080p].mkv"),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.70, refs: refs(4, "R", 5),
		},
		{
			name:   "a title that no dataset anime carries",
			in:     input("[Grp] Unknown Thing - 05 [1080p].mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonUnknownAnime, summary: `"Unknown Thing"`,
		},
		{
			name:   "no title, no tag: nothing names an anime",
			in:     input("05.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonNoAnime,
		},
		{
			name:   "anime known, no number anywhere",
			in:     input("Long Show [anidb-1]/extras.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonNoNumber,
		},
		{
			name:   "number past the end of the anime is not a real episode",
			in:     input("Long Show [anidb-1]/[Grp] Long Show - 150.mkv"),
			status: StatusReview, tier: domain.TierWeak, reason: ReasonUnmapped,
		},
		{
			name: "rule: ignore a release folder",
			in: func() Input {
				in := input("Samples/sample.mkv", lib+"Season 01/Long Show (2001) - S01E01 - 001 - A.mkv")
				in.Rules = []Rule{{ScopeKind: "release_folder", ScopeValue: "Samples", Action: "ignore"}}
				return in
			}(),
			status: StatusIgnored, tier: domain.TierWeak, reason: ReasonRuleIgnore,
		},
		{
			name: "rule: assign anime and offset by title and group",
			in: func() Input {
				in := input("[Grp] Mystery Show - 105 [1080p].mkv")
				in.Rules = []Rule{
					{ScopeKind: "title_group", ScopeValue: ScopeTitleGroup("Mystery Show", "Grp"), Action: "assign_anime", AID: 4},
					{ScopeKind: "title_group", ScopeValue: ScopeTitleGroup("Mystery Show", "Grp"), Action: "offset", Offset: -100},
				}
				return in
			}(),
			status: StatusAuto, tier: domain.TierInferred, conf: 0.70, refs: refs(4, "R", 5),
		},
		{
			name: "external index match is verified and outranks the names",
			in: func() Input {
				in := input("Long.Show.053.v4-Grp.mkv", lib+"Season 01/Long Show (2001) - S01E03 - 003 - Title.mkv")
				in.External = &ExternalMatch{Provider: "test-index", FID: 77, ED2K: "abc", Size: 1, Refs: refs(1, "R", 53)}
				return in
			}(),
			status: StatusAuto, tier: domain.TierVerified, conf: 1, refs: refs(1, "R", 53),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := Identify(c.in, ix, titles, c.opt)
			if res.Status != c.status || res.Tier != c.tier {
				t.Fatalf("status/tier = %s/%s, want %s/%s\nsummary: %s", res.Status, res.Tier, c.status, c.tier, res.Summary)
			}
			if len(res.SourceFindings) != c.findings {
				t.Errorf("source findings = %+v, want %d", res.SourceFindings, c.findings)
			}
			for _, f := range res.SourceFindings {
				if f.Kind != FindingWrongLink || len(f.Claims) != 1 || f.Claims[0].Number == 53 || !reflect.DeepEqual(f.Is, res.Refs) || !strings.HasPrefix(f.Link, lib) {
					t.Errorf("finding: %+v", f)
				}
			}
			sizeVerdict := ""
			for _, e := range res.Evidence {
				if e.Kind == KindSizePlausibility {
					sizeVerdict = e.Verdict
				}
			}
			if sizeVerdict != c.sizeVerdict {
				t.Errorf("size_plausibility verdict = %q, want %q", sizeVerdict, c.sizeVerdict)
			}
			if c.reason != res.Reason && (c.reason != "" || res.Status == StatusAuto) {
				t.Errorf("reason = %q, want %q\nsummary: %s", res.Reason, c.reason, res.Summary)
			}
			if c.conf != 0 && res.Confidence != c.conf {
				t.Errorf("confidence = %v, want %v\nsummary: %s", res.Confidence, c.conf, res.Summary)
			}
			if c.status == StatusAuto && !reflect.DeepEqual(res.Refs, c.refs) {
				t.Errorf("refs = %v, want %v", res.Refs, c.refs)
			}
			if c.status != StatusAuto && len(res.Refs) != 0 {
				t.Errorf("a %s result must not carry refs: %v", res.Status, res.Refs)
			}
			if len(res.Candidates) < c.candidates {
				t.Errorf("candidates = %d, want at least %d: %+v", len(res.Candidates), c.candidates, res.Candidates)
			}
			if res.Summary == "" || !strings.Contains(res.Summary, c.summary) {
				t.Errorf("summary %q does not contain %q", res.Summary, c.summary)
			}
			for _, e := range res.Evidence {
				if e.Verdict != VerdictSupports && e.Verdict != VerdictConflicts && e.Verdict != VerdictNeutral {
					t.Errorf("evidence %s has verdict %q", e.Kind, e.Verdict)
				}
				if e.Kind == KindReleaseTags && e.Verdict != VerdictNeutral {
					t.Errorf("release tags must stay neutral, got %s", e.Verdict)
				}
			}
			// Pure function: the same input gives the same decision.
			if again := Identify(c.in, ix, titles, c.opt); again.Hash() != res.Hash() {
				t.Errorf("not deterministic: %s vs %s", again.Hash(), res.Hash())
			}
		})
	}
}

func TestWrongLinkShowsBothCandidatesWithEvidence(t *testing.T) {
	ix, titles := fixture()
	res := Identify(input("Long.Show.v4.480p-Grp/Long.Show.053.v4.480p.DVD-Grp.mkv",
		lib+"Season 01/Long Show (2001) - S01E03 - 003 - Title [DVD v4]-Grp.mkv"), ix, titles, Options{})
	if len(res.Candidates) != 2 {
		t.Fatalf("candidates: %+v", res.Candidates)
	}
	if !reflect.DeepEqual(res.Candidates[0].Refs, refs(1, "R", 3)) || !reflect.DeepEqual(res.Candidates[1].Refs, refs(1, "R", 53)) {
		t.Errorf("candidate refs: %+v", res.Candidates)
	}
	if len(res.Candidates[0].SupportedBy) != 2 || !strings.Contains(res.Candidates[1].SupportedBy[0], KindReleaseNumbering) {
		t.Errorf("supporters: %+v", res.Candidates)
	}
	conflicts := 0
	for _, e := range res.Evidence {
		if e.Verdict == VerdictConflicts {
			conflicts++
		}
		if e.Kind == KindReleaseTags && e.Detail["version"] != 4 {
			t.Errorf("version tag not recorded: %+v", e.Detail)
		}
	}
	if conflicts != 3 {
		t.Errorf("want library_numbering, library_absolute and release_numbering marked as conflicting, got %d", conflicts)
	}
}

func TestTitleIndex(t *testing.T) {
	_, titles := fixture()
	cases := []struct {
		title, stage string
		aids         []int
	}{
		{"Long Show", "exact", []int{1}},
		{"LONG  show!", "exact", []int{1}},
		{"Long Show Season 2", "stripped", []int{1}},
		{"Short Show", "stripped", []int{4}},
		{"Short Show (2020)", "exact", []int{4}},
		{"Nothing", "", nil},
	}
	for _, c := range cases {
		m := titles.Lookup(c.title)
		if m.Stage != c.stage || !reflect.DeepEqual(m.AIDs, c.aids) {
			t.Errorf("Lookup(%q) = %q %v, want %q %v", c.title, m.Stage, m.AIDs, c.stage, c.aids)
		}
	}
}

// TestWrongLinkFindingNamesTheLink checks what a finding records, and that
// the dissenting link's evidence is marked as conflicting while the claim
// itself is applied.
func TestWrongLinkFindingNamesTheLink(t *testing.T) {
	ix, titles := fixture()
	wrong := lib + "Season 01/Long Show (2001) - S01E03 - 003 - Title [DVD v4]-Grp.mkv"
	res := Identify(input("Long.Show.v4.480p-Grp/Long.Show.053.v4.480p.DVD-Grp.mkv", wrong,
		lib+"Season 02/Long Show (2001) - S02E18 - 053 - Other [DVD v4]-Grp.mkv"), ix, titles, Options{})
	if len(res.SourceFindings) != 1 {
		t.Fatalf("findings: %+v (%s)", res.SourceFindings, res.Summary)
	}
	f := res.SourceFindings[0]
	if f.Link != wrong || !reflect.DeepEqual(f.Claims, refs(1, "R", 3)) || !reflect.DeepEqual(f.Is, refs(1, "R", 53)) {
		t.Errorf("finding: %+v", f)
	}
	conflicts, supports := 0, 0
	for _, e := range res.Evidence {
		if !e.positional {
			continue
		}
		switch {
		case e.Verdict == VerdictConflicts && e.Provenance == "link:"+wrong:
			conflicts++
		case e.Verdict == VerdictSupports:
			supports++
		default:
			t.Errorf("evidence %s %s has verdict %s", e.Kind, e.Provenance, e.Verdict)
		}
	}
	if conflicts != 2 || supports != 3 {
		t.Errorf("verdicts: %d conflicting, %d supporting; want 2 and 3", conflicts, supports)
	}
	// Raising the threshold above 0.90 sends it to review and drops the
	// finding: a finding exists only next to an applied claim.
	high := Identify(input("Long.Show.v4.480p-Grp/Long.Show.053.v4.480p.DVD-Grp.mkv", wrong,
		lib+"Season 02/Long Show (2001) - S02E18 - 053 - Other [DVD v4]-Grp.mkv"), ix, titles, Options{AutoThreshold: 0.95})
	if high.Status != StatusReview || high.Reason != ReasonBelowThreshold || len(high.SourceFindings) != 0 {
		t.Errorf("above the threshold: %s %s %+v", high.Status, high.Reason, high.SourceFindings)
	}
}

// Two episodes of one anime behind one provider episode are two readings.
func TestSeveralEpisodesBehindOneProviderEpisode(t *testing.T) {
	ix, titles := func() (*mapping.Index, *TitleIndex) {
		eff := &mapping.Effective{
			Anime: []domain.AnimeRecord{{AID: 1, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Long Show"}}, Last: map[domain.EpKind]int{"R": 100, "S": 9},
				Links: []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "100"}}}},
			Segments: []mapping.EffectiveSegment{
				seg(1, domain.KindSpecial, 3, 3, 0, 5, mapping.ConfAgreed),
				seg(1, domain.KindSpecial, 7, 7, 0, 5, mapping.ConfAgreed),
				seg(1, domain.KindSpecial, 8, 8, 0, 6, mapping.ConfAgreed),
			},
		}
		return mapping.NewIndex(eff), NewTitleIndex(eff.Anime)
	}()
	for link, want := range map[string][][]domain.EpisodeRef{
		lib + "Specials/Long Show (2001) - S00E05 - Feature.mkv":     {refs(1, "S", 3), refs(1, "S", 7)},
		lib + "Specials/Long Show (2001) - S00E05-E06 - Feature.mkv": {refs(1, "S", 3, 8), refs(1, "S", 7, 8)},
	} {
		res := Identify(input("", link), ix, titles, Options{})
		var got [][]domain.EpisodeRef
		for _, c := range res.Candidates {
			got = append(got, c.Refs)
		}
		if res.Status != StatusReview || res.Reason != ReasonAmbiguousEpisode || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %s/%s candidates %v, want %v\n%s", link, res.Status, res.Reason, got, want, res.Summary)
		}
	}
}

// A long range with alternatives everywhere stays bounded and ambiguous.
func TestCombineIsBounded(t *testing.T) {
	per := make([][]alt, 30)
	for i := range per {
		per[i] = []alt{{refs: refs(1, "S", 2*i+1)}, {refs: refs(1, "S", 2*i+2)}}
	}
	if got := combine("x", per); len(got) != maxCombinations || len(got[0].Refs) != len(per) {
		t.Errorf("%d readings", len(got))
	}
}
