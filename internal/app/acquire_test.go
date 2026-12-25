package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/store/storetest"
	"github.com/crowquillx/kura/internal/testfakes"
	"github.com/crowquillx/kura/internal/worker"
)

const (
	acqToken = "decypharr-token-0123456789"
	acqKey   = "prowlarr-key-0123456789"
)

func h40(c byte) string { return strings.Repeat(string(c), 40) }

// recNotifier records the directories the media server was told about.
type recNotifier struct {
	mu   sync.Mutex
	dirs []string
}

func (n *recNotifier) Name() string { return "fake" }
func (n *recNotifier) ScanDir(_ context.Context, dir string) (mediaserver.ScanResult, error) {
	n.mu.Lock()
	n.dirs = append(n.dirs, dir)
	n.mu.Unlock()
	return mediaserver.ScanResult{Path: dir, Attempts: 1}, nil
}
func (n *recNotifier) Check(context.Context) (mediaserver.CheckResult, error) {
	return mediaserver.CheckResult{OK: true}, nil
}
func (n *recNotifier) seen() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.dirs...)
}

// acqRig is a whole installation on fakes: datasets, a debrid mount in a
// MemFS, Decypharr, Prowlarr, SeaDex, one presentation on real disk.
type acqRig struct {
	t        *testing.T
	ctx      context.Context
	dir      string
	pub      string
	a        *App
	mem      *fsmeta.MemFS
	dec      *testfakes.Decypharr
	prow     *testfakes.Prowlarr
	sea      *testfakes.SeaDex
	notifier *recNotifier
	monitor  int64
	profile  int64
	hook     func(string) error
}

var at = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

const (
	relSubs   = "[SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234].mkv"
	relErai   = "[Erai-raws] Kura no Shiro - 03v2 [1080p][Multiple Subtitle].mkv"
	relDub    = "[AniLibria] Kura no Shiro (01-04) [WEBRip 1080p] [RUS Dub]"
	relZoku   = "[SubsPlease] Kura no Shiro Zoku - 03 (1080p) [0000AAAA].mkv"
	relBatch  = "[Kulot] Kura no Shiro (01-04) [BD 1080p HEVC FLAC] [Batch]"
	relUsenet = "Kura.no.Shiro.S01E03.1080p.WEB-DL.AAC2.0.H.264-VARYG"
)

func nyaa(title string, hash byte, id int, files int, size int64) testfakes.Item {
	return testfakes.Item{Title: title, InfoHash: h40(hash), Size: size, Files: files, Seeders: 10, IndexerID: 1, Indexer: "Nyaa", NyaaID: id, Published: at}
}

func batchFiles() []testfakes.FakeFile {
	var out []testfakes.FakeFile
	for n := 1; n <= 4; n++ {
		out = append(out, testfakes.FakeFile{Name: fmt.Sprintf("[Kulot] Kura no Shiro - %02d [BD 1080p HEVC FLAC].mkv", n), Size: int64(1_000_000_000 + n)})
	}
	return out
}

