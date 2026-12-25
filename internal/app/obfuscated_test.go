package app

import (
	"fmt"
	"path"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// obfuscatedName is a usenet-style scrambled file name, as an obfuscated
// upload delivers it inside a folder named after the release.
func obfuscatedName(n int) string { return fmt.Sprintf("%032x.mkv", 0x7a1c+n) }

// addUsenetBackend adds a Decypharr usenet backend.
func (r *acqRig) addUsenetBackend() {
	r.t.Helper()
	now := r.a.Store.Now()
	_, err := r.a.Store.Q().InsertBackend(r.ctx, db.InsertBackendParams{Name: "decypharr-usenet", Kind: acquire.KindDecypharrUsenet, BaseUrl: r.dec.Server.URL, Secret: acqToken,
		Category: "kura", DownloadDir: "/downloads", Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
}

// usenetGrab adds a Decypharr usenet backend and grabs one NZB whose files
// are given, for the episodes of Kura no Shiro listed, and drives it to the
// end. It returns the acquisition.
func (r *acqRig) usenetGrab(title string, nums []int, files ...testfakes.FakeFile) db.Acquisition {
	r.t.Helper()
	ctx := r.ctx
	q := r.a.Store.Q()
	r.addUsenetBackend()
	var size int64
	for _, f := range files {
		size += f.Size
	}
	item := testfakes.Item{Title: title, Size: size, IndexerID: 2, Indexer: "Usenet", NyaaID: 108, Usenet: true, Published: at}
	url := r.prow.DownloadURL(item)
	r.dec.NZB(url, title, false, files...)
	var eps []domain.EpisodeRef
	for _, n := range nums {
		eps = append(eps, domain.EpisodeRef{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: n})
	}
	id, err := r.engine().Grab(ctx, acquire.GrabInput{AID: testfakes.AIDShiro, ProfileID: r.profile, Claims: eps, Cause: "test",
		Candidates: []acquire.Candidate{{Key: "u", Title: title, Protocol: "usenet", DownloadURL: url, Size: size, Coverage: eps, Confidence: 0.8}}})
	r.must(err)
	r.must(r.drive())
	a, err := q.GetAcquisition(ctx, id)
	r.must(err)
	if a.State != acquire.StAvailable || a.ImportStep != "settled" {
		r.t.Fatalf("state %s step %s (%s)", a.State, a.ImportStep, a.LastError)
	}
	return a
}

// identOf returns the current identification and the stored hints of the
// asset whose path ends in name.
func (r *acqRig) identOf(name string) (db.Identification, importer.Hints) {
	r.t.Helper()
	assets, err := r.a.Store.Q().ListAssets(r.ctx)
	r.must(err)
	for _, a := range assets {
		if path.Base(a.RelPath) != name {
			continue
		}
		full, err := r.a.Store.Q().GetAsset(r.ctx, a.ID)
		r.must(err)
		ident, err := r.a.Store.Q().GetCurrentIdentification(r.ctx, a.ID)
		r.must(err)
		return ident, importer.DecodeHints(full.IdentHints)
	}
	r.t.Fatalf("no asset named %s", name)
	return db.Identification{}, importer.Hints{}
}

// TestObfuscatedUsenetEpisode: a usenet grab for one episode whose only file
// has a scrambled name is identified as that episode and published, through
// the acquisition's import step.
func TestObfuscatedUsenetEpisode(t *testing.T) {
	r := newAcqRig(t)
	name := obfuscatedName(3)
	r.usenetGrab(relUsenet, []int{3}, testfakes.FakeFile{Name: name, Size: 800 << 20})
	ident, hints := r.identOf(name)
	if ident.Status != identify.StatusAuto || ident.Tier != string(domain.TierInferred) || ident.Confidence != identify.ConfGrab {
		t.Fatalf("identification %+v", ident)
	}
	if hints.GrabFiles != 1 || hints.Context == nil || len(hints.Context.Wanted) != 1 {
		t.Errorf("hints %+v", hints)
	}
	if _, target := linkFor(r.links(), "S01E03"); !strings.HasSuffix(target, "/"+relUsenet+"/"+name) {
		t.Fatalf("links %v", r.links())
	}
	r.assertMountUntouched()
}

// TestObfuscatedUsenetPackBySize: an obfuscated usenet pack whose files have
// the exact sizes of a SeaDex-listed batch takes the batch's file names.
// SeaDex's record has an info hash the usenet acquisition does not; size
// alone decides, one-to-one.
func TestObfuscatedUsenetPackBySize(t *testing.T) {
	r := newAcqRig(t)
	listed := map[string]int64{}
	var files []testfakes.FakeFile
	for i, f := range batchFiles() {
		listed[f.Name] = f.Size
		files = append(files, testfakes.FakeFile{Name: obfuscatedName(i + 1), Size: f.Size})
	}
	r.sea.Set(testfakes.AniListShiro, testfakes.SeaDexTorrent{InfoHash: h40('c'), Tracker: "Nyaa", Group: "Kulot", IsBest: true, Files: listed})
	r.must(r.a.SetSeaDexConfig(r.ctx, seadex.Config{Enabled: true, BaseURL: r.sea.Server.URL}))
	r.usenetGrab(relBatch, []int{1, 2, 3, 4}, files...)
	links := r.links()
	for i := range files {
		name := obfuscatedName(i + 1)
		ident, hints := r.identOf(name)
		if ident.Status != identify.StatusAuto || ident.Tier != string(domain.TierInferred) || ident.Confidence != identify.ConfManifestSize {
			t.Errorf("%s: identification %+v", name, ident)
		}
		if len(hints.Manifest) != 1 || hints.Manifest[0].MatchedBy != identify.MatchedBySize || hints.Manifest[0].Size != files[i].Size {
			t.Errorf("%s: hints %+v", name, hints.Manifest)
		}
		if _, target := linkFor(links, fmt.Sprintf("S01E%02d", i+1)); path.Base(target) != name {
			t.Errorf("episode %d links to %q; links %v", i+1, target, links)
		}
	}
	r.assertMountUntouched()
}
