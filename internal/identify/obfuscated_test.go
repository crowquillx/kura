package identify

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

// obf is a usenet-style scrambled file name inside a folder that carries the
// release name. ParsePath takes no episode number from the folder.
const (
	obfFolder = "[G] Short Show - 05 [1080p]/"
	obfName   = "5f4dcc3b5aa765d61d8327deb882cf99.mkv"
	obfSize   = 734_003_201
)

func evidenceOf(res Result, kind string) *Evidence {
	for i := range res.Evidence {
		if res.Evidence[i].Kind == kind {
			return &res.Evidence[i]
		}
	}
	return nil
}

// TestGrabCoverage covers the episode of the grab given to the only video
// file of an acquisition whose names carry no episode.
func TestGrabCoverage(t *testing.T) {
	ix, titles := fixture()
	grab := func(release string, files int, wanted ...domain.EpisodeRef) Input {
		in := sized(obfSize, release)
		in.Context = &Context{AID: 4, Wanted: wanted}
		in.GrabFiles = files
		return in
	}
	ep5 := refs(4, "R", 5)
	cases := []struct {
		name       string
		in         Input
		opt        Options
		status     string
		reason     string
		refs       []domain.EpisodeRef
		confidence float64
		applied    bool   // grab_coverage is positional and supports
		notApplied string // a fragment of detail.not_applied; "" for no evidence
	}{
		{name: "one obfuscated file, one episode grabbed",
			in: grab(obfFolder+obfName, 1, ep5...), status: StatusAuto, refs: ep5, confidence: ConfGrab, applied: true},
		{name: "a file name without a number is treated the same",
			in: grab("[G] Short Show [1080p]/Short Show Special Cut.mkv", 1, ep5...), status: StatusAuto, refs: ep5, confidence: ConfGrab, applied: true},
		{name: "two video files: no claim",
			in: grab(obfFolder+obfName, 2, ep5...), status: StatusReview, reason: ReasonNoNumber, notApplied: "2 video files"},
		{name: "two episodes grabbed: no claim",
			in: grab(obfFolder+obfName, 1, refs(4, "R", 5, 6)...), status: StatusReview, reason: ReasonNoNumber, notApplied: "covered 2 episodes"},
		{name: "nothing grabbed: no claim",
			in: grab(obfFolder+obfName, 1), status: StatusReview, reason: ReasonNoNumber, notApplied: "covered 0 episodes"},
		{name: "the file's own number wins over the grab",
			in:     grab("[G] Short Show - 03 [1080p].mkv", 1, ep5...),
			status: StatusAuto, refs: refs(4, "R", 3), confidence: ConfContext},
		{name: "a number that resolves to nothing is not overruled either",
			in:     grab("[G] Short Show - 40 [1080p].mkv", 1, ep5...),
			status: StatusReview, reason: ReasonUnmapped},
		{name: "not an acquisition: no claim and no evidence",
			in: grab(obfFolder+obfName, 0, ep5...), status: StatusReview, reason: ReasonNoNumber},
		{name: "the folder title names another anime",
			in:     grab("[G] Long Show - 05 [1080p]/"+obfName, 1, ep5...),
			status: StatusReview, reason: ReasonNoNumber, notApplied: "not anime 4"},
		{name: "a match rule pins another anime",
			in: func() Input {
				in := grab(obfFolder+obfName, 1, ep5...)
				in.Rules = []Rule{{ScopeKind: "release_folder", ScopeValue: strings.TrimSuffix(obfFolder, "/"), Action: "assign_anime", AID: 1}}
				return in
			}(),
			status: StatusReview, reason: ReasonNoNumber, notApplied: "match rule names anime [1]"},
		{name: "a stricter threshold sends it to review",
			in: grab(obfFolder+obfName, 1, ep5...), opt: Options{AutoThreshold: 0.75}, status: StatusReview, reason: ReasonBelowThreshold, applied: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := Identify(c.in, ix, titles, c.opt)
			if res.Status != c.status || res.Reason != c.reason {
				t.Fatalf("status %q reason %q, want %q %q: %s", res.Status, res.Reason, c.status, c.reason, res.Summary)
			}
			if res.Tier == domain.TierVerified || res.Tier == domain.TierMatched {
				t.Errorf("tier %q from a grab", res.Tier)
			}
			if c.status == StatusAuto {
				if !reflect.DeepEqual(res.Refs, c.refs) || res.Confidence != c.confidence || res.Tier != domain.TierInferred {
					t.Errorf("refs %v confidence %.2f tier %q, want %v %.2f inferred: %s", res.Refs, res.Confidence, res.Tier, c.refs, c.confidence, res.Summary)
				}
			}
			e := evidenceOf(res, KindGrabCoverage)
			switch {
			case c.applied:
				if e == nil || len(e.Readings) != 1 || e.Detail["not_applied"] != nil {
					t.Fatalf("grab coverage not applied: %+v", e)
				}
				if c.status == StatusAuto && e.Verdict != VerdictSupports {
					t.Errorf("verdict %q", e.Verdict)
				}
			case c.notApplied != "":
				if e == nil || len(e.Readings) != 0 {
					t.Fatalf("grab coverage evidence %+v", e)
				}
				if why, _ := e.Detail["not_applied"].(string); !strings.Contains(why, c.notApplied) || e.Verdict != VerdictNeutral {
					t.Errorf("not_applied %q verdict %q, want %q", why, e.Verdict, c.notApplied)
				}
			default:
				if e != nil {
					t.Errorf("unexpected grab coverage evidence %+v", e)
				}
			}
		})
	}
}
