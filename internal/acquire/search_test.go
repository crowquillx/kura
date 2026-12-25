package acquire

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/store/storetest"
	"github.com/crowquillx/kura/internal/testfakes"
)

// liveRig judges the sample of the first live search (2026-12-01) the way
// the engine did: every result resolved with the search context, then
// Judge. listed says whether SeaDex is read.
type liveRig struct {
	t       *testing.T
	e       *Engine
	results []indexer.Result
	wanted  []domain.EpisodeRef
}

func liveSeaDex() seadex.Listing {
	var files []seadex.File
	for name, size := range testfakes.LiveSeaDexFiles() {
		files = append(files, seadex.File{Name: name, Length: size})
	}
	return seadex.Listing{AID: testfakes.AIDBebop, Entries: []seadex.Entry{{AniListID: testfakes.AniListBebop, Found: true, Torrents: []seadex.Torrent{
		{InfoHash: testfakes.HashBebopSeaDex, Tracker: "Nyaa", Group: "JySzE", IsBest: true, DualAudio: true, Files: files},
	}}}}
}

func newLiveRig(t *testing.T, listing *seadex.Listing, keep func(testfakes.LiveRelease) bool) *liveRig {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ix, titles := testfakes.LiveIndex(true)
	r := &liveRig{t: t}
	r.e = &Engine{Store: st,
		Data: func(context.Context) (*datasets.Loaded, *identify.TitleIndex, error) {
			return &datasets.Loaded{Index: ix}, titles, nil
		},
		SeaDex: func(context.Context, int) (seadex.Listing, bool) {
			if listing == nil {
				return seadex.Listing{}, false
			}
			return *listing, true
		}}
	for n := 1; n <= 26; n++ {
		r.wanted = append(r.wanted, domain.EpisodeRef{AID: testfakes.AIDBebop, Kind: domain.KindRegular, Number: n})
	}
	sc := &identify.Context{AID: testfakes.AIDBebop, Wanted: r.wanted}
	byKey := map[string]*indexer.Result{}
	var order []string
	for _, lr := range testfakes.LiveReleases() {
		if keep != nil && !keep(lr) {
			continue
		}
		// As the Prowlarr client builds it: files is 0, the magnet comes
		// from the hash.
		rel := release.Release{Title: lr.Title, Size: lr.Size, InfoHash: lr.InfoHash, Indexer: "Comet", IndexerID: "1:4", Protocol: release.Torrent, Leechers: -1}
		rel.Normalize()
		indexer.Merge(byKey, &order, rel, "Cowboy Bebop")
	}
	r.results = indexer.Finish(byKey, order, sc, ix, titles)
	return r
}

func (r *liveRig) judge(p quality.Profile) SearchResult {
	r.t.Helper()
	lib := Library{Have: map[domain.EpisodeRef]quality.Existing{}, Hashes: map[string]bool{}, AcquisitionOf: map[domain.EpisodeRef]int64{}}
	res, err := r.e.Judge(context.Background(), testfakes.AIDBebop, r.results, r.wanted, p, lib)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *liveRig) find(res SearchResult, prefix string) Found {
	r.t.Helper()
	for _, f := range res.Candidates {
		if strings.HasPrefix(f.Release.Title, prefix) {
			return f
		}
	}
	r.t.Fatalf("no candidate %q", prefix)
	return Found{}
}

func chosenTitles(res SearchResult) []string {
	var out []string
	for _, ch := range res.Plan.Chosen {
		out = append(out, res.Candidates[ch.Index].cand.Shown())
	}
	return out
}