func newAcqRig(t *testing.T) *acqRig {
	t.Helper()
	r := &acqRig{t: t, ctx: context.Background(), dir: storetest.Dir(t), pub: filepath.Join(t.TempDir(), "anime"), mem: fsmeta.NewMemFS(), notifier: &recNotifier{}}
	r.must(os.MkdirAll(r.pub, 0o755))
	r.must(r.mem.Mount("/mnt/debrid", 7))
	r.dec = testfakes.NewDecypharr(acqToken, r.mem, "/downloads", "/mnt/debrid")
	t.Cleanup(r.dec.Close)
	// The first season as the indexer lists it at the start: the best
	// release of episode 3 is not in the debrid cache, the next one is.
	r.prow = testfakes.NewProwlarr(acqKey,
		nyaa(relErai, 'b', 102, 1, 710<<20),
		nyaa(relSubs, 'a', 101, 1, 700<<20),
		nyaa(relDub, 'd', 104, 4, 3<<30),
		nyaa(relZoku, 'e', 105, 1, 700<<20))
	t.Cleanup(r.prow.Close)
	r.sea = testfakes.NewSeaDex()
	t.Cleanup(r.sea.Close)
	r.dec.Torrent(h40('b'), relErai, false, testfakes.FakeFile{Name: relErai, Size: 710 << 20})
	r.dec.Torrent(h40('a'), relSubs, true, testfakes.FakeFile{Name: relSubs, Size: 700 << 20})
	r.dec.Torrent(h40('c'), relBatch, true, batchFiles()...)
	r.open()
	ctx := r.ctx
	lists, animap, err := testfakes.WriteDatasets(t.TempDir())
	r.must(err)
	_, err = r.a.Datasets().ImportFile(ctx, "anime-lists", lists)
	r.must(err)
	_, err = r.a.Datasets().ImportFile(ctx, "animap", animap)
	r.must(err)
	r.must(r.a.Reload(ctx))
	r.must(r.a.UpsertRoot(ctx, "debrid", "mount", "/mnt/debrid", "/media/remote", "__all__", false))
	q := r.a.Store.Q()
	now := r.a.Store.Now()
	_, err = q.InsertPresentation(ctx, db.InsertPresentationParams{Name: "anime", RootPath: r.pub, Mode: "anidb", NamingOptions: "{}", CreatedAt: now})
	r.must(err)
	invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingPublishAuto: raw(true)})
	if err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	r.must(r.a.SetMediaServer(ctx, mediaserver.Config{Enabled: true, Kind: "silo", BaseURL: "http://silo.invalid", APIKey: "k"}))
	_, err = q.InsertBackend(ctx, db.InsertBackendParams{Name: "decypharr", Kind: acquire.KindDecypharrTorrent, BaseUrl: r.dec.Server.URL, Secret: acqToken,
		Category: "kura", DownloadDir: "/downloads", Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	_, err = q.InsertIndexer(ctx, db.InsertIndexerParams{Name: "prowlarr", Kind: indexer.KindProwlarr, BaseUrl: r.prow.Server.URL, ApiKey: acqKey, Enabled: 1, Rss: 1,
		Categories: "[]", RatePerMinute: 30, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	doc, _ := json.Marshal(quality.Default())
	r.profile, err = q.InsertQualityProfile(ctx, db.InsertQualityProfileParams{Name: "default", SchemaVersion: quality.SchemaVersion, Document: string(doc), CreatedAt: now, UpdatedAt: now})
	r.must(err)
	r.monitor, err = q.InsertMonitor(ctx, db.InsertMonitorParams{AnidbAid: testfakes.AIDShiro, Mode: monitor.ModeAll, ProfileID: r.profile, Episodes: "[]", Baseline: "{}",
		Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	return r
}

// open opens the application on the rig's data directory. Calling it again
// after close is a restart: nothing but the database and the filesystems
// carries over.
func (r *acqRig) open() {
	r.t.Helper()
	a, err := Open(r.ctx, Options{DataDir: r.dir, FS: func() (fsmeta.FS, error) { return r.mem, nil }, NotifyDebounce: 5 * time.Millisecond,
		NewNotifier: func(mediaserver.Config, bool, func(mediaserver.Attempt)) mediaserver.Notifier { return r.notifier },
		TuneIndexer: func(c *indexer.Config) { c.RatePerMinute, c.CacheTTL = -1, -1 },
		TuneSeaDex:  func(c *seadex.Client) { c.HTTP().Sleep = func(context.Context, time.Duration) error { return nil } }})
	r.must(err)
	r.a = a
	r.a.SetAcquireHook(func(p string) error {
		if r.hook != nil {
			return r.hook(p)
		}
		return nil
	}, func(s *acquire.Settings) { s.PollInterval, s.Polls = time.Millisecond, 2 })
	r.t.Cleanup(func() { a.Close() })
	if r.a.DataStatus().Loaded || r.monitor != 0 {
		r.must(r.a.Reload(r.ctx))
	}
}

func (r *acqRig) restart() {
	r.t.Helper()
	r.must(r.a.Close())
	r.open()
	r.must(r.a.RecoverAll(r.ctx))
}

func (r *acqRig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *acqRig) engine() *acquire.Engine {
	r.t.Helper()
	e, err := r.a.AcquireEngine(r.ctx)
	r.must(err)
	return e
}

// drive advances every active acquisition until none has work left that
// can be done now, and returns the first error.
func (r *acqRig) drive() error {
	for i := 0; i < 20; i++ {
		e := r.engine()
		ids, err := e.Active(r.ctx)
		if err != nil {
			return err
		}
		progressed := false
		for _, id := range ids {
			res, err := e.Advance(r.ctx, id)
			if err != nil {
				return err
			}
			progressed = progressed || !res.Waiting
		}
		if len(ids) == 0 || !progressed {
			return nil
		}
	}
	return errors.New("the acquisitions did not settle")
}

// notify runs the pending media-server notification jobs.
func (r *acqRig) notify() {
	r.t.Helper()
	time.Sleep(20 * time.Millisecond)
	for {
		l, err := r.a.Store.LeaseJob(r.ctx, KindNotify, "test", time.Minute)
		if errors.Is(err, sql.ErrNoRows) || l == nil {
			return
		}
		r.must(err)
		res, err := r.a.Handlers()[KindNotify](r.ctx, worker.Job{ID: l.JobID, Kind: l.Kind, Payload: []byte(l.Payload), Beat: func(context.Context) error { return nil }})
		r.must(err)
		r.must(r.a.Store.CompleteJob(r.ctx, l, res))
	}
}

func (r *acqRig) acquisitions() []db.Acquisition {
	r.t.Helper()
	rows, err := r.a.Store.Q().ListAcquisitions(r.ctx)
	r.must(err)
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows
}

func (r *acqRig) history(id int64) []string {
	r.t.Helper()
	rows, err := r.a.Store.Q().ListAcquisitionHistory(r.ctx, id)
	r.must(err)
	var out []string
	for _, h := range rows {
		out = append(out, h.FromState+">"+h.ToState+":"+h.Cause)
	}
	return out
}

// links reads the published tree from disk: link path relative to the
// presentation root, to its target.
func (r *acqRig) links() map[string]string {
	r.t.Helper()
	out := map[string]string{}
	r.must(filepath.WalkDir(r.pub, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(r.pub, p)
			out[rel] = target
		}
		return nil
	}))
	return out
}

func linkFor(links map[string]string, episode string) (path, target string) {
	for p, t := range links {
		if strings.Contains(filepath.Base(p), episode) {
			return p, t
		}
	}
	return "", ""
}

// assertMountUntouched is the guard: everything the backend put on the
// mount is still there with its size, and nothing else is. Kura has no way
// to change a mount (fsmeta.FS has no mutating method); this checks the
// outcome as well as the construction.
func (r *acqRig) assertMountUntouched() {
	r.t.Helper()
	want := r.dec.MountPaths()
	got := map[string]int64{}
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := r.mem.ReadDir(r.ctx, dir)
		r.must(err)
		for _, e := range entries {
			p := dir + "/" + e.Name
			if e.Type == fsmeta.TypeDir {
				walk(p)
				continue
			}
			info, err := r.mem.Lstat(r.ctx, p)
			r.must(err)
			got[p] = info.Size
		}
	}
	walk("/mnt/debrid/__all__")
	if !reflect.DeepEqual(got, want) {
		r.t.Fatalf("the mount changed under Kura:\n got  %v\n want %v", got, want)
	}
	if v := r.mem.Violations(); len(v) != 0 {
		r.t.Fatalf("content was opened: %v", v)
	}
}

func eventKinds(t *testing.T, a *App, kind string) int {
	t.Helper()
	rows, err := a.Store.Q().ListEventsAfter(context.Background(), db.ListEventsAfterParams{ID: 0, Limit: 100000})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range rows {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// TestUpgradeTargetUnderSonarrProfile: the SeaDex pick is grabbed over a
// release at Sonarr's cutoff, ranks lower by Sonarr's rules, and is still
// what the library publishes; a second search then grabs nothing. The stored
// score of the replaced file is from another profile and does not count.
func TestUpgradeTargetUnderSonarrProfile(t *testing.T) {
	r := newAcqRig(t)
	ctx, q := r.ctx, r.a.Store.Q()
	p := quality.Default()
	p.SeaDex = quality.SeaDexUpgradeTarget
	p.Arr = &quality.Arr{UpgradeAllowed: true, Cutoff: 3, Qualities: []quality.ArrQualityItem{
		{ID: 7, Name: "Bluray-1080p", Allowed: true, Qualities: []quality.ArrQuality{{ID: 7, Name: "Bluray-1080p", Source: "bluray", Resolution: 1080}}},
		{ID: 3, Name: "TV and WEB", Allowed: true, Qualities: []quality.ArrQuality{{ID: 9, Name: "HDTV-1080p", Source: "television", Resolution: 1080},
			{ID: 3, Name: "WEBDL-1080p", Source: "web", Resolution: 1080}, {ID: 15, Name: "WEBRip-1080p", Source: "webRip", Resolution: 1080}}}}}
	doc, _ := json.Marshal(p)
	_, err := q.UpdateQualityProfile(ctx, db.UpdateQualityProfileParams{Name: "sonarr", SchemaVersion: quality.SchemaVersion, Document: string(doc), UpdatedAt: r.a.Store.Now(), ID: r.profile})
	r.must(err)
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, false)
	r.must(err)
	r.must(r.drive())
	if _, target := linkFor(r.links(), "S01E03"); len(rep.Grabbed) != 1 || !strings.Contains(target, relSubs) {
		t.Fatalf("first grab %+v, link %q", rep, target)
	}
	assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: rep.Grabbed[0], Valid: true})
	r.must(err)
	for _, as := range assets {
		r.must(q.SetAssetQualityScore(ctx, db.SetAssetQualityScoreParams{QualityScore: sql.NullInt64{Int64: 9_000_000_000_000, Valid: true}, ID: as.ID}))
	}

	r.prow.Add(nyaa(relBatch, 'c', 103, 4, 4_000_000_010))
	files := map[string]int64{}
	for _, f := range batchFiles() {
		files[f.Name] = f.Size
	}
	r.sea.Set(testfakes.AniListShiro, testfakes.SeaDexTorrent{InfoHash: h40('c'), Tracker: "Nyaa", Group: "Kulot", IsBest: true, Files: files})
	r.must(r.a.SetSeaDexConfig(ctx, seadex.Config{Enabled: true, BaseURL: r.sea.Server.URL}))
	rep, err = r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	if len(rep.Grabbed) != 1 {
		t.Fatalf("the pick was not grabbed: %+v", rep)
	}
	r.must(r.drive())
	if _, target := linkFor(r.links(), "S01E03"); !strings.Contains(target, relBatch) {
		t.Errorf("episode 3 is published from %q, want the pick", target)
	}
	m, err := q.GetMonitor(ctx, r.monitor)
	r.must(err)
	if wants, _, _, err := r.engine().WantedOf(ctx, m); err != nil || len(wants) != 0 {
		t.Errorf("wanted with the pick in the library: %+v %v", wants, err)
	}
}

// TestUpgradeInFlightAcrossScoreScales: an upgrade whose stored score is from
// an older scale is published when it arrives, and a custom format that only
// the indexer's title matches still counts for it.
func TestUpgradeInFlightAcrossScoreScales(t *testing.T) {
	const web = "[Web] Kura no Shiro - 02 [WEB-DL 1080p].mkv"
	for _, tc := range []struct{ name, title, file string }{
		{"a better quality", "[Disc] Kura no Shiro - 02 [BD 1080p].mkv", "[Disc] Kura no Shiro - 02 [BD 1080p].mkv"},
		{"a format in the title only", "[Dual] Kura no Shiro - 02 [WEB-DL 1080p] (Both Dubs)", "[Dual] Kura no Shiro - 02 [WEB-DL 1080p].mkv"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAcqRig(t)
			p := quality.Default()
			p.Arr = &quality.Arr{UpgradeAllowed: true, Cutoff: 7, Qualities: []quality.ArrQualityItem{
				{ID: 1, Name: "SDTV", Allowed: true, Qualities: []quality.ArrQuality{{ID: 1, Name: "SDTV", Source: "television", Resolution: 480}}},
				{ID: 9, Name: "HDTV-1080p", Allowed: true, Qualities: []quality.ArrQuality{{ID: 9, Name: "HDTV-1080p", Source: "television", Resolution: 1080}}},
				{ID: 3, Name: "WEBDL-1080p", Allowed: true, Qualities: []quality.ArrQuality{{ID: 3, Name: "WEBDL-1080p", Source: "web", Resolution: 1080}}},
				{ID: 7, Name: "Bluray-1080p", Allowed: true, Qualities: []quality.ArrQuality{{ID: 7, Name: "Bluray-1080p", Source: "bluray", Resolution: 1080}}}},
				Formats: []quality.ArrFormat{{ID: 1, Name: "Both dubs", Score: 100, Specifications: []quality.ArrSpec{
					{Name: "title", Implementation: quality.ArrSpecTitle, Pattern: "Both Dubs", Required: true}}}}}
			doc, _ := json.Marshal(p)
			_, err := r.a.Store.Q().UpdateQualityProfile(r.ctx, db.UpdateQualityProfileParams{Name: "sonarr", SchemaVersion: quality.SchemaVersion, Document: string(doc), UpdatedAt: r.a.Store.Now(), ID: r.profile})
			r.must(err)
			grab := func(title, file string, hash byte, size int64, score int) {
				t.Helper()
				rel := release.Release{Title: title, Size: size, Protocol: release.Torrent}
				rel.Normalize()
				r.dec.Torrent(h40(hash), title, true, testfakes.FakeFile{Name: file, Size: size})
				eps := []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 2}}
				_, err := r.engine().Grab(r.ctx, acquire.GrabInput{AID: testfakes.AIDShiro, ProfileID: r.profile, Claims: eps, Cause: "test",
					Candidates: []acquire.Candidate{{Title: title, Protocol: release.Torrent, InfoHash: h40(hash), Magnet: "magnet:?xt=urn:btih:" + h40(hash),
						Size: size, Attrs: rel.Attrs, Coverage: eps, Score: score}}})
				r.must(err)
				r.must(r.drive())
			}
			grab(web, web, '1', 700_000_000, 3_000_000_000)
			grab(tc.title, tc.file, '2', 600_000_000, 4_000_000_000)
			if _, target := linkFor(r.links(), "S01E02"); !strings.HasSuffix(target, "/"+tc.file) {
				t.Errorf("episode 2 is published from %q, want the upgrade", target)
			}
		})
	}
}

