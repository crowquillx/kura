package indexer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/quality"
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

// TestOtherWorkOfTheSameName: the live search of 2026-12-01 read packs of
// the 2021 live-action series as batches of the 1998 anime (AniDB 23, 26
// episodes). policy is the confidence after WebBatchPolicy with the default
// profile's groups and no SeaDex mark, which is what Judge applies.
func TestOtherWorkOfTheSameName(t *testing.T) {
	ix, titles := testfakes.LiveIndex(true)
	sc := &identify.Context{AID: testfakes.AIDBebop}
	groups := quality.DefaultGroups()
	const gb = int64(1) << 30
	cases := []struct {
		name   string
		title  string
		size   int64
		n      int
		conf   float64 // from Resolve
		reason string
		policy float64 // after WebBatchPolicy
		final  string  // reason after WebBatchPolicy
	}{
		// The three live-action examples.
		{"scene-style web pack, Atmos", "Cowboy.Bebop.S01.1080p.NF.WEB-DL.DDP5.1.Atmos.H.264-EniaHD", 18 * gb, 26, ConfOtherWork, ReasonOtherWork, ConfOtherWork, ReasonOtherWork},
		{"2160p HDR Atmos", "Cowboy Bebop S01 2160p NF WEB-DL x265 10bit HDR DDP5 1 Atmos-HONE[rartv]", 62_577_000_000, 26, ConfOtherWork, ReasonOtherWork, ConfOtherWork, ReasonOtherWork},
		{"ten episodes stated", "【高清剧集网发布 www.BBHDTV.com】星际牛仔[杜比视界版本][全10集][简繁英字幕].Cowboy.Bebop.S01.2160p.NF.WEB-DL.DDP.5.1.Atmos.DV.H.265-BlackTV", 60 * gb, 0, 0, ReasonEpisodeCount, 0, ReasonEpisodeCount},
		// The plain pack: nothing in the title tells. Policy decides.
		{"scene-style web pack, nothing else", "Cowboy.Bebop.S01.1080p.NF.WEB-DL.DDP5.1.H.264-SPWEB", 15_800_000_000, 26, ConfBatchSized, "batch_without_numbers", ConfOtherWork, ReasonWebBatch},
		{"scene-style, no source at all", "Cowboy.Bebop.S01.1080p.ColdFilm", 5 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfOtherWork, ReasonWebBatch},
		{"anime-style web, unknown group, no marker", "[SomeGroup] Cowboy Bebop [WEB 1080p]", 50 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfOtherWork, ReasonWebBatch},
		// Other counts.
		{"a stated count that is not the anime's", "Cowboy Bebop 10 Episodes 1080p WEB-DL", 18 * gb, 0, 0, ReasonEpisodeCount, 0, ReasonEpisodeCount},
		{"the anime's own count", "[Group] Cowboy Bebop (26 eps) [BD 1080p]", 40 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfBatchSized, "batch_without_numbers"},
		{"the count with every special", "[Group] Cowboy Bebop (40 eps) [BD 1080p]", 60 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfBatchSized, "batch_without_numbers"},
		{"a stated count and a size that cannot be it", "[Group] Cowboy Bebop (26 eps) [BD 1080p]", 1 * gb, 26, ConfBatchAssumed, "batch_without_numbers", ConfBatchAssumed, "batch_without_numbers"},
		// Discs are volumes: not the run.
		{"a disc range", "Cowboy Bebop [1998] Disc 1-2 YG", 9 * gb, 0, 0, identify.ReasonNoNumber, 0, identify.ReasonNoNumber},
		// What must stay grabbable.
		{"anime group, Blu-ray, complete", "[JySzE] Cowboy Bebop [v3] [ITBD] [1080p] [Complete]", 225 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfBatchSized, "batch_without_numbers"},
		{"anime group, BDRip", "[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", 102_802_671_525, 26, ConfBatchSized, "batch_without_numbers", ConfBatchSized, "batch_without_numbers"},
		{"scene-style, but a Blu-ray remux", "Cowboy.BeBop.S01.JAPANESE.1080p.BluRay.REMUX.AVC.TrueHD.5.1-NOGRP[rartv]", 98 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfBatchSized, "batch_without_numbers"},
		{"scene-style web from a group the profile knows", "Cowboy.Bebop.S01.1080p.CR.WEB-DL.AAC2.0.H.264-VARYG", 30 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfBatchSized, "batch_without_numbers"},
		{"anime-style web with a season marker", "[SomeGroup] Cowboy Bebop (Season 1) [WEB 1080p]", 30 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfBatchSized, "batch_without_numbers"},
		{"anime-style web from a known group", "[Erai-raws] Cowboy Bebop [1080p][Multiple Subtitle]", 50 * gb, 26, ConfBatchSized, "batch_without_numbers", ConfBatchSized, "batch_without_numbers"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := liveRelease(c.title, c.size, 0)
			got := Resolve(&r, sc, ix, titles)
			if len(got.Coverage) != c.n || got.Confidence != c.conf || got.Reason != c.reason || got.OffTarget {
				t.Fatalf("%q\n got  n=%d confidence=%.2f reason=%s off_target=%v\n      %s\n want n=%d confidence=%.2f reason=%s",
					c.title, len(got.Coverage), got.Confidence, got.Reason, got.OffTarget, got.Summary, c.n, c.conf, c.reason)
			}
			WebBatchPolicy(&got, &r, groups.Known(r.Attrs.Group.Value), false)
			if got.Confidence != c.policy || got.Reason != c.final || len(got.Coverage) != c.n {
				t.Errorf("%q after the policy: confidence=%.2f reason=%s, want %.2f %s\n      %s", c.title, got.Confidence, got.Reason, c.policy, c.final, got.Summary)
			}
		})
	}

	// SeaDex vouches for anything.
	r := liveRelease("Cowboy.Bebop.S01.1080p.NF.WEB-DL.DDP5.1.H.264-SPWEB", 15_800_000_000, 0)
	got := Resolve(&r, sc, ix, titles)
	WebBatchPolicy(&got, &r, false, true)
	if got.Confidence != ConfBatchSized {
		t.Errorf("a SeaDex pick was capped: %+v", got)
	}
	// A single episode in 2160p HDR from a streaming service is doubted
	// too; a 1080p one is not.
	r = liveRelease("Cowboy.Bebop.S01E06.Binary.Two-Step.2160p.NF.WEB-DL.HDR.DDP5.1.Atmos.H.265-ABBiE.mkv", 4*gb, 0)
	if got := Resolve(&r, sc, ix, titles); len(got.Coverage) != 1 || got.Confidence != ConfOtherWork || got.Reason != ReasonOtherWork {
		t.Errorf("2160p HDR single: %+v", got)
	}
	r = liveRelease("Cowboy.Bebop.S01E06.1080p.NF.WEB-DL.DDP5.1.H.264-GRP.mkv", 2*gb, 0)
	if got := Resolve(&r, sc, ix, titles); len(got.Coverage) != 1 || got.Confidence < 0.70 || got.Reason != "" {
		t.Errorf("1080p single: %+v", got)
	}
	// A range inside the anime's count is a part, as before.
	r = liveRelease("Cowboy.Bebop.S01E01-E10.1080p.NF.WEB-DL.DDP5.1.H.264-GRP", 20*gb, 0)
	if got := Resolve(&r, sc, ix, titles); len(got.Coverage) != 10 || got.Assumed {
		t.Errorf("range: %+v", got)
	}

	// The heuristic needs the anime's year. The datasets give none here and
	// neither does the title index: the search context does.
	ixPlain, titlesPlain := testfakes.LiveIndex(false)
	r = liveRelease("Cowboy Bebop S01 2160p NF WEB-DL x265 10bit HDR DDP5 1 Atmos-HONE[rartv]", 62_577_000_000, 0)
	if got := Resolve(&r, sc, ixPlain, titlesPlain); got.Reason != "batch_without_numbers" || got.Confidence != ConfBatchSized {
		t.Errorf("year unknown: %+v", got)
	}
	withYear := &identify.Context{AID: testfakes.AIDBebop, Year: testfakes.YearBebop, Episodes: 26}
	if got := Resolve(&r, withYear, ixPlain, titlesPlain); got.Reason != ReasonOtherWork || got.Confidence != ConfOtherWork {
		t.Errorf("year from the search context: %+v", got)
	}
	r = liveRelease("Cowboy Bebop (2021) S01 1080p NF WEB-DL DDP5 1 x264-GRP", 20*gb, 0)
	if got := Resolve(&r, withYear, ixPlain, titlesPlain); got.Reason != ReasonYearMismatch || len(got.Coverage) != 0 {
		t.Errorf("year guard from the search context: %+v", got)
	}
	// Recheck does the same for a result that was resolved with no context,
	// as an RSS item is.
	r = liveRelease("Cowboy Bebop S01 2160p NF WEB-DL x265 10bit HDR DDP5 1 Atmos-HONE[rartv]", 62_577_000_000, 0)
	got = Resolve(&r, nil, ixPlain, titlesPlain)
	Recheck(&got, &r, testfakes.YearBebop, 0)
	if got.Reason != ReasonOtherWork || got.Confidence != ConfOtherWork || len(got.Coverage) != 26 {
		t.Errorf("recheck: %+v", got)
	}
	r = liveRelease("Cowboy Bebop (2021) S01 1080p NF WEB-DL DDP5 1 x264-GRP", 20*gb, 0)
	got = Resolve(&r, nil, ixPlain, titlesPlain)
	Recheck(&got, &r, testfakes.YearBebop, 0)
	if got.Reason != ReasonYearMismatch || len(got.Coverage) != 0 || got.Assumed {
		t.Errorf("recheck of the year: %+v", got)
	}
	// An anime recent enough to have a UHD web master is not doubted.
	recent := &identify.Context{AID: testfakes.AIDBebop, Year: 2021}
	r = liveRelease("[SomeGroup] Cowboy Bebop (Season 1) [WEB 2160p HDR]", 60*gb, 0)
	if got := Resolve(&r, recent, ixPlain, titlesPlain); got.Reason != "batch_without_numbers" || got.Confidence != ConfBatchSized {
		t.Errorf("recent anime: %+v", got)
	}
}