// TestSeaDexOverlay: the indexer listed SeaDex's best pick as one 2.9 MB
// file with a stray name. The record's file list says what it is.
func TestSeaDexOverlay(t *testing.T) {
	listing := liveSeaDex()
	r := newLiveRig(t, &listing, nil)
	res := r.judge(quality.Default())
	f := r.find(res, "[ZeroCool] Jolly rancher")
	if f.Release.Size != testfakes.BebopSeaDexBytes || f.Release.Files != testfakes.BebopSeaDexFiles {
		t.Errorf("size %d files %d: want the totals of the SeaDex record", f.Release.Size, f.Release.Files)
	}
	if got := f.Resolution; len(got.Coverage) != 26 || got.Confidence != ConfSeaDexRecord || got.AID != testfakes.AIDBebop || got.Assumed || got.OffTarget ||
		got.Reason != ReasonSeaDexFiles || !strings.Contains(got.Summary, "SeaDex's best record (JySzE)") || !strings.Contains(got.Summary, "26 of its 26 video files") {
		t.Errorf("resolution %+v", got)
	}
	for i, ref := range f.Resolution.Coverage {
		if ref.Kind != domain.KindRegular || ref.Number != i+1 {
			t.Fatalf("coverage %v", f.Resolution.Coverage)
		}
	}
	// The payload is the indexer's, untouched; a person sees a better name.
	if f.Release.Title != "[ZeroCool] Jolly rancher.mkv.mkv" || f.Release.InfoHash != testfakes.HashBebopSeaDex || f.Key != "btih:"+testfakes.HashBebopSeaDex ||
		!strings.Contains(f.Release.Magnet, testfakes.HashBebopSeaDex) {
		t.Errorf("payload changed: %+v", f.Release)
	}
	if want := "[JySzE] Cowboy Bebop (SeaDex best, 274 files)"; f.Release.DisplayTitle != want || f.cand.DisplayTitle != want || f.cand.Shown() != want {
		t.Errorf("display title %q / %q", f.Release.DisplayTitle, f.cand.DisplayTitle)
	}
	if p, err := f.cand.payload(); err != nil || p.InfoHash != testfakes.HashBebopSeaDex || p.Title != "[ZeroCool] Jolly rancher.mkv.mkv" || f.cand.Size != testfakes.BebopSeaDexBytes ||
		f.cand.Files != testfakes.BebopSeaDexFiles || len(f.cand.Coverage) != 26 || f.cand.Confidence != ConfSeaDexRecord {
		t.Errorf("stored candidate %+v (%v)", f.cand, err)
	}
	a := f.Release.Attrs
	if a.Group.Value != "JySzE" || a.Group.Provenance != release.Parsed || !a.DualAudio.Value || a.DualAudio.Provenance != release.Declared ||
		!a.Batch.Value || a.Version.Value != 3 {
		t.Errorf("attributes %+v", a)
	}
	if !f.Decision.Accepted || !f.Chosen {
		t.Errorf("decision %+v chosen %v", f.Decision.Rejections, f.Chosen)
	}
	flags := strings.Join(f.Flags, ",")
	if !strings.Contains(flags, "seadex_best") || strings.Contains(flags, "low_confidence") || strings.Contains(flags, "coverage_assumed") {
		t.Errorf("flags %v", f.Flags)
	}

	// A record whose file names give no episode, with a video file per
	// regular episode: every regular episode, assumed.
	blind := liveSeaDex()
	tr := &blind.Entries[0].Torrents[0]
	tr.Group = "Some Group"
	n := 0
	for i := range tr.Files {
		if strings.HasSuffix(tr.Files[i].Name, ".mkv") {
			n++
			tr.Files[i].Name = strings.Repeat("x", n) + ".mkv"
		}
	}
	r = newLiveRig(t, &blind, nil)
	f = r.find(r.judge(quality.Default()), "[ZeroCool] Jolly rancher")
	if got := f.Resolution; len(got.Coverage) != 26 || !got.Assumed || got.Reason != ReasonSeaDexCount || got.Confidence != ConfSeaDexRecord {
		t.Errorf("blind record: %+v", got)
	}
	if a := f.Release.Attrs.Group; a.Value != "Some Group" || a.Provenance != release.Declared {
		t.Errorf("group from the record: %+v", a)
	}
	// Fewer video files than episodes and no names: nothing is assumed, and
	// the indexer's own description stands.
	tr.Files = tr.Files[:0]
	for i := 1; i <= 5; i++ {
		tr.Files = append(tr.Files, seadex.File{Name: strings.Repeat("y", i) + ".mkv", Length: 1 << 30})
	}
	r = newLiveRig(t, &blind, nil)
	f = r.find(r.judge(quality.Default()), "[ZeroCool] Jolly rancher")
	if len(f.Resolution.Coverage) != 0 || f.Release.Size != 2_905_007 || f.Release.DisplayTitle != "" || f.Decision.Accepted {
		t.Errorf("short record: %+v size %d", f.Resolution, f.Release.Size)
	}

	// SeaDex off: no overlay, and the junk title resolves to nothing.
	r = newLiveRig(t, nil, nil)
	f = r.find(r.judge(quality.Default()), "[ZeroCool] Jolly rancher")
	if len(f.Resolution.Coverage) != 0 || f.Release.Size != 2_905_007 || f.Release.DisplayTitle != "" {
		t.Errorf("without SeaDex: %+v", f.Resolution)
	}
}