// TestAcquisitionEndToEnd: monitor, wanted, search, decision, submit, the
// not-cached fallback, available, import, identify, publish, notify; then
// an upgrade that retargets the same link.
func TestAcquisitionEndToEnd(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	e := r.engine()

	// Wanted: all four episodes are missing.
	m, err := r.a.Store.Q().GetMonitor(ctx, r.monitor)
	r.must(err)
	wants, _, _, err := e.WantedOf(ctx, m)
	r.must(err)
	if len(wants) != 4 || wants[0].Reason != monitor.ReasonMissing {
		t.Fatalf("wanted %+v", wants)
	}

	rep, err := e.RunMonitorSearch(ctx, r.monitor, false)
	r.must(err)
	if len(rep.Grabbed) != 1 || rep.Candidates != 4 || rep.Accepted != 2 || rep.Uncovered != 3 {
		t.Fatalf("search report %+v", rep)
	}
	acq := rep.Grabbed[0]
	a, err := r.a.Store.Q().GetAcquisition(ctx, acq)
	r.must(err)
	// The v2 release scores higher and is tried first; the other release
	// of the episode is its fallback. The dub pack and the other season
	// are not candidates at all.
	var cands []acquire.Candidate
	r.must(json.Unmarshal([]byte(a.Candidates), &cands))
	if a.State != acquire.StPending || len(cands) != 2 || cands[0].Title != relErai || cands[1].Title != relSubs {
		t.Fatalf("acquisition %+v candidates %d", a, len(cands))
	}
	r.must(r.drive())

	a, _ = r.a.Store.Q().GetAcquisition(ctx, acq)
	if a.State != acquire.StAvailable || a.ImportStep != "settled" || a.InfoHash != h40('a') || a.Title != relSubs {
		t.Fatalf("after driving: state %s step %q hash %s title %s (%s)", a.State, a.ImportStep, a.InfoHash, a.Title, a.LastError)
	}
	wantHistory := []string{">pending:monitor search", "pending>searching:started", "searching>not_cached:torrent_not_cached",
		"not_cached>searching:next_candidate", "searching>submitted:accepted", "submitted>available:backend_complete"}
	if got := r.history(acq); !reflect.DeepEqual(got, wantHistory) {
		t.Fatalf("history\n got  %q\n want %q", got, wantHistory)
	}
	if r.dec.Adds[h40('b')] != 1 || r.dec.Adds[h40('a')] != 1 || r.dec.QueueLen() != 1 {
		t.Fatalf("adds %v queue %d", r.dec.Adds, r.dec.QueueLen())
	}
	// The cache miss is on the blocklist, with an expiry.
	blocks, err := r.a.Store.Q().ListBlocklist(ctx)
	r.must(err)
	if len(blocks) != 1 || blocks[0].Key != "btih:"+h40('b') || blocks[0].Reason != "not_cached" || !blocks[0].ExpiresAt.Valid {
		t.Fatalf("blocklist %+v", blocks)
	}

	// Imported: one asset with the info hash, the exact size, the score and
	// the acquisition; identified as episode 3 from the release name and
	// the search context.
	assets, err := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: acq, Valid: true})
	r.must(err)
	if len(assets) != 1 || assets[0].InfoHash != h40('a') || assets[0].Size != 700<<20 || !assets[0].QualityScore.Valid ||
		assets[0].RelPath != "__all__/"+relSubs+"/"+relSubs {
		t.Fatalf("assets %+v", assets)
	}
	ident, err := r.a.Store.Q().GetCurrentIdentification(ctx, assets[0].ID)
	r.must(err)
	if ident.Status != "auto" || ident.Tier != "inferred" || ident.Confidence != 0.80 || ident.ContentVerified != 0 {
		t.Fatalf("identification %+v", ident)
	}
	// Published, and the media server told.
	links := r.links()
	linkPath, target := linkFor(links, "S01E03")
	if len(links) != 1 || target != "/media/remote/__all__/"+relSubs+"/"+relSubs {
		t.Fatalf("links %v", links)
	}
	r.notify()
	if dirs := r.notifier.seen(); len(dirs) != 1 || dirs[0] != filepath.Dir(filepath.Join(r.pub, linkPath)) {
		t.Fatalf("media-server notifications %v, link %s", dirs, linkPath)
	}
	if n := eventKinds(t, r.a, "acquisition.transition"); n != len(wantHistory) {
		t.Fatalf("%d acquisition.transition events, want %d", n, len(wantHistory))
	}
	r.assertMountUntouched()

	// Nothing more to grab for episode 3; the other three are still wanted
	// and nothing covers them. A second and third search grab nothing.
	for i := 0; i < 2; i++ {
		rep, err = r.engine().RunMonitorSearch(ctx, r.monitor, true)
		r.must(err)
		if len(rep.Grabbed) != 0 {
			t.Fatalf("a repeated search grabbed %v: %v", rep.Grabbed, rep.Reasons)
		}
	}
	if rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, false); err != nil || rep.Skipped == "" {
		t.Fatalf("the floor between searches was not kept: %+v %v", rep, err)
	}

	// --- Upgrade: a Blu-ray batch appears, and SeaDex lists it as best. ---
	r.prow.Add(nyaa(relBatch, 'c', 103, 4, 4_000_000_010))
	files := map[string]int64{}
	for _, f := range batchFiles() {
		files[f.Name] = f.Size
	}
	r.sea.Set(testfakes.AniListShiro, testfakes.SeaDexTorrent{InfoHash: h40('c'), Tracker: "Nyaa", Group: "Kulot", IsBest: true, Files: files})
	r.must(r.a.SetSeaDexConfig(ctx, seadex.Config{Enabled: true, BaseURL: r.sea.Server.URL}))
	episodeRow := func() int64 {
		rows, err := r.a.Store.Q().ListAssetEpisodes(ctx)
		r.must(err)
		for _, row := range rows {
			if row.AssetID == assets[0].ID {
				return row.EpisodeID
			}
		}
		return 0
	}
	epBefore := episodeRow()

	rep, err = r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	if len(rep.Grabbed) != 1 {
		t.Fatalf("upgrade search: %+v", rep)
	}
	up := rep.Grabbed[0]
	old, _ := r.a.Store.Q().GetAcquisition(ctx, acq)
	if old.State != acquire.StReplacementPending {
		t.Fatalf("the old acquisition is %s while its replacement is on its way", old.State)
	}
	if _, target := linkFor(r.links(), "S01E03"); target != "/media/remote/__all__/"+relSubs+"/"+relSubs {
		t.Fatal("the link moved before the replacement was available")
	}
	r.must(r.drive())
	upRow, _ := r.a.Store.Q().GetAcquisition(ctx, up)
	if upRow.State != acquire.StAvailable || upRow.ImportStep != "settled" || upRow.InfoHash != h40('c') {
		t.Fatalf("upgrade: %+v", upRow)
	}
	links = r.links()
	newPath, newTarget := linkFor(links, "S01E03")
	wantTarget := "/media/remote/__all__/" + relBatch + "/[Kulot] Kura no Shiro - 03 [BD 1080p HEVC FLAC].mkv"
	if len(links) != 4 || newPath != linkPath || newTarget != wantTarget {
		t.Fatalf("after the upgrade: %d links; episode 3 at %q -> %q, want the same path %q -> %q", len(links), newPath, newTarget, linkPath, wantTarget)
	}
	// The episode identity is the same row; the old asset still says what
	// it is, and is retired.
	if episodeRow() != 0 && episodeRow() != epBefore {
		t.Fatal("the episode row changed")
	}
	eps, err := r.a.Store.Q().ListEpisodes(ctx)
	r.must(err)
	if len(eps) != 4 {
		t.Fatalf("%d episode rows, want 4", len(eps))
	}
	oldAsset, _ := r.a.Store.Q().GetAsset(ctx, assets[0].ID)
	old, _ = r.a.Store.Q().GetAcquisition(ctx, acq)
	if old.State != acquire.StRetired || oldAsset.State != "retired" {
		t.Fatalf("old acquisition %s, old asset %s", old.State, oldAsset.State)
	}
	if h := r.history(acq); h[len(h)-1] != "replacement_pending>retired:replaced_and_unreferenced" {
		t.Fatalf("old history %q", h)
	}
	// The manifest evidence raised the confidence of the batch files; the
	// tier is still "inferred".
	upAssets, _ := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: up, Valid: true})
	if len(upAssets) != 4 {
		t.Fatalf("%d assets", len(upAssets))
	}
	for _, as := range upAssets {
		id, err := r.a.Store.Q().GetCurrentIdentification(ctx, as.ID)
		r.must(err)
		if id.Status != "auto" || id.Confidence != 0.90 || id.Tier != "inferred" {
			t.Fatalf("asset %s: %+v", as.RelPath, id)
		}
	}
	// remove_replaced is off: no destructive call was made, none audited.
	audit, err := r.a.Store.Q().ListBackendAudit(ctx, 100)
	r.must(err)
	if len(audit) != 0 || r.dec.QueueDeletes != 0 || len(r.dec.DebridRemoves) != 0 || r.dec.QueueLen() != 2 {
		t.Fatalf("audit %v, queue deletes %d, debrid removes %v, queue %d", audit, r.dec.QueueDeletes, r.dec.DebridRemoves, r.dec.QueueLen())
	}
	r.notify()
	if dirs := r.notifier.seen(); len(dirs) < 2 {
		t.Fatalf("the media server was not told about the upgrade: %v", dirs)
	}
	r.assertMountUntouched()
	if r.dec.ConfigCalls != 0 {
		t.Fatal("get_config was called")
	}

	// Everything is at the cutoff now: nothing is wanted.
	m, _ = r.a.Store.Q().GetMonitor(ctx, r.monitor)
	if wants, _, _, err := r.engine().WantedOf(ctx, m); err != nil || len(wants) != 0 {
		t.Fatalf("wanted after the upgrade: %+v %v", wants, err)
	}

	// A re-identification of everything keeps the acquired identities: the
	// hints are stored with the assets.
	imp, err := r.a.Engine(ctx)
	r.must(err)
	stats, err := imp.Reidentify(ctx)
	r.must(err)
	if stats.Created != 0 {
		t.Fatalf("re-identification changed %d identifications", stats.Created)
	}
}

