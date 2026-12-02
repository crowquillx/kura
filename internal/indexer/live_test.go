package indexer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestDefaultCategories: an indexer with no categories configured is asked
// for TV and TV/Anime; a configured list is sent as it is.
func TestDefaultCategories(t *testing.T) {
	c := New(Config{Name: "x", Kind: KindTorznab, RatePerMinute: -1}, true)
	if got := c.cats(); !reflect.DeepEqual(got, []string{"5000", "5070"}) {
		t.Errorf("default categories %v", got)
	}
	c = New(Config{Name: "x", Kind: KindTorznab, RatePerMinute: -1, Categories: []int{5070}}, true)
	if got := c.cats(); !reflect.DeepEqual(got, []string{"5070"}) {
		t.Errorf("configured categories %v", got)
	}
	c = New(Config{Name: "x", Kind: KindTorznab, RatePerMinute: -1, Categories: []int{2000, 105000}}, true)
	if got := c.cats(); !reflect.DeepEqual(got, []string{"2000", "105000"}) {
		t.Errorf("configured categories %v", got)
	}
}

func liveRelease(title string, size int64, files int) release.Release {
	r := release.Release{Title: title, Size: size, Files: files, InfoHash: strings.Repeat("a", 40)}
	r.Normalize()
	return r
}

// TestBatchWithoutNumbers: the titles of the first live search that name no
// episode. The indexers gave files=0 for every one of them.
func TestBatchWithoutNumbers(t *testing.T) {
	ix, titles := testfakes.LiveIndex(true)
	sc := &identify.Context{AID: testfakes.AIDBebop}
	const gb = int64(1) << 30
	cases := []struct {
		name   string
		title  string
		size   int64
		files  int
		n      int // covered episodes
		conf   float64
		reason string
	}{
		{"no marker, a size no single episode reaches", "Cowboy Bebop 1998 1080i JPN Bluray Remux AVC DTS-HD - BluDragon", 213_488_041_239, 0, 26, ConfBatchSized, "batch_without_numbers"},
		{"no marker, group tag kept", "[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", 102_802_671_525, 0, 26, ConfBatchSized, "batch_without_numbers"},
		{"season marker and a plausible size", "Cowboy.Bebop.S01.1080p-Hi10p.BluRay.FLAC5.1.x264-CTR", 71_621_333_408, 0, 26, ConfBatchSized, "batch_without_numbers"},
		{"season marker, tracker tag and site banner", "www.UIndex.org    -    Cowboy Bebop S01 BluRay 1080i DTS-HD MA 5 1 AVC REMUX-FraMeSToR[rartv]", 179 * gb, 0, 26, ConfBatchSized, "batch_without_numbers"},
		{"no marker, plausible but it could be one large file", "[Polarwindz] Cowboy Bebop (BD 1080p HEVC Opus)", 12 * gb, 0, 26, ConfBatchAssumed, "batch_without_numbers"},
		{"no marker, just under three times the largest episode", "Cowboy Bebop", WholeRunFactor*MaxEpisodeBytes - 1, 0, 26, ConfBatchAssumed, "batch_without_numbers"},
		{"no marker, exactly three times the largest episode", "Cowboy Bebop", WholeRunFactor * MaxEpisodeBytes, 0, 26, ConfBatchSized, "batch_without_numbers"},
		{"no marker, more than one file", "Cowboy Bebop", 12 * gb, 26, 26, ConfBatchSized, "batch_without_numbers"},
		{"no marker, too small for the run", "[Polarwindz] Cowboy Bebop [BD 1080p x265 10bit Opus 5.1]", 1_159_641_169, 0, 0, 0, identify.ReasonNoNumber},
		{"no marker, a patch", "[JySzE] Cowboy Bebop [v4] OPTIONAL PATCH", 1_992_294, 0, 0, 0, identify.ReasonNoNumber},
		{"no marker, too large for the run", "Cowboy Bebop", 26*MaxEpisodeBytes + 26, 0, 0, 0, identify.ReasonNoNumber},
		{"no marker, size unknown", "Cowboy Bebop", 0, 0, 0, 0, identify.ReasonNoNumber},
		{"no marker, one volume", "[Devil-Fansub] Cowboy Bebop vol.01 [BD 1080P x264 DTS 6CH AC3 Hi10P]", 4 * gb, 0, 0, 0, identify.ReasonNoNumber},
		{"marker, size unknown: as before", "Cowboy.Bebop.S01.1080p.BluRay.x264-GRP", 0, 0, 26, ConfBatchAssumed, "batch_without_numbers"},
		{"marker, implausible size: as before", "Cowboy.Bebop.S01.WEB-DLRip.GRP", 100 << 20, 0, 26, ConfBatchAssumed, "batch_without_numbers"},
		{"the year of another work, with a marker", "Cowboy Bebop (2021) S01 1080p NF WEB-DL DDP5 1 Atmos x264-GRP", 20 * gb, 0, 0, 0, ReasonYearMismatch},
		{"the year of another work, without one", "Cowboy Bebop 2021 1080p NF WEB-DL x264-GRP", 60 * gb, 0, 0, 0, ReasonYearMismatch},
		{"the year after the first one is the same run", "Cowboy Bebop (1999) S01 Complete 1080p x264", 20 * gb, 0, 26, ConfBatchSized, "batch_without_numbers"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := liveRelease(c.title, c.size, c.files)
			got := Resolve(&r, sc, ix, titles)
			if len(got.Coverage) != c.n || got.Confidence != c.conf || got.Reason != c.reason || got.Assumed != (c.n > 0) || got.OffTarget {
				t.Fatalf("%q (%d bytes):\n got  n=%d confidence=%.2f reason=%s assumed=%v off_target=%v\n      %s\n want n=%d confidence=%.2f reason=%s",
					c.title, c.size, len(got.Coverage), got.Confidence, got.Reason, got.Assumed, got.OffTarget, got.Summary, c.n, c.conf, c.reason)
			}
			if c.n > 0 && (got.AID != testfakes.AIDBebop || !strings.Contains(got.Summary, "because")) {
				t.Errorf("aid %d, summary %q", got.AID, got.Summary)
			}
		})
	}

	// Without a search context the same title resolves when exactly one
	// anime carries it.
	r := liveRelease("[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", 102_802_671_525, 0)
	if got := Resolve(&r, nil, ix, titles); len(got.Coverage) != 26 || got.Confidence != ConfBatchSized || got.AID != testfakes.AIDBebop {
		t.Errorf("no context: %+v", got)
	}
	// The datasets alone give no year for this anime: with no year known
	// the guard cannot apply, and the season marker decides as before.
	ixPlain, titlesPlain := testfakes.LiveIndex(false)
	r = liveRelease("Cowboy Bebop (2021) S01 1080p NF WEB-DL DDP5 1 Atmos x264-GRP", 20*gb, 0)
	if got := Resolve(&r, sc, ixPlain, titlesPlain); len(got.Coverage) != 26 || got.Reason != "batch_without_numbers" {
		t.Errorf("year unknown: %+v", got)
	}
	// A title that names its episode is not touched by any of this.
	r = liveRelease("Cowboy Bebop 01 [BDRemux 1080i].mkv", 7_623_566_950, 0)
	if got := Resolve(&r, sc, ix, titles); len(got.Coverage) != 1 || got.Assumed || got.Coverage[0].Number != 1 {
		t.Errorf("single episode: %+v", got)
	}
}