// TestPerMinuteBounds: a per-minute size bound is applied with the stored
// episode lengths, and the lengths are read only for a profile that has one.
func TestPerMinuteBounds(t *testing.T) {
	r := newLiveRig(t, nil, nil)
	asked := 0
	r.e.Runtimes = func(_ context.Context, aid int) map[domain.EpisodeRef]int {
		asked++
		out := map[domain.EpisodeRef]int{}
		for _, ref := range r.wanted {
			out[ref] = 24
		}
		return out
	}
	tooLarge := func(p quality.Profile) int {
		n := 0
		for _, f := range r.judge(p).Candidates {
			for _, rej := range f.Decision.Rejections {
				if rej.Code == "size_too_large" && strings.Contains(rej.Detail, "MB per minute") {
					n++
				}
			}
		}
		return n
	}
	p := quality.Default()
	if n := tooLarge(p); n != 0 || asked != 0 {
		t.Errorf("no per-minute bound: %d rejected, lengths read %d times", n, asked)
	}
	p.Size.MaxMBPerMinute = 1
	if n := tooLarge(p); n == 0 || asked != 1 {
		t.Errorf("at most 1 MB per minute: %d rejected, lengths read %d times", n, asked)
	}
}

// TestLivePlanIsOneRelease: with all 26 regular episodes wanted the plan is
// one complete release, not the patchwork of parts and single episodes the
// first live search produced.
func TestLivePlanIsOneRelease(t *testing.T) {
	listing := liveSeaDex()

	// SeaDex preferred and listed: its pick.
	r := newLiveRig(t, &listing, nil)
	res := r.judge(quality.Default())
	if got := chosenTitles(res); len(got) != 1 || got[0] != "[JySzE] Cowboy Bebop (SeaDex best, 274 files)" || len(res.Plan.Uncovered) != 0 {
		t.Fatalf("SeaDex preferred: chose %q, uncovered %v\n%s", got, res.Plan.Uncovered, strings.Join(res.Plan.Explanation, "\n"))
	}
	if ch := res.Plan.Chosen[0]; len(ch.Covers) != 26 || len(ch.Alternatives) == 0 {
		t.Errorf("choice %+v", ch)
	}

	// SeaDex ignored: still one release, a complete Blu-ray batch. The
	// remux singles of episodes 1 and 26 score a source rung above the
	// encodes, and the remux batch covers them too.
	p := quality.Default()
	p.SeaDex = quality.SeaDexIgnore
	res = r.judge(p)
	if got := chosenTitles(res); len(got) != 1 || !strings.Contains(got[0], "BluDragon") {
		t.Fatalf("SeaDex ignored: chose %q\n%s", got, strings.Join(res.Plan.Explanation, "\n"))
	}

	// Without the remux batch: the two remux singles are a rung above every
	// complete release for their episodes only. The rest of the patchwork
	// is not better than the complete Blu-ray batch, so the batch is taken
	// whole.
	r = newLiveRig(t, nil, func(lr testfakes.LiveRelease) bool { return !strings.Contains(lr.Title, "BluDragon") })
	res = r.judge(p)
	got := chosenTitles(res)
	if len(got) != 1 || len(res.Plan.Chosen[0].Covers) != 26 || len(res.Plan.Uncovered) != 0 {
		t.Fatalf("no remux batch: chose %q\n%s", got, strings.Join(res.Plan.Explanation, "\n"))
	}
	if !strings.HasPrefix(got[0], "[Arid]") && !strings.Contains(got[0], "-CTR") {
		t.Errorf("no remux batch: chose %q, want a complete Blu-ray batch", got[0])
	}

	// The releases the first plan was made of are still judged as they
	// were: parts and singles resolve, the live-action series does not.
	for prefix, n := range map[string]int{"Cowboy Bebop S01E20-26": 7, "Cowboy Bebop 01 [BDRemux": 1, "[OZC]Cowboy Bebop Blu-ray Box E09": 1,
		"Cowboy Bebop 1-26 Complete": 26, "Cowboy Bebop (2021)": 0, "[JySzE] Cowboy Bebop [v4] OPTIONAL PATCH": 0} {
		if f := r.find(res, prefix); len(f.Resolution.Coverage) != n {
			t.Errorf("%s: %d episodes, want %d (%s)", prefix, len(f.Resolution.Coverage), n, f.Resolution.Summary)
		}
	}
}