// TestRemoveReplacedIsAudited: with acquire.remove_replaced on, retiring a
// managed acquisition asks the backend, through its API, to remove the
// content, and both the request and the outcome are in the audit table.
func TestRemoveReplacedIsAudited(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	raw, _ := json.Marshal(true)
	if invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingRemoveReplaced: raw}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	_, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	r.prow.Add(nyaa(relBatch, 'c', 103, 4, 4_000_000_010))
	_, err = r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	audit, err := r.a.Store.Q().ListBackendAudit(ctx, 100)
	r.must(err)
	if len(audit) != 2 || audit[1].Outcome != "requested" || audit[0].Outcome != "ok" || audit[0].Action != "remove" || audit[0].InfoHash != h40('a') {
		t.Fatalf("audit %+v", audit)
	}
	if !reflect.DeepEqual(r.dec.DebridRemoves, []string{h40('a')}) {
		t.Fatalf("debrid removes %v", r.dec.DebridRemoves)
	}
	// The backend removed its own content; Kura touched nothing.
	r.assertMountUntouched()
	if _, target := linkFor(r.links(), "S01E03"); !strings.Contains(target, "[Kulot]") {
		t.Fatalf("episode 3 points at %s", target)
	}
}

// TestDuplicateGrabPrevention: while an acquisition for an episode is on
// its way, a second monitor search, an RSS sync and a direct grab for the
// same episode all create nothing.
func TestDuplicateGrabPrevention(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.dec.HoldLinks = true // complete at the backend, folder not there yet
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	if len(rep.Grabbed) != 1 {
		t.Fatalf("%+v", rep)
	}
	r.must(r.drive())
	a, _ := r.a.Store.Q().GetAcquisition(ctx, rep.Grabbed[0])
	if a.State != acquire.StSubmitted {
		t.Fatalf("state %s", a.State)
	}
	// Concurrent searches of the same monitor, as two workers would run.
	var wg sync.WaitGroup
	results := make([]acquire.SearchReport, 4)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = r.engine().RunMonitorSearch(ctx, r.monitor, true)
		}(i)
	}
	wg.Wait()
	for _, res := range results {
		if len(res.Grabbed) != 0 || res.InFlight != 1 {
			t.Fatalf("a concurrent search grabbed: %+v", res)
		}
	}
	rss, err := r.engine().RSSSync(ctx, nil)
	r.must(err)
	if len(rss.Grabbed) != 0 || rss.Items != 4 || rss.Matched == 0 {
		t.Fatalf("rss %+v", rss)
	}
	ep3 := []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 3}}
	_, err = r.engine().Grab(ctx, acquire.GrabInput{AID: testfakes.AIDShiro, Claims: ep3,
		Candidates: []acquire.Candidate{{Title: "x", Protocol: "torrent", InfoHash: h40('9'), Magnet: "magnet:?xt=urn:btih:" + h40('9'), Coverage: ep3}}})
	if !errors.Is(err, acquire.ErrDuplicate) {
		t.Fatalf("a direct second grab: %v", err)
	}
	if n := len(r.acquisitions()); n != 1 {
		t.Fatalf("%d acquisitions", n)
	}
	// The job dedupe key is the other half: one search job per monitor.
	id1, created1, err := r.a.EnqueueMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	id2, created2, err := r.a.EnqueueMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	if !created1 || created2 || id1 != id2 {
		t.Fatalf("search jobs %d/%v %d/%v", id1, created1, id2, created2)
	}
	// The folder appears; the one acquisition completes.
	r.dec.ReleaseLinks()
	r.must(r.drive())
	if a, _ := r.a.Store.Q().GetAcquisition(ctx, a.ID); a.State != acquire.StAvailable || a.ImportStep != "settled" {
		t.Fatalf("state %s step %s", a.State, a.ImportStep)
	}
	// RSS grabs when the decision says so: with nothing in flight, the
	// batch in the feed is taken for the three missing episodes.
	r.prow.Add(nyaa(relBatch, 'c', 103, 4, 4_000_000_010))
	r.restart() // drops the RSS response cache, like a later sync would
	rss, err = r.engine().RSSSync(ctx, nil)
	r.must(err)
	if len(rss.Grabbed) != 1 || rss.Indexers[0].Grabbed != 1 {
		t.Fatalf("rss after the batch appeared: %+v", rss)
	}
}

