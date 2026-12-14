package identify

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

func anidbEvidence(res Result) *Evidence {
	for i := range res.Evidence {
		if res.Evidence[i].Kind == KindAniDBFile {
			return &res.Evidence[i]
		}
	}
	return nil
}

// TestAniDBFileRecord covers what an AniDB file record, found for the
// file's exact size and a hash an index supplied, does to a claim.
func TestAniDBFileRecord(t *testing.T) {
	ix, titles := fixture()
	match := func(deprecated bool, eps ...ExternalEpisode) *ExternalMatch {
		m := &ExternalMatch{Provider: "anidb-udp", FID: 9900001, ED2K: "0123456789ABCDEF0123456789ABCDEF", Size: 500_000_000, Deprecated: deprecated, Episodes: eps}
		for _, e := range eps {
			m.Refs = append(m.Refs, e.Ref)
		}
		return m
	}
	ep := func(aid, n, pct int) ExternalEpisode {
		return ExternalEpisode{Ref: domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n}, Percent: pct}
	}
	cases := []struct {
		name     string
		in       func() Input
		status   string
		tier     domain.Tier
		reason   string
		refs     []domain.EpisodeRef
		verdict  string
		coverage []Coverage
		cands    int
	}{
		{name: "the record confirms an automatic claim: verified",
			in: func() Input {
				in := input("[G] Long Show - 02 [1080p].mkv")
				in.External = match(false, ep(1, 2, 100))
				return in
			},
			status: StatusAuto, tier: domain.TierVerified, refs: refs(1, "R", 2), verdict: VerdictSupports,
			coverage: []Coverage{{Ref: refs(1, "R", 2)[0], PercentStart: 0, PercentEnd: 100}}},
		{name: "the record contradicts an automatic claim: review with both shown",
			in: func() Input {
				in := input("[G] Long Show - 02 [1080p].mkv")
				in.External = match(false, ep(1, 5, 100))
				return in
			},
			status: StatusReview, tier: domain.TierWeak, reason: ReasonAniDBDisagrees, verdict: VerdictConflicts, cands: 2},
		{name: "the record contradicts the anime of an automatic claim: review",
			in: func() Input {
				in := input("[G] Long Show - 02 [1080p].mkv")
				in.External = match(false, ep(4, 2, 100))
				return in
			},
			status: StatusReview, tier: domain.TierWeak, reason: ReasonAniDBDisagrees, verdict: VerdictConflicts, cands: 2},
		{name: "the record replaces a guess that was waiting for review",
			in: func() Input {
				in := input("[G] A Title Nothing Knows - 02 [1080p].mkv")
				in.External = match(false, ep(1, 2, 100))
				return in
			},
			status: StatusAuto, tier: domain.TierVerified, refs: refs(1, "R", 2), verdict: VerdictSupports,
			coverage: []Coverage{{Ref: refs(1, "R", 2)[0], PercentStart: 0, PercentEnd: 100}}},
		{name: "several episodes, one of them in part: AniDB's percentages, no position",
			in: func() Input {
				in := input("[G] A Title Nothing Knows - 02 [1080p].mkv")
				in.External = match(true, ep(1, 2, 100), ep(1, 3, 100), ep(1, 4, 50))
				return in
			},
			status: StatusAuto, tier: domain.TierVerified, refs: refs(1, "R", 2, 3, 4), verdict: VerdictSupports,
			coverage: []Coverage{{refs(1, "R", 2)[0], 0, 100}, {refs(1, "R", 3)[0], 0, 100}, {refs(1, "R", 4)[0], 0, 50}}},
		{name: "a rule that ignores the file is a person's word and stands",
			in: func() Input {
				in := input("[G] Long Show - 02 [1080p].mkv")
				in.Rules = []Rule{{ScopeKind: "title_group", ScopeValue: ScopeTitleGroup("Long Show", "G"), Action: "ignore"}}
				in.External = match(false, ep(1, 2, 100))
				return in
			},
			status: StatusIgnored, tier: domain.TierWeak, reason: ReasonRuleIgnore},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.in()
			res := Identify(in, ix, titles, Options{})
			if res.Status != c.status || res.Tier != c.tier || res.Reason != c.reason {
				t.Fatalf("status/tier/reason = %s/%s/%s, want %s/%s/%s\n%s", res.Status, res.Tier, res.Reason, c.status, c.tier, c.reason, res.Summary)
			}
			if !reflect.DeepEqual(res.Refs, c.refs) || !reflect.DeepEqual(res.Coverage, c.coverage) {
				t.Errorf("refs %v coverage %v", res.Refs, res.Coverage)
			}
			ev := anidbEvidence(res)
			if c.verdict == "" {
				if ev != nil {
					t.Error("anidb_file evidence on an ignored file")
				}
				return
			}
			if ev == nil || ev.Verdict != c.verdict || ev.Provenance != "anidb-udp" {
				t.Fatalf("anidb_file evidence %+v", ev)
			}
			// The label, and the fact that nothing was read, wherever the
			// record appears.
			if ev.Detail["label"] != LabelHashFromIndex || ev.Detail["content_verified"] != false || ev.Detail["fid"] != 9900001 {
				t.Errorf("detail %v", ev.Detail)
			}
			if in.External.Deprecated != (ev.Detail["deprecated"] == true) {
				t.Errorf("deprecated flag: %v", ev.Detail)
			}
			if c.tier == domain.TierVerified {
				if res.Confidence != ConfVerified || !strings.Contains(res.Summary, LabelHashFromIndex) || !strings.Contains(res.Summary, "content not read") {
					t.Errorf("confidence %.2f summary %q", res.Confidence, res.Summary)
				}
				if in.External.Deprecated != strings.Contains(res.Summary, "deprecated") {
					t.Errorf("summary %q", res.Summary)
				}
			}
			if c.cands > 0 {
				if len(res.Candidates) != c.cands || !reflect.DeepEqual(res.Candidates[0].Refs, refs(1, "R", 2)) ||
					!reflect.DeepEqual(res.Candidates[1].Refs, in.External.Refs) || !strings.Contains(res.Candidates[1].SupportedBy[0], LabelHashFromIndex) {
					t.Errorf("candidates %+v", res.Candidates)
				}
				if len(res.Refs) != 0 {
					t.Error("a review carries applied episodes")
				}
			}
			// The same inputs give the same decision.
			if again := Identify(c.in(), ix, titles, Options{}); again.Hash() != res.Hash() {
				t.Error("the decision is not deterministic")
			}
		})
	}
}