// A pack of a later season may carry the year the series began or the
// season's own; any other year names another work.
func TestYearOfASeasonPack(t *testing.T) {
	link := []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "500"}}
	seg := func(aid, season int) mapping.EffectiveSegment {
		return mapping.EffectiveSegment{Confidence: mapping.ConfAgreed, Segment: domain.Segment{AID: aid, Kind: domain.KindRegular, SrcStart: 1, SrcEnd: 12,
			Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "500", Ordering: mapping.OrderingAired, Season: season, HasSeason: true,
			TgtStart: 1, TgtEnd: 12, SrcPerStep: 1, TgtPerStep: 1, State: mapping.StateMapped, Source: "test"}}
	}
	build := func(y1, y2 int) (*mapping.Index, *identify.TitleIndex) {
		eff := &mapping.Effective{
			Anime: []domain.AnimeRecord{
				{AID: 71, Type: "TV", Year: y1, Titles: []domain.Title{{Type: "main", Value: "Quiet Harbour"}}, Last: map[domain.EpKind]int{"R": 12}, Links: link},
				{AID: 72, Type: "TV", Year: y2, Titles: []domain.Title{{Type: "main", Value: "Quiet Harbour: Returns"}}, Last: map[domain.EpKind]int{"R": 12}, Links: link},
			},
			Segments: []mapping.EffectiveSegment{seg(71, 1), seg(72, 2)},
		}
		return mapping.NewIndex(eff), identify.NewTitleIndex(eff.Anime)
	}
	for _, known := range []bool{true, false} {
		ix, titles := build(0, 0)
		if known {
			ix, titles = build(2013, 2017)
		}
		for title, ok := range map[string]bool{
			"Quiet Harbour (2013) S02 1080p BluRay x264-GRP": true,
			"Quiet Harbour (2017) S02 1080p BluRay x264-GRP": true,
			"Quiet Harbour S02 1080p BluRay x264-GRP":        true,
			"Quiet Harbour (2021) S02 1080p BluRay x264-GRP": false,
		} {
			r := liveRelease(title, 24<<30, 0)
			got := Resolve(&r, nil, ix, titles)
			Recheck(&got, &r, 2017, 2013)
			if ok && (got.AID != 72 || len(got.Coverage) != 12) || !ok && (got.Reason != ReasonYearMismatch || len(got.Coverage) != 0) {
				t.Errorf("years known %v, %q: %+v", known, title, got)
			}
			if ok && got.SeriesAID != 71 {
				t.Errorf("%q: series aid %d", title, got.SeriesAID)
			}
		}
	}
}