var crashPoints = []string{"pending", "selected", "after_submit", "submitted", "complete_seen", "available", "before_import", "after_import",
	"after_publish_apply", "after_publish", "after_notify", "settled"}

// TestRestartAtEveryStep stops the engine at each step boundary of the
// first grab and of the upgrade, restarts the application on the same data
// directory, and checks that it converges on the state an uninterrupted
// run reaches.
func TestRestartAtEveryStep(t *testing.T) {
	errCrash := errors.New("injected crash")
	for _, phase := range []string{"grab", "upgrade"} {
		for _, point := range crashPoints {
			t.Run(phase+"/"+point, func(t *testing.T) {
				r := newAcqRig(t)
				ctx := r.ctx
				crashAt := func() {
					fired := false
					r.hook = func(p string) error {
						if p == point && !fired {
							fired = true
							return errCrash
						}
						return nil
					}
				}
				if phase == "grab" {
					crashAt()
				}
				_, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
				r.must(err)
				err = r.drive()
				if phase == "grab" {
					if !errors.Is(err, errCrash) {
						t.Fatalf("the hook at %q did not fire: %v", point, err)
					}
					r.hook = nil
					r.restart()
					err = r.drive()
				}
				r.must(err)
				if phase == "upgrade" {
					r.prow.Add(nyaa(relBatch, 'c', 103, 4, 4_000_000_010))
					r.restart() // also drops the indexer response cache
					crashAt()
					_, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
					r.must(err)
					if err := r.drive(); !errors.Is(err, errCrash) {
						t.Fatalf("the hook at %q did not fire: %v", point, err)
					}
					r.hook = nil
					r.restart()
					r.must(r.drive())
				}

				acqs := r.acquisitions()
				links := r.links()
				_, target := linkFor(links, "S01E03")
				switch phase {
				case "grab":
					if len(acqs) != 1 || acqs[0].State != acquire.StAvailable || acqs[0].ImportStep != "settled" || acqs[0].InfoHash != h40('a') {
						t.Fatalf("acquisitions %+v", acqs)
					}
					if len(links) != 1 || target != "/media/remote/__all__/"+relSubs+"/"+relSubs {
						t.Fatalf("links %v", links)
					}
					if r.dec.QueueLen() != 1 || r.dec.Adds[h40('a')] > 2 || r.dec.Adds[h40('b')] > 2 {
						t.Fatalf("backend: queue %d adds %v", r.dec.QueueLen(), r.dec.Adds)
					}
				case "upgrade":
					if len(acqs) != 2 || acqs[0].State != acquire.StRetired || acqs[1].State != acquire.StAvailable || acqs[1].ImportStep != "settled" {
						t.Fatalf("acquisitions: %s/%s, %s/%s", acqs[0].State, acqs[0].ImportStep, acqs[1].State, acqs[1].ImportStep)
					}
					if len(links) != 4 || !strings.Contains(target, "[Kulot] Kura no Shiro - 03") {
						t.Fatalf("links %v", links)
					}
					if r.dec.QueueLen() != 2 || len(r.dec.DebridRemoves) != 0 {
						t.Fatalf("backend: queue %d removes %v", r.dec.QueueLen(), r.dec.DebridRemoves)
					}
				}
				// Every transition happened once: the history has no
				// repeated edge.
				for _, a := range acqs {
					seen := map[string]bool{}
					for _, h := range r.history(a.ID) {
						if seen[h] {
							t.Fatalf("acquisition %d: transition %q is recorded twice: %q", a.ID, h, r.history(a.ID))
						}
						seen[h] = true
					}
				}
				// One asset per file, however often the import ran.
				all, err := r.a.Store.Q().ListAssets(ctx)
				r.must(err)
				if want := map[string]int{"grab": 1, "upgrade": 5}[phase]; len(all) != want {
					t.Fatalf("%d assets, want %d", len(all), want)
				}
				// The pending notification is a job row, or was already
				// handed over: after a crash before the notify step it must
				// exist.
				r.notify()
				if len(r.notifier.seen()) == 0 {
					t.Fatal("the media server was never told")
				}
				r.assertMountUntouched()
			})
		}
	}
}

