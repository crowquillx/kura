package acquire

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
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
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "kura.db"))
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