// TestRicherTitles: a release named by a title only AniDB's own title list
// holds resolves once that list is in the index, and does not before.
func TestRicherTitles(t *testing.T) {
	ix, plain := fixture()
	records := []domain.AnimeRecord{}
	for _, aid := range []int{1, 2, 3, 4} {
		if rec, ok := ix.Anime(aid); ok {
			records = append(records, rec)
		}
	}
	rich := NewTitleIndexWith(records, map[int][]domain.Title{
		4: {{Lang: "x-jat", Type: "main", Value: "Short Show"}, {Lang: "en", Type: "official", Value: "The Brief Programme"},
			{Lang: "en", Type: "synonym", Value: "Briefly"}, {Lang: "en", Type: "short", Value: "TBP"}},
	})
	for _, c := range []struct {
		name, release string
		resolves      bool
	}{
		{"official English title", "[G] The Brief Programme - 03 [1080p].mkv", true},
		{"synonym", "[G] Briefly - 03 [1080p].mkv", true},
		{"the dataset title still resolves", "[G] Short Show - 03 [1080p].mkv", true},
		{"a short title is not indexed", "[G] TBP - 03 [1080p].mkv", false},
	} {
		before := Identify(input(c.release), ix, plain, Options{})
		after := Identify(input(c.release), ix, rich, Options{})
		if c.release != "[G] Short Show - 03 [1080p].mkv" && before.Status != StatusReview {
			t.Errorf("%s: resolved without the richer titles: %s", c.name, before.Summary)
		}
		if got := after.Status == StatusAuto && reflect.DeepEqual(after.Refs, refs(4, "R", 3)); got != c.resolves {
			t.Errorf("%s: status %s refs %v (%s)", c.name, after.Status, after.Refs, after.Summary)
		}
	}
}