// TestUsenetSubmitIsNotRepeated: a SABnzbd-like backend does not deduplicate
// NZBs, so a job that was submitted and not recorded must be found again by
// listing the category, not submitted a second time.
func TestUsenetSubmitIsNotRepeated(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.addUsenetBackend()
	item := testfakes.Item{Title: relUsenet, Size: 800 << 20, IndexerID: 2, Indexer: "Usenet", NyaaID: 107, Usenet: true, Published: at}
	url := r.prow.DownloadURL(item)
	r.dec.NZB(url, relUsenet, false, testfakes.FakeFile{Name: relUsenet + ".mkv", Size: 800 << 20})
	ep3 := []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 3}}
	errCrash := errors.New("injected crash")
	fired := false
	r.hook = func(p string) error {
		if p == "after_submit" && !fired {
			fired = true
			return errCrash
		}
		return nil
	}
	id, err := r.engine().Grab(ctx, acquire.GrabInput{AID: testfakes.AIDShiro, ProfileID: r.profile, Claims: ep3, Cause: "test",
		Candidates: []acquire.Candidate{{Key: "u", Title: relUsenet, Protocol: "usenet", DownloadURL: url, Size: 800 << 20, Coverage: ep3, Confidence: 0.8}}})
	r.must(err)
	if err := r.drive(); !errors.Is(err, errCrash) {
		t.Fatalf("no crash: %v", err)
	}
	r.hook = nil
	r.restart()
	r.must(r.drive())
	a, _ := r.a.Store.Q().GetAcquisition(ctx, id)
	if a.State != acquire.StAvailable || a.ImportStep != "settled" || a.JobID == "" {
		t.Fatalf("state %s step %s job %q (%s)", a.State, a.ImportStep, a.JobID, a.LastError)
	}
	if r.dec.Adds[url] != 1 || r.dec.QueueLen() != 1 {
		t.Fatalf("the NZB was submitted %d times; queue %d", r.dec.Adds[url], r.dec.QueueLen())
	}
	h := r.history(id)
	if !strings.Contains(strings.Join(h, " "), "searching>submitted:accepted") {
		t.Fatalf("history %q", h)
	}
	if _, target := linkFor(r.links(), "S01E03"); target != "/media/remote/__all__/"+relUsenet+"/"+relUsenet+".mkv" {
		t.Fatalf("links %v", r.links())
	}
	// The download URL carries the indexer key. It is stored with the
	// acquisition and appears in no event.
	events, err := r.a.Store.Q().ListEventsAfter(ctx, db.ListEventsAfterParams{ID: 0, Limit: 100000})
	r.must(err)
	for _, ev := range events {
		if strings.Contains(ev.Payload, acqKey) || strings.Contains(ev.Payload, acqToken) {
			t.Fatalf("event %s holds a secret: %s", ev.Kind, ev.Payload)
		}
	}
	r.assertMountUntouched()
}

// TestUncachedBackend: a second backend instance marked uncached replaces
// the second download client per category. It is used only after a cache
// miss, and only when the profile allows it.
func TestUncachedBackend(t *testing.T) {
	cases := []struct {
		policy    string
		wantHash  byte
		wantCause string
		uncached  int // adds at the uncached instance
	}{
		{quality.UncachedNever, 'a', "searching>submitted:accepted", 0},
		{quality.UncachedBest, 'b', "not_cached>submitted:uncached_backend", 1},
	}
	for _, c := range cases {
		t.Run(c.policy, func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			// A second Decypharr on the same mount that downloads what is
			// not cached.
			second := testfakes.NewDecypharr(acqToken, r.mem, "/downloads-uncached", "/mnt/debrid")
			second.DownloadUncached = true
			t.Cleanup(second.Close)
			second.Torrent(h40('b'), relErai, false, testfakes.FakeFile{Name: relErai, Size: 710 << 20})
			q := r.a.Store.Q()
			now := r.a.Store.Now()
			_, err := q.InsertBackend(ctx, db.InsertBackendParams{Name: "decypharr-uncached", Kind: acquire.KindDecypharrTorrent, BaseUrl: second.Server.URL, Secret: acqToken,
				Category: "kura", DownloadDir: "/downloads-uncached", Enabled: 1, Uncached: 1, CreatedAt: now, UpdatedAt: now})
			r.must(err)
			p := quality.Default()
			p.Uncached = c.policy
			doc, _ := json.Marshal(p)
			_, err = q.UpdateQualityProfile(ctx, db.UpdateQualityProfileParams{Name: "default", SchemaVersion: quality.SchemaVersion, Document: string(doc), UpdatedAt: store.FormatTime(time.Now()), ID: r.profile})
			r.must(err)
			rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			r.must(r.drive())
			a, _ := q.GetAcquisition(ctx, rep.Grabbed[0])
			if c.policy == quality.UncachedBest {
				if a.State != acquire.StProcessing {
					t.Fatalf("state %s: an uncached download is in progress", a.State)
				}
				second.Finish(h40('b'))
				r.must(r.drive())
				a, _ = q.GetAcquisition(ctx, a.ID)
			}
			if a.State != acquire.StAvailable || a.InfoHash != h40(c.wantHash) || a.ImportStep != "settled" {
				t.Fatalf("state %s hash %s step %s", a.State, a.InfoHash, a.ImportStep)
			}
			if h := strings.Join(r.history(a.ID), " "); !strings.Contains(h, c.wantCause) {
				t.Fatalf("history %q lacks %q", h, c.wantCause)
			}
			if second.Adds[h40('b')] != c.uncached || second.Adds[h40('a')] != 0 {
				t.Fatalf("uncached instance adds %v", second.Adds)
			}
			if len(r.links()) != 1 {
				t.Fatalf("links %v", r.links())
			}
		})
	}
}

// TestHealthStates: a mount that is down says nothing about the files; a
// file that is gone twice on a healthy mount is gone.
func TestHealthStates(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	state := func() string {
		a, err := r.a.Store.Q().GetAcquisition(ctx, id)
		r.must(err)
		return a.State
	}
	asset := func() db.MediaAsset {
		rows, err := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: id, Valid: true})
		r.must(err)
		return rows[0]
	}
	reconcile := func() acquire.ReconcileReport {
		rep, err := r.engine().Reconcile(ctx)
		r.must(err)
		return rep
	}
	if rep := reconcile(); rep.Checked != 1 || state() != acquire.StAvailable {
		t.Fatalf("healthy: %+v %s", rep, state())
	}
	r.mem.SetDown("/mnt/debrid", fsmeta.DownVanish)
	reconcile()
	reconcile()
	reconcile()
	if state() != acquire.StMountUnavailable || asset().State != "available" {
		t.Fatalf("mount down: %s, asset %s: an unmounted path must not look like a deletion", state(), asset().State)
	}
	r.mem.SetUp("/mnt/debrid")
	reconcile()
	if state() != acquire.StAvailable {
		t.Fatalf("mount back: %s", state())
	}
	// The provider drops the torrent: the folder leaves the mount. Another
	// entry stays, or the probe would rightly call an empty __all__
	// unhealthy and say nothing about the file.
	r.must(r.mem.AddFile("/mnt/debrid/__all__/another entry/file.mkv", 1))
	r.dec.Expire(h40('a'))
	reconcile()
	if state() != acquire.StTempUnavailable || asset().State != "available" {
		t.Fatalf("missing once: %s, asset %s", state(), asset().State)
	}
	reconcile()
	if state() != acquire.StPermanentlyRemoved || asset().State != "missing" {
		t.Fatalf("missing twice: %s, asset %s", state(), asset().State)
	}
	// The link is kept for the grace period, and the episode is wanted
	// again.
	m, _ := r.a.Store.Q().GetMonitor(ctx, r.monitor)
	wants, _, _, err := r.engine().WantedOf(ctx, m)
	r.must(err)
	if len(wants) != 4 {
		t.Fatalf("wanted after the removal: %+v", wants)
	}
	if h := r.history(id); h[len(h)-1] != "temporarily_unavailable>permanently_removed:target_missing_twice" {
		t.Fatalf("history %q", h)
	}
}