// TestOtherWorksAreNotGrabbed: packs of the 2021 live-action series, which
// the live search of 2026-12-01 accepted as batches of the 1998 anime, are
// left to a person; the anime's own batches are still taken.
func TestOtherWorksAreNotGrabbed(t *testing.T) {
	const gb = int64(1) << 30
	liveAction := []testfakes.LiveRelease{
		{Title: "Cowboy.Bebop.S01.1080p.NF.WEB-DL.DDP5.1.Atmos.H.264-EniaHD", Size: 18 * gb, InfoHash: strings.Repeat("1", 40)},
		{Title: "Cowboy Bebop S01 2160p NF WEB-DL x265 10bit HDR DDP5 1 Atmos-HONE[rartv]", Size: 62_577_000_000, InfoHash: strings.Repeat("2", 40)},
		{Title: "【高清剧集网发布 www.BBHDTV.com】星际牛仔[杜比视界版本][全10集][简繁英字幕].Cowboy.Bebop.S01.2160p.NF.WEB-DL.DDP.5.1.Atmos.DV.H.265-BlackTV", Size: 60 * gb, InfoHash: strings.Repeat("3", 40)},
		{Title: "Cowboy.Bebop.S01.1080p.NF.WEB-DL.DDP5.1.H.264-SPWEB", Size: 15_800_000_000, InfoHash: strings.Repeat("4", 40)},
		{Title: "Cowboy.Bebop.S01.1080p.ColdFilm", Size: 5 * gb, InfoHash: strings.Repeat("5", 40)},
	}
	anime := []testfakes.LiveRelease{
		{Title: "[JySzE] Cowboy Bebop [v3] [ITBD] [1080p] [Complete]", Size: 225 * gb, InfoHash: strings.Repeat("6", 40)},
		{Title: "[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", Size: 102_802_671_525, InfoHash: strings.Repeat("7", 40)},
		{Title: "Cowboy.BeBop.S01.JAPANESE.1080p.BluRay.REMUX.AVC.TrueHD.5.1-NOGRP[rartv]", Size: 98 * gb, InfoHash: strings.Repeat("8", 40)},
	}
	for _, withYear := range []bool{true, false} {
		ctx := context.Background()
		st, err := store.Open(ctx, storetest.Path(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		// With withYear false the title index knows no year, as for an
		// RSS item of an anime whose metadata the index does not cover:
		// the engine's stored facts supply it.
		ix, titles := testfakes.LiveIndex(withYear)
		e := &Engine{Store: st, Data: func(context.Context) (*datasets.Loaded, *identify.TitleIndex, error) {
			return &datasets.Loaded{Index: ix}, titles, nil
		}, Facts: func(_ context.Context, aid int) (int, int) {
			if aid != testfakes.AIDBebop {
				t.Errorf("facts asked for aid %d", aid)
			}
			return testfakes.YearBebop, 26
		}}
		var wanted []domain.EpisodeRef
		for n := 1; n <= 26; n++ {
			wanted = append(wanted, domain.EpisodeRef{AID: testfakes.AIDBebop, Kind: domain.KindRegular, Number: n})
		}
		byKey := map[string]*indexer.Result{}
		var order []string
		for _, lr := range append(append([]testfakes.LiveRelease{}, liveAction...), anime...) {
			rel := release.Release{Title: lr.Title, Size: lr.Size, InfoHash: lr.InfoHash, Indexer: "Comet", IndexerID: "1:4", Protocol: release.Torrent, Leechers: -1}
			rel.Normalize()
			indexer.Merge(byKey, &order, rel, "Cowboy Bebop")
		}
		// No search context: the hardest case.
		results := indexer.Finish(byKey, order, nil, ix, titles)
		lib := Library{Have: map[domain.EpisodeRef]quality.Existing{}, Hashes: map[string]bool{}, AcquisitionOf: map[domain.EpisodeRef]int64{}}
		p := quality.Default()
		p.SeaDex = quality.SeaDexIgnore
		res, err := e.Judge(ctx, testfakes.AIDBebop, results, wanted, p, lib)
		if err != nil {
			t.Fatal(err)
		}
		find := func(title string) Found {
			for _, f := range res.Candidates {
				if f.Release.Title == title {
					return f
				}
			}
			t.Fatalf("no candidate %q", title)
			return Found{}
		}
		for _, lr := range liveAction {
			f := find(lr.Title)
			if !withYear && strings.Contains(lr.Title, "全10集") {
				// Without the anime's Chinese title in the index this one
				// resolves to nothing at all.
				if len(f.Resolution.Coverage) != 0 {
					t.Errorf("year=%v %q: coverage %d", withYear, lr.Title, len(f.Resolution.Coverage))
				}
				continue
			}
			if f.Decision.Accepted || f.Chosen || f.Resolution.Confidence >= e.Settings.MinConfidence {
				t.Errorf("year=%v %q can be grabbed automatically: confidence %.2f reason %s rejections %+v",
					withYear, lr.Title, f.Resolution.Confidence, f.Resolution.Reason, f.Decision.Rejections)
			}
			if len(f.Resolution.Coverage) > 0 && (!slices.Contains(f.Flags, "low_confidence") || !slices.Contains(f.Flags, "likely_other_work")) {
				t.Errorf("year=%v %q: flags %v", withYear, lr.Title, f.Flags)
			}
		}
		if f := find(liveAction[0].Title); f.Resolution.Reason != indexer.ReasonOtherWork || f.cand.Confidence != indexer.ConfOtherWork {
			t.Errorf("year=%v: Atmos web pack: %+v, stored confidence %.2f", withYear, f.Resolution, f.cand.Confidence)
		}
		if f := find(liveAction[3].Title); f.Resolution.Reason != indexer.ReasonWebBatch {
			t.Errorf("year=%v: plain web pack: %+v", withYear, f.Resolution)
		}
		for _, lr := range anime {
			f := find(lr.Title)
			if !f.Decision.Accepted || f.Resolution.Confidence != indexer.ConfBatchSized || len(f.Resolution.Coverage) != 26 || slices.Contains(f.Flags, "low_confidence") || slices.Contains(f.Flags, "likely_other_work") {
				t.Errorf("year=%v %q is not grabbable: confidence %.2f reason %s flags %v rejections %+v",
					withYear, lr.Title, f.Resolution.Confidence, f.Resolution.Reason, f.Flags, f.Decision.Rejections)
			}
		}
		if len(res.Plan.Chosen) != 1 {
			t.Fatalf("year=%v: plan %v", withYear, chosenTitles(res))
		}
		if got := res.Candidates[res.Plan.Chosen[0].Index].Release.Title; !strings.Contains(got, "BluRay.REMUX") {
			t.Errorf("year=%v: chose %q", withYear, got)
		}
	}
}

// TestInFlightFlag: a release that a live acquisition is fetching is
// in_library and in_flight; one whose acquisition reached the library is
// in_library only.
func TestInFlightFlag(t *testing.T) {
	r := newLiveRig(t, nil, nil)
	var hashes []string
	for _, res := range r.results {
		if h := res.Release.InfoHash; h != "" && len(hashes) < 3 {
			hashes = append(hashes, h)
		}
	}
	if len(hashes) < 3 {
		t.Fatalf("%d results with a hash", len(hashes))
	}
	ctx := context.Background()
	for i, state := range []string{StSubmitted, StAvailable} {
		if _, err := r.e.Store.Q().InsertAcquisition(ctx, db.InsertAcquisitionParams{AnidbAid: testfakes.AIDBebop, Ownership: "managed", State: state,
			Protocol: "torrent", InfoHash: hashes[i], Title: "x", Candidates: "[]", Action: "grab", CreatedAt: "2026-12-03T00:00:00Z", UpdatedAt: "2026-12-03T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}
	}
	res := r.judge(quality.Default())
	flags := map[string][]string{}
	for _, f := range res.Candidates {
		flags[f.Release.InfoHash] = f.Flags
	}
	for i, want := range []struct{ inLibrary, inFlight bool }{{true, true}, {true, false}, {false, false}} {
		if got := flags[hashes[i]]; slices.Contains(got, "in_library") != want.inLibrary || slices.Contains(got, "in_flight") != want.inFlight {
			t.Errorf("release %d: flags %v, want in_library %v in_flight %v", i, got, want.inLibrary, want.inFlight)
		}
	}
}

// TestJudgeKnowsTheYearTheSeriesBegan: a pack of a second season that
// carries the first season's year is kept when only the stored facts know
// the years.
func TestJudgeKnowsTheYearTheSeriesBegan(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	link := []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "500"}}
	seg := func(aid, season int) mapping.EffectiveSegment {
		return mapping.EffectiveSegment{Confidence: mapping.ConfAgreed, Segment: domain.Segment{AID: aid, Kind: domain.KindRegular, SrcStart: 1, SrcEnd: 12,
			Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "500", Ordering: mapping.OrderingAired, Season: season, HasSeason: true,
			TgtStart: 1, TgtEnd: 12, SrcPerStep: 1, TgtPerStep: 1, State: mapping.StateMapped, Source: "test"}}
	}
	eff := &mapping.Effective{
		Anime: []domain.AnimeRecord{
			{AID: 71, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Quiet Harbour"}}, Last: map[domain.EpKind]int{"R": 12}, Links: link},
			{AID: 72, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Quiet Harbour: Returns"}}, Last: map[domain.EpKind]int{"R": 12}, Links: link},
		},
		Segments: []mapping.EffectiveSegment{seg(71, 1), seg(72, 2)},
	}
	ix, titles := mapping.NewIndex(eff), identify.NewTitleIndex(eff.Anime)
	e := &Engine{Store: st, Data: func(context.Context) (*datasets.Loaded, *identify.TitleIndex, error) {
		return &datasets.Loaded{Index: ix}, titles, nil
	}, Facts: func(_ context.Context, aid int) (int, int) {
		return map[int]int{71: 2013, 72: 2017}[aid], 12
	}}
	byKey := map[string]*indexer.Result{}
	var order []string
	want := map[string]int{"Quiet Harbour (2013) S02 1080p BluRay x264-GRP": 12, "Quiet Harbour (2021) S02 1080p BluRay x264-GRP": 0}
	for _, title := range slices.Sorted(maps.Keys(want)) {
		rel := release.Release{Title: title, Size: 24 << 30, InfoHash: fmt.Sprintf("%040d", len(order)+1), Indexer: "Comet", IndexerID: "1:4", Protocol: release.Torrent, Leechers: -1}
		rel.Normalize()
		indexer.Merge(byKey, &order, rel, "rss")
	}
	lib := Library{Have: map[domain.EpisodeRef]quality.Existing{}, Hashes: map[string]bool{}, AcquisitionOf: map[domain.EpisodeRef]int64{}}
	p := quality.Default()
	p.SeaDex = quality.SeaDexIgnore
	res, err := e.Judge(ctx, 72, indexer.Finish(byKey, order, nil, ix, titles), nil, p, lib)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != len(want) {
		t.Fatalf("%d candidates", len(res.Candidates))
	}
	for _, f := range res.Candidates {
		if n := want[f.Release.Title]; len(f.Resolution.Coverage) != n {
			t.Errorf("%q: %d episodes, want %d (%s)", f.Release.Title, len(f.Resolution.Coverage), n, f.Resolution.Summary)
		}
	}
}
