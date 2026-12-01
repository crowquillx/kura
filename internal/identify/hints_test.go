package identify

import (
	"reflect"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

// TestHints covers the two accounts of an anime that do not come from a
// name: the search context and a catalogue manifest.
func TestHints(t *testing.T) {
	ix, titles := fixture()
	tie := "Whatever [tvdbid-100] - 02 [1080p].mkv"
	cases := []struct {
		name       string
		in         func() Input
		opt        Options
		status     string
		reason     string
		refs       []domain.EpisodeRef
		confidence float64
		tier       domain.Tier
	}{
		{name: "one name alone stays at 0.70",
			in:     func() Input { return input("[G] Short Show - 03 [1080p].mkv") },
			status: StatusAuto, refs: refs(4, "R", 3), confidence: ConfSingle, tier: domain.TierInferred},
		{name: "a tie between anime is a review without a hint",
			in:     func() Input { return input(tie) },
			status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "the search context breaks a tie between anime",
			in: func() Input {
				in := input(tie)
				in.Context = &Context{AID: 3}
				return in
			},
			status: StatusAuto, refs: refs(3, "R", 2), confidence: ConfContext, tier: domain.TierInferred},
		{name: "a context for another anime decides nothing and raises nothing",
			in: func() Input {
				in := input("[G] Long Show - 02 [1080p].mkv")
				in.Context = &Context{AID: 3}
				return in
			},
			status: StatusAuto, refs: refs(1, "R", 2), confidence: ConfSingle, tier: domain.TierInferred},
		{name: "a manifest of the exact size raises confidence and not the tier",
			in: func() Input {
				in := input("[G] Long Show - 02 [1080p].mkv")
				in.Size = 500_000_000
				in.Manifest = []ManifestEntry{{Provider: "seadex", Name: "[G] Long Show - 02 [1080p].mkv", Size: 500_000_000, AIDs: []int{1}, ED2K: "ABCDEF"}}
				return in
			},
			status: StatusAuto, refs: refs(1, "R", 2), confidence: ConfManifest, tier: domain.TierInferred},
		{name: "a manifest of another size is ignored",
			in: func() Input {
				in := input("[G] Long Show - 02 [1080p].mkv")
				in.Size = 500_000_000
				in.Manifest = []ManifestEntry{{Provider: "seadex", Name: "x", Size: 500_000_001, AIDs: []int{1}}}
				return in
			},
			status: StatusAuto, refs: refs(1, "R", 2), confidence: ConfSingle, tier: domain.TierInferred},
		{name: "a manifest for another anime does not overrule the name",
			in: func() Input {
				in := input("[G] Long Show - 02 [1080p].mkv")
				in.Size = 500_000_000
				in.Manifest = []ManifestEntry{{Provider: "animetosho", Name: "x", Size: 500_000_000, AIDs: []int{3}}}
				return in
			},
			status: StatusAuto, refs: refs(1, "R", 2), confidence: ConfSingle, tier: domain.TierInferred},
		{name: "a hint never picks between two episodes of one anime",
			in: func() Input {
				// S01E36 by the library, 37 by the release: a positional conflict.
				in := input("[G] Long Show - 37 [1080p].mkv", "Long Show/Season 02/Long Show - S02E01.mkv")
				in.Context = &Context{AID: 1}
				return in
			},
			status: StatusReview, reason: ReasonPositionalConflict},
		{name: "a release title may name a long batch when MaxRange allows",
			in:     func() Input { return input("[G] Long Show (001-100) [BD 1080p]") },
			opt:    Options{MaxRange: 2000, MinBytesPerEpisode: -1},
			status: StatusAuto, confidence: ConfSingle, tier: domain.TierInferred},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := Identify(c.in(), ix, titles, c.opt)
			if res.Status != c.status || res.Reason != c.reason {
				t.Fatalf("status %q reason %q, want %q %q: %s", res.Status, res.Reason, c.status, c.reason, res.Summary)
			}
			if c.status != StatusAuto {
				return
			}
			if c.refs != nil && !reflect.DeepEqual(res.Refs, c.refs) {
				t.Errorf("refs %v, want %v", res.Refs, c.refs)
			}
			if c.name == "a release title may name a long batch when MaxRange allows" && len(res.Refs) != 100 {
				t.Errorf("%d refs, want 100", len(res.Refs))
			}
			if res.Confidence != c.confidence || res.Tier != c.tier {
				t.Errorf("confidence %.2f tier %q, want %.2f %q: %s", res.Confidence, res.Tier, c.confidence, c.tier, res.Summary)
			}
			if res.Tier == domain.TierVerified {
				t.Error("a hint produced tier verified")
			}
		})
	}
}

func TestManifestEvidenceRecordsTheHash(t *testing.T) {
	ix, titles := fixture()
	in := input("[G] Long Show - 02 [1080p].mkv")
	in.Size = 500_000_000
	in.Manifest = []ManifestEntry{{Provider: "animetosho", Name: "n", Size: 500_000_000, AIDs: []int{1}, ED2K: "6B75DB98", CRC32: "93B33EBD"}}
	in.Context = &Context{AID: 1}
	res := Identify(in, ix, titles, Options{})
	var manifest, context *Evidence
	for i := range res.Evidence {
		switch res.Evidence[i].Kind {
		case KindManifestMatch:
			manifest = &res.Evidence[i]
		case KindSearchContext:
			context = &res.Evidence[i]
		}
	}
	if manifest == nil || context == nil {
		t.Fatalf("evidence missing: %+v", res.Evidence)
	}
	if manifest.Verdict != VerdictSupports || manifest.Detail["ed2k_from_index"] != "6B75DB98" || context.Verdict != VerdictSupports {
		t.Errorf("manifest %+v context %+v", manifest, context)
	}
	if res.Tier != domain.TierInferred || res.Confidence != ConfManifest {
		t.Errorf("tier %q confidence %.2f", res.Tier, res.Confidence)
	}
}