// TestCancelRetryBlocklist covers the three actions a person has.
func TestCancelRetryBlocklist(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.dec.HoldLinks = true
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	e := r.engine()
	if err := e.Retry(ctx, id); !errors.Is(err, acquire.ErrNotAllowed) {
		t.Fatalf("retry of a running acquisition: %v", err)
	}
	r.must(e.Cancel(ctx, id, "changed my mind"))
	a, _ := r.a.Store.Q().GetAcquisition(ctx, id)
	if a.State != acquire.StFailed || r.dec.QueueLen() != 0 || len(r.dec.DebridRemoves) != 0 {
		t.Fatalf("after cancel: %s, queue %d, removes %v", a.State, r.dec.QueueLen(), r.dec.DebridRemoves)
	}
	audit, _ := r.a.Store.Q().ListBackendAudit(ctx, 10)
	if len(audit) != 2 || audit[0].Action != "cancel" || audit[0].Outcome != "ok" || audit[1].Outcome != "requested" || audit[0].Reason != "changed my mind" {
		t.Fatalf("audit %+v", audit)
	}
	if err := e.Cancel(ctx, id, "again"); !errors.Is(err, acquire.ErrNotAllowed) {
		t.Fatalf("cancel of a failed acquisition: %v", err)
	}
	// The audit table is append-only.
	if _, err := r.a.Store.ReadDB().ExecContext(ctx, "DELETE FROM backend_audit"); err == nil {
		t.Fatal("the read pool wrote")
	}
	r.dec.HoldLinks = false
	r.must(e.Retry(ctx, id))
	r.must(r.drive())
	a, _ = r.a.Store.Q().GetAcquisition(ctx, id)
	if a.State != acquire.StAvailable {
		t.Fatalf("after retry: %s (%s) %q", a.State, a.LastError, r.history(id))
	}
	r.must(e.Blocklist(ctx, id, "bad subtitles"))
	blocks, _ := r.a.Store.Q().ListBlocklist(ctx)
	manual := 0
	for _, b := range blocks {
		if b.Reason == "manual" && !b.ExpiresAt.Valid && b.Key == "btih:"+h40('a') {
			manual++
		}
	}
	if manual != 1 {
		t.Fatalf("blocklist %+v", blocks)
	}
}

func TestAcquireSchedules(t *testing.T) {
	r := newAcqRig(t)
	plan, err := r.a.Schedules(r.ctx)
	r.must(err)
	got := map[string]time.Duration{}
	for _, s := range plan {
		got[s.Kind] = s.Every
	}
	// By default the wanted sweep searches, not a timer per monitor.
	if _, ok := got[KindMonitorSearch]; ok || got[KindWantedSweep] != 15*time.Minute || got[KindRSSSync] != 15*time.Minute {
		t.Fatalf("schedules %v", got)
	}
	r.must(r.a.SetSettingText(r.ctx, SettingSearchInterval, "6"))
	plan, err = r.a.Schedules(r.ctx)
	r.must(err)
	for _, s := range plan {
		got[s.Kind] = s.Every
	}
	if got[KindMonitorSearch] < 6*time.Hour || got[KindMonitorSearch] > 6*time.Hour+36*time.Minute {
		t.Fatalf("schedules with search.interval_hours 6: %v", got)
	}
	if _, ok := got[KindAcquisitionSweep]; ok {
		t.Fatal("a sweep is scheduled with no active acquisition")
	}
	_, err = r.engine().RunMonitorSearch(r.ctx, r.monitor, true)
	r.must(err)
	plan, _ = r.a.Schedules(r.ctx)
	got = map[string]time.Duration{}
	for _, s := range plan {
		got[s.Kind] = s.Every
	}
	if got[KindAcquisitionSweep] != SweepInterval || got[KindAcquisitionHealth] != time.Hour {
		t.Fatalf("schedules with an active acquisition %v", got)
	}
	// The sweep job queues the advance job; the advance job does the work.
	sweep, err := r.a.Handlers()[KindAcquisitionSweep](r.ctx, worker.Job{})
	r.must(err)
	if res := sweep.(SweepResult); res.Active != 1 {
		t.Fatalf("sweep %+v", res)
	}
	for _, k := range []string{KindMonitorSearch, KindRSSSync, KindAcquisitionAdvance, KindAcquisitionSweep, KindAcquisitionHealth, KindWantedSweep} {
		if r.a.Handlers()[k] == nil {
			t.Errorf("no handler for %s", k)
		}
	}
}

