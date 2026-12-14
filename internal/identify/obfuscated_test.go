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

// TestCatalogueNameBySize covers an obfuscated file whose exact size the
// caller matched to one catalogue file: that file's name is read instead.
func TestCatalogueNameBySize(t *testing.T) {
	ix, titles := fixture()
	entry := func(name string) ManifestEntry {
		return ManifestEntry{Provider: "seadex", Name: name, Size: obfSize, AIDs: []int{4}, MatchedBy: MatchedBySize, Note: "SeaDex best"}
	}
	pack := func(release string, entries ...ManifestEntry) Input {
		in := sized(obfSize, release)
		in.Context = &Context{AID: 4, Wanted: refs(4, "R", 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)}
		in.GrabFiles = 12
		in.Manifest = entries
		return in
	}
	named := "[G] Short Show - 07 [1080p] [ABCD1234].mkv"
	cases := []struct {
		name       string
		in         Input
		status     string
		reason     string
		refs       []domain.EpisodeRef
		confidence float64
		lent       bool
	}{
		{name: "the catalogue's name gives the episode",
			in: pack("[G] Short Show (01-12) [1080p]/"+obfName, entry(named)), status: StatusAuto, refs: refs(4, "R", 7), confidence: ConfManifestSize, lent: true},
		{name: "two providers listing the same name are one file",
			in:     pack("[G] Short Show (01-12) [1080p]/"+obfName, entry(named), ManifestEntry{Provider: "animetosho", Name: "sub/" + named, Size: obfSize, MatchedBy: MatchedBySize, ED2K: "6B75DB98"}),
			status: StatusAuto, refs: refs(4, "R", 7), confidence: ConfManifestSize, lent: true},
		{name: "two catalogue names of this size lend nothing",
			in:     pack("[G] Short Show (01-12) [1080p]/"+obfName, entry(named), entry("[G] Short Show - 08 [1080p].mkv")),
			status: StatusReview, reason: ReasonNoNumber},
		{name: "an entry of another size lends nothing",
			in: func() Input {
				in := pack("[G] Short Show (01-12) [1080p]/"+obfName, entry(named))
				in.Size++
				return in
			}(),
			status: StatusReview, reason: ReasonNoNumber},
		{name: "a readable file name is never replaced",
			in:     pack("[G] Short Show (01-12) [1080p]/[G] Short Show - 03 [1080p].mkv", entry(named)),
			status: StatusAuto, refs: refs(4, "R", 3), confidence: ConfContext},
		{name: "the lent name wins over a single grabbed episode",
			in: func() Input {
				in := pack(obfFolder+obfName, entry(named))
				in.GrabFiles, in.Context.Wanted = 1, refs(4, "R", 5)
				return in
			}(),
			status: StatusAuto, refs: refs(4, "R", 7), confidence: ConfManifestSize, lent: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := Identify(c.in, ix, titles, Options{})
			if res.Status != c.status || res.Reason != c.reason {
				t.Fatalf("status %q reason %q, want %q %q: %s", res.Status, res.Reason, c.status, c.reason, res.Summary)
			}
			if res.Tier == domain.TierVerified {
				t.Error("a size match gave tier verified")
			}
			if c.status == StatusAuto && (!reflect.DeepEqual(res.Refs, c.refs) || res.Confidence != c.confidence || res.Tier != domain.TierInferred) {
				t.Errorf("refs %v confidence %.2f tier %q, want %v %.2f inferred: %s", res.Refs, res.Confidence, res.Tier, c.refs, c.confidence, res.Summary)
			}
			rel := evidenceOf(res, KindReleaseNumbering)
			m := evidenceOf(res, KindManifestMatch)
			if m == nil || m.Detail["matched_by"] != MatchedBySize {
				t.Fatalf("manifest evidence %+v", m)
			}
			if !c.lent {
				if m.Verdict != VerdictNeutral || m.Detail["name_lent"] != nil {
					t.Errorf("unused size match recorded as %q %v", m.Verdict, m.Detail)
				}
				if rel != nil && strings.HasPrefix(rel.Provenance, "manifest_name:") {
					t.Errorf("provenance %q", rel.Provenance)
				}
				return
			}
			if rel == nil || !strings.HasPrefix(rel.Provenance, "manifest_name:") || !strings.HasSuffix(rel.Provenance, named) {
				t.Errorf("release numbering %+v", rel)
			}
			if m.Verdict != VerdictSupports || m.Detail["name_lent"] != named {
				t.Errorf("manifest evidence %+v", m)
			}
			if g := evidenceOf(res, KindGrabCoverage); g != nil {
				t.Errorf("grab coverage applied beside a lent name: %+v", g)
			}
			if tags := evidenceOf(res, KindReleaseTags); tags == nil || tags.Detail["name_from"] != "seadex" {
				t.Errorf("release tags %+v", tags)
			}
		})
	}
}

// TestSizeMatchRecordsTheHash: an ED2K on a size-matched entry is kept for
// the later AniDB file lookup, exactly as on a name-and-size match.
func TestSizeMatchRecordsTheHash(t *testing.T) {
	ix, titles := fixture()
	in := sized(obfSize, "[G] Short Show (01-12) [1080p]/"+obfName)
	in.Manifest = []ManifestEntry{{Provider: "animetosho", Name: "[G] Short Show - 02 [1080p].mkv", Size: obfSize, AIDs: []int{4}, ED2K: "6B75DB98", MatchedBy: MatchedBySize}}
	res := Identify(in, ix, titles, Options{})
	m := evidenceOf(res, KindManifestMatch)
	if res.Status != StatusAuto || m == nil || m.Detail["ed2k_from_index"] != "6B75DB98" || res.Tier != domain.TierInferred {
		t.Fatalf("status %q tier %q manifest %+v: %s", res.Status, res.Tier, m, res.Summary)
	}
}