// TestErrorsAreBounded: an acquisition whose backend keeps failing is tried
// a limited number of times and then fails where a person can see it.
func TestErrorsAreBounded(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.a.SetAcquireHook(nil, func(s *acquire.Settings) { s.PollInterval, s.Polls, s.MaxErrors = time.Millisecond, 2, 3 })
	ep3 := []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 3}}
	// Something in front of the backend answers every add with a 502 and
	// no code: an error of the step, counted, while nothing holds the job.
	r.dec.AddStatus = 502
	id, err := r.engine().Grab(ctx, acquire.GrabInput{AID: testfakes.AIDShiro, ProfileID: r.profile, Claims: ep3, Cause: "test",
		Candidates: []acquire.Candidate{{Key: "z", Title: "unknown to the provider", Protocol: "torrent", InfoHash: h40('7'), Magnet: "magnet:?xt=urn:btih:" + h40('7'), Coverage: ep3}}})
	r.must(err)
	payload, _ := json.Marshal(advancePayload{AcquisitionID: id})
	for i := 0; i < 3; i++ {
		if _, err := r.a.Handlers()[KindAcquisitionAdvance](ctx, worker.Job{Payload: payload}); !errors.Is(err, acquire.ErrBusy) {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	a, _ := r.a.Store.Q().GetAcquisition(ctx, id)
	if a.State != acquire.StFailed || a.Errors != 3 || !strings.Contains(a.LastError, "too_many_errors") {
		t.Fatalf("state %s errors %d last error %q", a.State, a.Errors, a.LastError)
	}
	// The episode is free again.
	if flying, _ := r.a.Store.Q().ListInFlightEpisodes(ctx, testfakes.AIDShiro); len(flying) != 0 {
		t.Fatalf("in flight after the failure: %v", flying)
	}
	// Without an enabled backend a search grabs nothing and says why.
	be, _ := r.a.Store.Q().ListBackends(ctx)
	_, err = r.a.Store.Q().UpdateBackend(ctx, db.UpdateBackendParams{Name: be[0].Name, Kind: be[0].Kind, BaseUrl: be[0].BaseUrl, Secret: be[0].Secret, Category: be[0].Category,
		DownloadDir: be[0].DownloadDir, Enabled: 0, UpdatedAt: "2099-01-01T00:00:00.000Z", ID: be[0].ID})
	r.must(err)
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	if err != nil || rep.Skipped == "" || len(rep.Grabbed) != 0 {
		t.Fatalf("search without a backend: %+v %v", rep, err)
	}
}

// TestAuthFailureAndReturn: a backend that refuses the credential stops the
// acquisition in auth_failure, and it resumes where it was when the backend
// answers again.
func TestAuthFailureAndReturn(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.dec.HoldLinks = true
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	q := r.a.Store.Q()
	setSecret := func(secret, stamp string) {
		be, err := q.ListBackends(ctx)
		r.must(err)
		_, err = q.UpdateBackend(ctx, db.UpdateBackendParams{Name: be[0].Name, Kind: be[0].Kind, BaseUrl: be[0].BaseUrl, Secret: secret, Category: be[0].Category,
			DownloadDir: be[0].DownloadDir, Enabled: 1, UpdatedAt: stamp, ID: be[0].ID})
		r.must(err)
	}
	setSecret("a-token-the-backend-refuses", "2099-01-01T00:00:00.000Z")
	r.must(r.drive())
	a, _ := q.GetAcquisition(ctx, id)
	if a.State != acquire.StAuthFailure || a.ResumeState != acquire.StSubmitted || !strings.Contains(a.LastError, "backend_auth") {
		t.Fatalf("state %s resume %q error %q", a.State, a.ResumeState, a.LastError)
	}
	// Still refused: a reconciliation changes nothing, and the episode
	// stays unclaimed by anyone else only because nothing is searching.
	if rep, err := r.engine().Reconcile(ctx); err != nil || rep.AuthRestored != 0 {
		t.Fatalf("reconcile with the bad token: %+v %v", rep, err)
	}
	setSecret(acqToken, "2099-01-02T00:00:00.000Z")
	if rep, err := r.engine().Reconcile(ctx); err != nil || rep.AuthRestored != 1 {
		t.Fatalf("reconcile with the good token: %+v %v", rep, err)
	}
	if a, _ = q.GetAcquisition(ctx, id); a.State != acquire.StSubmitted || a.ResumeState != "" {
		t.Fatalf("after the return: %s resume %q", a.State, a.ResumeState)
	}
	r.dec.ReleaseLinks()
	r.must(r.drive())
	if a, _ = q.GetAcquisition(ctx, id); a.State != acquire.StAvailable || a.ImportStep != "settled" {
		t.Fatalf("state %s step %s", a.State, a.ImportStep)
	}
	h := strings.Join(r.history(id), " ")
	if !strings.Contains(h, "submitted>auth_failure:backend_auth") || !strings.Contains(h, "auth_failure>submitted:backend_auth_restored") {
		t.Fatalf("history %q", h)
	}
}

// TestSeasonSplitPack: Decypharr, with skip_multi_season off, splits a pack
// whose files span seasons into one entry and one symlink folder per
// season, and the pack's own folder never appears. The acquisition waits,
// saying which folder it waits for, until every part's folder is there, and
// then imports the files of all of them as one acquisition.
func TestSeasonSplitPack(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	files := batchFiles()
	base := func(i int) string { return files[i].Name }
	partOne := "[Kulot] Kura no Shiro (01-04) [BD S01 1080p HEVC FLAC] [Batch]"
	partTwo := "[Kulot] Kura no Shiro (01-04) [BD S02 1080p HEVC FLAC] [Batch]"
	r.dec.SplitSeasons(h40('c'),
		testfakes.FakePart{Season: 1, Name: partOne, Files: []string{base(0), base(1)}},
		testfakes.FakePart{Season: 2, Name: partTwo, Files: []string{base(2), base(3)}})
	r.dec.HoldLinks = true
	var eps []domain.EpisodeRef
	for n := 1; n <= 4; n++ {
		eps = append(eps, domain.EpisodeRef{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: n})
	}
	id, err := r.engine().Grab(ctx, acquire.GrabInput{AID: testfakes.AIDShiro, Claims: eps, Cause: "test",
		Candidates: []acquire.Candidate{{Title: relBatch, Protocol: "torrent", InfoHash: h40('c'), Magnet: "magnet:?xt=urn:btih:" + h40('c'), Coverage: eps}}})
	r.must(err)
	waitsFor := func(folder string) {
		t.Helper()
		r.must(r.drive())
		a, err := r.a.Store.Q().GetAcquisition(ctx, id)
		r.must(err)
		if !acquire.InFlight(a.State) || !strings.Contains(a.LastError, folder) || a.Errors != 0 {
			t.Fatalf("state %s, errors %d, reason %q; want a wait for %q", a.State, a.Errors, a.LastError, folder)
		}
	}
	waitsFor(partOne)
	r.dec.ReleaseLink(testfakes.SeasonPartID(h40('c'), 1))
	waitsFor(partTwo)
	r.dec.ReleaseLinks()
	r.must(r.drive())
	a, err := r.a.Store.Q().GetAcquisition(ctx, id)
	r.must(err)
	if a.State != acquire.StAvailable || a.ImportStep != "settled" || a.LastError != "" {
		t.Fatalf("state %s step %s reason %q", a.State, a.ImportStep, a.LastError)
	}
	var dirs []string
	r.must(json.Unmarshal([]byte(a.ContentDirs), &dirs))
	if want := []string{"/downloads/kura/" + partOne, "/downloads/kura/" + partTwo}; !reflect.DeepEqual(dirs, want) || a.ContentPath != want[0] {
		t.Fatalf("content %q %v, want %v", a.ContentPath, dirs, want)
	}
	links := r.links()
	for n := 1; n <= 4; n++ {
		if _, target := linkFor(links, fmt.Sprintf("E%02d", n)); !strings.HasSuffix(target, "/"+relBatch+"/"+base(n-1)) {
			t.Fatalf("episode %d links to %q; links %v", n, target, links)
		}
	}
	r.assertMountUntouched()

	// Decypharr's repair report names a broken file under the ID of the
	// season part that holds it, not the pack's: it still counts.
	r.dec.SetBroken(testfakes.SeasonPartID(h40('c'), 2), base(2))
	rep, err := r.engine().Reconcile(ctx)
	r.must(err)
	a, err = r.a.Store.Q().GetAcquisition(ctx, id)
	r.must(err)
	hist := r.history(id)
	if rep.BackendBroken != 1 || a.State != acquire.StTempUnavailable || !strings.HasSuffix(hist[len(hist)-1], ":"+acquire.CauseBackendBroken) {
		t.Fatalf("a broken file of a season part: %+v, %s, %v", rep, a.State, hist)
	}

	// Forgetting the pack drops the parts' entries and folders with it.
	b, _, err := r.engine().Backend(ctx, a.BackendID.Int64)
	r.must(err)
	r.must(b.Forget(ctx, acquire.JobID(a.JobID)))
	if n := r.dec.QueueLen(); n != 0 {
		t.Fatalf("%d queue entries left", n)
	}
	if _, err := r.mem.Lstat(ctx, "/downloads/kura/"+partOne); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a part's folder is left: %v", err)
	}
}
