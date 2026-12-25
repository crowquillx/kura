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
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anidb"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/store/storetest"
	"github.com/crowquillx/kura/internal/testfakes"
	"github.com/crowquillx/kura/internal/worker"
)

// anidbRig is an installation with the AniDB fakes: the synthetic datasets,
// a debrid mount in a MemFS, one presentation on real disk, a recording
// media-server notifier, a fake UDP server, a fake HTTP API, and one fake
// clock for the limiters and the store. Nothing in it contacts AniDB.
type anidbRig struct {
	t        *testing.T
	ctx      context.Context
	a        *App
	mem      *fsmeta.MemFS
	pub      string
	pres     db.Presentation
	clock    *testfakes.FakeClock
	udp      *testfakes.AniDBUDP
	http     *testfakes.AniDBHTTP
	notifier *recNotifier
}

const anidbPass = "kura&pass"

func ed2kOf(n int) string { return fmt.Sprintf("%032X", 0xA0000+n) }

func newAniDBRig(t *testing.T) *anidbRig { return newAniDBRigWith(t, nil) }

// newAniDBRigWith is newAniDBRig with the application's options adjusted
// before it is opened.
func newAniDBRigWith(t *testing.T, mod func(*Options)) *anidbRig {
	t.Helper()
	r := &anidbRig{t: t, ctx: context.Background(), mem: fsmeta.NewMemFS(), pub: filepath.Join(t.TempDir(), "anime"),
		clock: testfakes.NewFakeClock(), udp: testfakes.NewAniDBUDP(), http: testfakes.NewAniDBHTTP(), notifier: &recNotifier{}}
	t.Cleanup(r.udp.Close)
	t.Cleanup(r.http.Close)
	r.udp.Now, r.http.Now = r.clock.Now, r.clock.Now
	r.must(os.MkdirAll(r.pub, 0o755))
	r.must(r.mem.Mount("/mnt/debrid", 7))
	r.must(r.mem.AddDir("/mnt/debrid/__all__"))
	opts := Options{DataDir: storetest.Dir(t), FS: func() (fsmeta.FS, error) { return r.mem, nil }, NotifyDebounce: time.Millisecond,
		NewNotifier: func(mediaserver.Config, bool, func(mediaserver.Attempt)) mediaserver.Notifier { return r.notifier },
		TuneAniDB: func(h *anidb.HTTPConfig, u *anidb.UDPConfig, i *anidb.ImagesConfig, d *anidb.Deps) {
			h.BaseURL, u.Addr, i.BaseURL = r.http.URL(), r.udp.Addr(), r.http.ImageURL()
			u.Timeout = 250 * time.Millisecond
			d.Clock = r.clock
		}}
	if mod != nil {
		mod(&opts)
	}
	a, err := Open(r.ctx, opts)
	r.must(err)
	r.a = a
	a.Store.Clock = r.clock.Now
	t.Cleanup(func() { a.Close() })
	lists, animap, err := testfakes.WriteDatasets(t.TempDir())
	r.must(err)
	_, err = a.Datasets().ImportFile(r.ctx, "anime-lists", lists)
	r.must(err)
	_, err = a.Datasets().ImportFile(r.ctx, "animap", animap)
	r.must(err)
	r.must(a.Reload(r.ctx))
	r.must(a.UpsertRoot(r.ctx, "debrid", "mount", "/mnt/debrid", "/media/remote", "__all__", false))
	id, err := a.Store.Q().InsertPresentation(r.ctx, db.InsertPresentationParams{Name: "anime", RootPath: r.pub, Mode: "anidb", NamingOptions: "{}", CreatedAt: a.Store.Now()})
	r.must(err)
	r.pres, err = a.Store.Q().GetPresentation(r.ctx, id)
	r.must(err)
	r.must(a.SetMediaServer(r.ctx, mediaserver.Config{Enabled: true, Kind: "silo", BaseURL: "http://silo.invalid", APIKey: "k"}))
	return r
}

func (r *anidbRig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// configure enters a full AniDB configuration, as an operator would after
// registering clients at AniDB.
func (r *anidbRig) configure(mod func(*AniDBSettings)) {
	r.t.Helper()
	cfg := DefaultAniDBSettings()
	cfg.Enabled, cfg.HTTPClient, cfg.HTTPClientVersion = true, r.http.Client, r.http.ClientVer
	cfg.UDPClient, cfg.UDPClientVersion, cfg.Username, cfg.Password = r.udp.Client, r.udp.ClientVer, r.udp.User, anidbPass
	if mod != nil {
		mod(&cfg)
	}
	r.must(r.a.SetAniDBSettings(r.ctx, cfg, false))
}

// acquire records one acquired file with the manifest evidence an index
// gave for it (an ED2K for a file of exactly this size) and returns the
// asset.
func (r *anidbRig) acquire(name string, size int64, ed2k string) int64 {
	r.t.Helper()
	path := "/mnt/debrid/__all__/" + strings.TrimSuffix(name, ".mkv") + "/" + name
	r.must(r.mem.AddFile(path, size))
	e, err := r.a.Engine(r.ctx)
	r.must(err)
	rep, err := e.ImportAcquired(r.ctx, importer.AcquiredInput{InfoHash: strings.Repeat("a", 40), Files: []importer.AcquiredFile{{Path: path, Size: size}},
		Manifest: func(n string, s int64) []identify.ManifestEntry {
			if ed2k == "" {
				return nil
			}
			return []identify.ManifestEntry{{Provider: "animetosho", Name: n, Size: s, ED2K: ed2k, AIDs: []int{testfakes.AIDShiro}}}
		}})
	r.must(err)
	if len(rep.Assets) != 1 {
		r.t.Fatalf("import report %+v", rep)
	}
	return rep.Assets[0].AssetID
}

// file adds a file record to the fake AniDB.
func (r *anidbRig) file(fid int, size int64, ed2k string, fields map[string]string) {
	r.udp.AddFile(testfakes.AniDBFile{FID: fid, Size: size, ED2K: ed2k, Fields: fields})
}

// run leases and runs every runnable job of a kind, as the worker would,
// and returns the result of the last one.
func (r *anidbRig) run(kind string) json.RawMessage {
	r.t.Helper()
	var last json.RawMessage
	for i := 0; i < 20; i++ {
		l, err := r.a.Store.LeaseJob(r.ctx, kind, "test", time.Minute)
		if errors.Is(err, sql.ErrNoRows) || l == nil {
			return last
		}
		r.must(err)
		res, err := r.a.Handlers()[kind](r.ctx, worker.Job{ID: l.JobID, Kind: l.Kind, Payload: []byte(l.Payload), Beat: func(context.Context) error { return nil }})
		r.must(err)
		r.must(r.a.Store.CompleteJob(r.ctx, l, res))
		last, _ = json.Marshal(res)
	}
	r.t.Fatalf("jobs of kind %s did not run dry", kind)
	return nil
}

// lookups queues and runs the file-lookup job, then the re-identification
// it asked for.
func (r *anidbRig) lookups() AniDBLookupJobResult {
	r.t.Helper()
	_, _, err := r.a.EnqueueFileLookups(r.ctx)
	r.must(err)
	var res AniDBLookupJobResult
	r.must(json.Unmarshal(r.run(KindAniDBFileLookups), &res))
	r.run(KindIdentifyRerun)
	return res
}

func (r *anidbRig) ident(asset int64) db.Identification {
	r.t.Helper()
	i, err := r.a.Store.Q().GetCurrentIdentification(r.ctx, asset)
	r.must(err)
	return i
}

type coverRow struct {
	Kind       string
	Number     int64
	Start, End int64
}

func (r *anidbRig) episodes(asset int64) []coverRow {
	r.t.Helper()
	rows, err := r.a.Store.Q().ListAssetEpisodes(r.ctx)
	r.must(err)
	var out []coverRow
	for _, e := range rows {
		if e.AssetID == asset {
			out = append(out, coverRow{e.Kind, e.Number, e.PercentStart, e.PercentEnd})
		}
	}
	return out
}

func (r *anidbRig) evidence(ident int64, kind string) map[string]any {
	r.t.Helper()
	rows, err := r.a.Store.Q().ListEvidence(r.ctx, ident)
	r.must(err)
	for _, e := range rows {
		if e.Kind == kind {
			var d map[string]any
			r.must(json.Unmarshal([]byte(e.Detail), &d))
			d["_verdict"], d["_provenance"] = e.Verdict, e.Provenance
			return d
		}
	}
	return nil
}

func (r *anidbRig) count(cmd string) int {
	n := 0
	for _, c := range r.udp.Commands() {
		if c == cmd {
			n++
		}
	}
	return n
}

func (r *anidbRig) publishAll() PublishOutcome {
	r.t.Helper()
	out, err := r.a.Publish(r.ctx, r.pres, PublishOptions{})
	r.must(err)
	return out
}

// tree reads the published tree from disk: links to their targets and
// regular files to their content.
func (r *anidbRig) tree() (links, files map[string]string) {
	r.t.Helper()
	links, files = map[string]string{}, map[string]string{}
	r.must(filepath.WalkDir(r.pub, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(r.pub, p)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			links[rel] = target
		case d.Type().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			files[rel] = string(b)
		}
		return nil
	}))
	return links, files
}

const (
	shiro3      = "[SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234].mkv"
	shiroSize   = int64(734003200)
	shiroFolder = "Kura no Shiro [anidb-800001]"
)

func shiroRecord(eid int, epno string) map[string]string {
	return map[string]string{"aid": "800001", "eid": fmt.Sprint(eid), "gid": "7001", "state": "1", "deprecated": "0", "epno": epno, "group_short_name": "SubsPlease",
		"quality": "high", "source": "www", "dub_language": "japanese", "sub_language": "english", "length": "1440"}
}

// TestAniDBDisabledUntilConfigured: with nothing registered, every call is
// refused with a typed error, nothing is sent and nothing is scheduled, and
// the rest of Kura works as before.
func TestAniDBDisabledUntilConfigured(t *testing.T) {
	r := newAniDBRig(t)
	asset := r.acquire(shiro3, shiroSize, ed2kOf(3))
	r.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))
	steps := []struct {
		name string
		mod  func(*AniDBSettings)
		want error
	}{
		{"the default: switched off", nil, anidb.ErrDisabled},
		{"switched on, nothing registered", func(c *AniDBSettings) { c.Enabled = true }, anidb.ErrNotConfigured},
		{"a client name without a version", func(c *AniDBSettings) { c.Enabled, c.HTTPClient, c.UDPClient = true, "kurahttp", "kuratest" }, anidb.ErrNotConfigured},
		{"registered, then switched off again", func(c *AniDBSettings) {
			c.HTTPClient, c.HTTPClientVersion, c.UDPClient, c.UDPClientVersion, c.Username, c.Password = "kurahttp", 1, "kuratest", 1, "kurauser", anidbPass
		}, anidb.ErrDisabled},
	}
	for _, s := range steps {
		if s.mod != nil {
			cfg := DefaultAniDBSettings()
			s.mod(&cfg)
			r.must(r.a.SetAniDBSettings(r.ctx, cfg, false))
		}
		if _, err := r.a.RefreshAnimeMetadata(r.ctx, testfakes.AIDShiro, true); !errors.Is(err, s.want) {
			t.Errorf("%s: metadata: %v, want %v", s.name, err, s.want)
		}
		if _, err := r.a.AniDBFile(r.ctx, ed2kOf(3), shiroSize); !errors.Is(err, s.want) {
			t.Errorf("%s: file lookup: %v, want %v", s.name, err, s.want)
		}
		if got := r.a.anidbSchedules(r.ctx); len(got) != 0 {
			t.Errorf("%s: %d AniDB jobs are scheduled", s.name, len(got))
		}
		res := r.lookups()
		if res.Stopped != "not_configured" || res.Asked != 0 {
			t.Errorf("%s: lookup job %+v", s.name, res)
		}
		st, err := r.a.AniDBStatus(r.ctx)
		r.must(err)
		if st.HTTPConfigured || st.UDPConfigured || st.State == "ok" {
			t.Errorf("%s: status %+v", s.name, st)
		}
		test, err := r.a.TestAniDB(r.ctx)
		r.must(err)
		if test.OK || test.UDP.Outcome != "skipped" || test.HTTP.Outcome != "skipped" {
			t.Errorf("%s: test %+v", s.name, test)
		}
	}
	if n, m := len(r.udp.Packets()), r.http.Count(); n != 0 || m != 0 {
		t.Fatalf("%d packets and %d requests left an unconfigured Kura", n, m)
	}
	// Kura as before: the file is identified from its names, published,
	// and its show has the one sidecar it always had.
	if i := r.ident(asset); i.Status != "auto" || i.Tier != "inferred" {
		t.Errorf("identification %s/%s", i.Status, i.Tier)
	}
	out := r.publishAll()
	links, files := r.tree()
	if out.OpCounts["write_file"] != 1 || len(links) != 1 || len(files) != 1 || files[shiroFolder+"/tvshow.nfo"] == "" {
		t.Errorf("published tree: ops %v, links %v, files %v", out.OpCounts, links, reflect.ValueOf(files).MapKeys())
	}
}

// TestVerifiedTier is the flow end to end on fakes: an index gave an ED2K
// for a file of this exact size, AniDB has a file record for the pair, the
// claim becomes "verified" and says "hash from index" wherever it is
// shown.
func TestVerifiedTier(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	asset := r.acquire(shiro3, shiroSize, ed2kOf(3))
	other := r.acquire("[SubsPlease] Kura no Shiro - 04 (1080p) [ABCD9999].mkv", shiroSize+1, "") // no hash from any index
	r.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))
	before := r.ident(asset)
	if before.Tier != "inferred" || before.Confidence != identify.ConfManifest {
		t.Fatalf("before the lookup: %s %.2f", before.Tier, before.Confidence)
	}
	res := r.lookups()
	if res.Queued != 1 || res.Asked != 1 || res.Found != 1 || !reflect.DeepEqual(res.Assets, []int64{asset}) || res.Stopped != "" {
		t.Fatalf("lookup job %+v", res)
	}
	i := r.ident(asset)
	if i.Status != "auto" || i.Tier != "verified" || i.Confidence != 1 || i.Manual != 0 || i.ContentVerified != 0 {
		t.Fatalf("identification %+v", i)
	}
	if !strings.Contains(i.Summary, identify.LabelHashFromIndex) || !strings.Contains(i.Summary, "9900003") {
		t.Errorf("summary %q", i.Summary)
	}
	ev := r.evidence(i.ID, identify.KindAniDBFile)
	if ev == nil || ev["label"] != identify.LabelHashFromIndex || ev["content_verified"] != false || ev["_verdict"] != "supports" ||
		ev["_provenance"] != ProviderAniDBUDP || ev["fid"] != float64(9900003) || ev["ed2k"] != ed2kOf(3) {
		t.Errorf("anidb_file evidence %v", ev)
	}
	if got := r.episodes(asset); !reflect.DeepEqual(got, []coverRow{{"R", 3, 0, 100}}) {
		t.Errorf("episodes %v", got)
	}
	// The file without an index hash was not asked about and is untouched.
	if o := r.ident(other); o.Tier != "inferred" {
		t.Errorf("the other file became %s", o.Tier)
	}
	// One login and one FILE packet with the size and the hash; the
	// primary episode needed no further packet.
	if got := strings.Join(r.udp.Commands(), " "); got != "AUTH FILE" {
		t.Fatalf("packets: %s", got)
	}
	file := r.udp.Packets()[1].Params
	if file["size"] != fmt.Sprint(shiroSize) || !strings.EqualFold(file["ed2k"], ed2kOf(3)) {
		t.Errorf("FILE parameters %v", file)
	}
	// A successful lookup is never repeated, and neither is the claim.
	for n := 0; n < 3; n++ {
		r.clock.Advance(24 * time.Hour)
		if again := r.lookups(); again.Asked != 0 || again.Found != 0 {
			t.Fatalf("a found record was asked for again: %+v", again)
		}
	}
	if r.count("FILE") != 1 || r.ident(asset).ID != i.ID {
		t.Error("the lookup or the identification was repeated")
	}
	// The same lookup through identify.ExternalIndex, as the index client
	// offers it.
	if bad, err := r.a.SetSettings(r.ctx, map[string]json.RawMessage{SettingAnimeToshoEnabled: raw(true)}); err != nil || len(bad) != 0 {
		t.Fatal(bad, err)
	}
	var ix identify.ExternalIndex = r.a.extIndex(r.ctx)
	m, err := ix.AniDBFile(r.ctx, strings.ToLower(ed2kOf(3)), shiroSize)
	if err != nil || m == nil || m.FID != 9900003 || !reflect.DeepEqual(m.Refs, []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: "R", Number: 3}}) {
		t.Errorf("ExternalIndex.AniDBFile: %+v (%v)", m, err)
	}
	if m, err := ix.AniDBFile(r.ctx, ed2kOf(99), 5); err != nil || m != nil {
		t.Errorf("a file AniDB does not know: %+v (%v)", m, err)
	}
	// Every packet kept the four-second distance.
	pk := r.udp.Packets()
	for n := 1; n < len(pk); n++ {
		if d := pk[n].At.Sub(pk[n-1].At); d < 4*time.Second {
			t.Errorf("packet %d (%s) followed after %v", n, pk[n].Command, d)
		}
	}
}

// TestAniDBDisagreesWithAutoClaim: the names gave an automatic claim and
// the file record names another episode. Neither is applied.
func TestAniDBDisagreesWithAutoClaim(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	asset := r.acquire(shiro3, shiroSize, ed2kOf(3))
	r.file(9900002, shiroSize, ed2kOf(3), shiroRecord(8100002, "02"))
	if res := r.lookups(); res.Found != 1 {
		t.Fatalf("lookup job %+v", res)
	}
	i := r.ident(asset)
	if i.Status != "review" || i.Reason != identify.ReasonAniDBDisagrees || i.Tier != "weak" {
		t.Fatalf("identification %s/%s/%s: %s", i.Status, i.Reason, i.Tier, i.Summary)
	}
	if len(r.episodes(asset)) != 0 {
		t.Error("a disputed file is linked to episodes")
	}
	ev := r.evidence(i.ID, identify.KindAniDBFile)
	if ev == nil || ev["_verdict"] != "conflicts" || ev["label"] != identify.LabelHashFromIndex {
		t.Errorf("evidence %v", ev)
	}
	// Both readings are shown: what the names say and what AniDB says.
	if !strings.Contains(i.Summary, "the names say aid 800001 ep 3") || !strings.Contains(i.Summary, "says aid 800001 ep 2") {
		t.Errorf("summary %q", i.Summary)
	}
	rows, err := r.a.Store.Q().ListEvidence(r.ctx, i.ID)
	r.must(err)
	names, record := false, false
	for _, e := range rows {
		names = names || (e.Kind == identify.KindReleaseNumbering && strings.Contains(e.Candidates, `"number":3`))
		record = record || (e.Kind == identify.KindAniDBFile && strings.Contains(e.Candidates, `"number":2`))
	}
	if !names || !record {
		t.Errorf("the evidence does not hold both readings (names %v, record %v)", names, record)
	}
	// A person decides; the decision stands whatever AniDB says later.
	e, err := r.a.Engine(r.ctx)
	r.must(err)
	r.must(e.Confirm(r.ctx, asset, []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: "R", Number: 3}}, "checked by hand"))
	_, err = e.ReidentifyScope(r.ctx, importer.Scope{})
	r.must(err)
	if got := r.ident(asset); got.Manual != 1 || got.Status != "confirmed" || !reflect.DeepEqual(r.episodes(asset), []coverRow{{"R", 3, 0, 100}}) {
		t.Errorf("after a manual decision: %+v %v", got, r.episodes(asset))
	}
}

// TestManualDecisionIsNeverReplaced: a file a person decided is not asked
// about, and a record that is already there changes nothing.
func TestManualDecisionIsNeverReplaced(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	asset := r.acquire(shiro3, shiroSize, ed2kOf(3))
	e, err := r.a.Engine(r.ctx)
	r.must(err)
	r.must(e.Confirm(r.ctx, asset, []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: "R", Number: 4}}, "it is episode 4"))
	manual := r.ident(asset)
	r.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))
	if res := r.lookups(); res.Asked != 0 || res.Queued != 0 || len(r.udp.Packets()) != 0 {
		t.Fatalf("AniDB was asked about a file a person decided: %+v, %d packets", res, len(r.udp.Packets()))
	}
	// A second file shares the pair and is not decided: now the record is
	// fetched, and it is applied to that file only.
	r.must(r.mem.AddDir("/mnt/debrid/__all__/copy"))
	second := r.acquire("[SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234] copy.mkv", shiroSize, ed2kOf(3))
	if res := r.lookups(); res.Found != 1 {
		t.Fatalf("lookup job %+v", res)
	}
	if got := r.ident(second); got.Tier != "verified" {
		t.Errorf("the undecided file: %s/%s", got.Status, got.Tier)
	}
	e, err = r.a.Engine(r.ctx)
	r.must(err)
	stats, err := e.ReidentifyScope(r.ctx, importer.Scope{})
	r.must(err)
	got := r.ident(asset)
	if got.ID != manual.ID || got.Manual != 1 || got.Status != "confirmed" || stats.ManualKept != 1 {
		t.Errorf("the manual decision was replaced: %+v (stats %+v)", got, stats)
	}
	if eps := r.episodes(asset); !reflect.DeepEqual(eps, []coverRow{{"R", 4, 0, 100}}) {
		t.Errorf("episodes of the decided file: %v", eps)
	}
}

// TestRecordReplacesAGuessAndMapsOtherEpisodes: a file nothing could name
// becomes "verified" through its record; a record that covers several
// episodes, one of them in part, gives one row per episode with AniDB's
// percentages; a deprecated record is noted.
func TestRecordReplacesAGuessAndMapsOtherEpisodes(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	const name = "[Grp] A Title Nothing Knows - 01-03 [1080p].mkv"
	r.must(r.mem.AddDir("/mnt/debrid/__all__/x"))
	asset := r.acquire(name, 2_000_000_000, ed2kOf(13))
	if i := r.ident(asset); i.Status != "review" {
		t.Fatalf("before the lookup: %s/%s", i.Status, i.Reason)
	}
	rec := shiroRecord(8100001, "01")
	rec["deprecated"], rec["state"] = "1", "5"
	rec["other_episodes"] = "8100002,100'8100003,50"
	r.file(9900013, 2_000_000_000, ed2kOf(13), rec)
	// The other episodes are known to nothing local, so each costs one
	// EPISODE packet.
	r.udp.AddEpisode(testfakes.AniDBEpisode{EID: 8100002, AID: testfakes.AIDShiro, EpNo: "2", Type: 1, Title: "The Key"})
	r.udp.AddEpisode(testfakes.AniDBEpisode{EID: 8100003, AID: testfakes.AIDShiro, EpNo: "3", Type: 1, Title: "Kura"})
	if res := r.lookups(); res.Found != 1 {
		t.Fatalf("lookup job %+v", res)
	}
	if got := strings.Join(r.udp.Commands(), " "); got != "AUTH FILE EPISODE EPISODE" {
		t.Errorf("packets: %s", got)
	}
	i := r.ident(asset)
	if i.Status != "auto" || i.Tier != "verified" || !strings.Contains(i.Summary, "deprecated") {
		t.Fatalf("identification %s/%s: %s", i.Status, i.Tier, i.Summary)
	}
	if got := r.episodes(asset); !reflect.DeepEqual(got, []coverRow{{"R", 1, 0, 100}, {"R", 2, 0, 100}, {"R", 3, 0, 50}}) {
		t.Errorf("episodes %v", got)
	}
	ev := r.evidence(i.ID, identify.KindAniDBFile)
	if ev["deprecated"] != true || ev["version"] != float64(2) || ev["group"] != "SubsPlease" || ev["coverage"] == nil {
		t.Errorf("evidence %v", ev)
	}
	row, err := r.a.Store.Q().GetAniDBFileLookup(r.ctx, db.GetAniDBFileLookupParams{Ed2k: ed2kOf(13), Size: 2_000_000_000})
	r.must(err)
	if row.State != "found" || row.Deprecated != 1 || row.Fid.Int64 != 9900013 || row.Attempts != 1 {
		t.Errorf("stored lookup %+v", row)
	}
}

// TestNotFoundBackoffEnds: a file AniDB does not know is asked about again
// after 1 hour, 6 hours, 1 day, 3 days and 1 week, and then never again.
func TestNotFoundBackoffEnds(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	asset := r.acquire(shiro3, shiroSize, ed2kOf(3))
	key := db.GetAniDBFileLookupParams{Ed2k: ed2kOf(3), Size: shiroSize}
	asked := func() int { return r.count("FILE") }
	if res := r.lookups(); res.Asked != 1 || res.NotFound != 1 || asked() != 1 {
		t.Fatalf("first attempt: %+v", res)
	}
	for n, wait := range FileLookupSchedule {
		row, err := r.a.Store.Q().GetAniDBFileLookup(r.ctx, key)
		r.must(err)
		next, err := time.Parse(time.RFC3339Nano, row.NextAttemptAt.String)
		r.must(err)
		if row.State != "not_found" || int(row.Attempts) != n+1 || next.Sub(r.clock.Now()) > wait || next.Sub(r.clock.Now()) < wait-time.Minute {
			t.Fatalf("after attempt %d: %+v (next in %v, want %v)", n+1, row, next.Sub(r.clock.Now()), wait)
		}
		// Not before its time, however often the job runs.
		r.clock.Advance(wait - 10*time.Minute)
		if res := r.lookups(); res.Asked != 0 {
			t.Fatalf("asked %v early", 10*time.Minute)
		}
		r.clock.Advance(11 * time.Minute)
		res := r.lookups()
		if res.Asked != 1 || asked() != n+2 {
			t.Fatalf("attempt %d: %+v (%d FILE packets)", n+2, res, asked())
		}
		if last := n == len(FileLookupSchedule)-1; last != (res.NoRecord == 1) {
			t.Fatalf("attempt %d: %+v", n+2, res)
		}
	}
	row, err := r.a.Store.Q().GetAniDBFileLookup(r.ctx, key)
	r.must(err)
	if row.State != "no_record" || row.NextAttemptAt.Valid || row.Attempts != int64(len(FileLookupSchedule))+1 {
		t.Fatalf("end of the schedule: %+v", row)
	}
	// Never again, even when AniDB learns the file later.
	r.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))
	for n := 0; n < 3; n++ {
		r.clock.Advance(30 * 24 * time.Hour)
		if res := r.lookups(); res.Asked != 0 {
			t.Fatal("a file marked \"no AniDB record\" was asked about again")
		}
	}
	if asked() != len(FileLookupSchedule)+1 || r.ident(asset).Tier != "inferred" {
		t.Errorf("%d FILE packets, tier %s", asked(), r.ident(asset).Tier)
	}
	st, err := r.a.AniDBStatus(r.ctx)
	r.must(err)
	if st.FileLookups["no_record"] != 1 || st.FileLookups["due"] != 0 {
		t.Errorf("status %v", st.FileLookups)
	}
}

// TestBanStopsLookups: a ban reply ends the job quietly, is persisted, is
// reported, and nothing more is sent until it has passed.
func TestBanStopsLookups(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	for n := 1; n <= 3; n++ {
		r.acquire(fmt.Sprintf("[SubsPlease] Kura no Shiro - %02d (1080p) [ABCD000%d].mkv", n, n), shiroSize+int64(n), ed2kOf(n))
		r.file(9900000+n, shiroSize+int64(n), ed2kOf(n), shiroRecord(8100000+n, fmt.Sprintf("%02d", n)))
	}
	r.udp.Script("200 sessX LOGIN ACCEPTED", "555 BANNED - leeching")
	res := r.lookups()
	if res.Stopped != "backoff_banned" || res.Found != 0 || res.Remaining != 3 {
		t.Fatalf("lookup job at a ban: %+v", res)
	}
	sent := len(r.udp.Packets())
	st, err := r.a.AniDBStatus(r.ctx)
	r.must(err)
	if !st.Banned || st.State != "backoff" || !st.UDP.Banned || st.UDP.BackoffUntil == nil || !st.UDP.BackoffUntil.Equal(r.clock.Now().Add(24*time.Hour)) ||
		!strings.Contains(st.UDP.BackoffReason, "555") || st.HTTP.Banned {
		t.Fatalf("status %+v", st.UDP)
	}
	// 23 hours of jobs, a test and a restart of the clients: nothing.
	for n := 0; n < 23; n++ {
		r.clock.Advance(time.Hour)
		if res := r.lookups(); res.Stopped != "backoff_banned" {
			t.Fatalf("hour %d: %+v", n, res)
		}
	}
	if test, _ := r.a.TestAniDB(r.ctx); test.UDP.Outcome != "failed" || test.OK {
		t.Errorf("test during a ban: %+v", test.UDP)
	}
	r.a.closeAniDB()
	if _, err := r.a.AniDBFile(r.ctx, ed2kOf(1), shiroSize+1); !anidb.IsBanned(err) {
		t.Errorf("after the clients were rebuilt: %v", err)
	}
	if n := len(r.udp.Packets()); n != sent {
		t.Fatalf("%d packets were sent during the back-off", n-sent)
	}
	// The HTTP channel is not banned and still works.
	r.http.Set(testfakes.AniDBXMLAnime{AID: testfakes.AIDShiro, Type: "TV Series", Titles: [][3]string{{"x-jat", "main", "Kura no Shiro"}}})
	if _, err := r.a.RefreshAnimeMetadata(r.ctx, testfakes.AIDShiro, false); err != nil {
		t.Errorf("HTTP during a UDP ban: %v", err)
	}
	r.clock.Advance(time.Hour + time.Minute)
	if res := r.lookups(); res.Found != 3 || res.Stopped != "" {
		t.Errorf("after the ban: %+v", res)
	}
}

func shiroDoc() testfakes.AniDBXMLAnime {
	return testfakes.AniDBXMLAnime{AID: testfakes.AIDShiro, Type: "TV Series", EpisodeCount: 4, StartDate: "2020-01-05", EndDate: "2020-01-26",
		Titles: [][3]string{{"x-jat", "main", "Kura no Shiro"}, {"en", "official", "The Storehouse Castle"}, {"ja", "official", "蔵の城"},
			{"en", "synonym", "Castle of Kura"}, {"en", "short", "KnS"}},
		Description: "The keeper http://anidb.net/ch1 [Kura] guards a castle.", Picture: "800001.png",
		Related: [][3]string{{"800002", "Sequel", "Kura no Shiro Zoku"}, {"800009", "Side Story", "Kura no Niwa"}},
		Tags:    map[string]int{"castle": 600, "slow life": 400, "maintenance": 0},
		Episodes: []testfakes.AniDBXMLEpisode{
			{EID: 8100001, Type: 1, EpNo: "1", Length: 24, AirDate: "2020-01-05", Titles: map[string]string{"en": "The Gate", "x-jat": "Mon", "ja": "門"}, Summary: "The gate opens."},
			{EID: 8100002, Type: 1, EpNo: "2", Length: 24, AirDate: "2020-01-12", Titles: map[string]string{"en": "The Key"}},
			{EID: 8100003, Type: 1, EpNo: "3", Length: 24, AirDate: "2020-01-19", Titles: map[string]string{"x-jat": "Kura"}},
			{EID: 8100004, Type: 1, EpNo: "4", Length: 25, AirDate: "2020-01-26", Titles: map[string]string{"en": "The Keeper"}},
			{EID: 8100101, Type: 2, EpNo: "S1", Length: 12, AirDate: "2020-03-01", Titles: map[string]string{"en": "Picnic"}},
		}}
}

// TestMetadataFlow: the scheduled backfill fetches the metadata of a
// library anime, fills the episode rows, feeds the titles to identification
// and to the search planner, rewrites sidecars without touching a link, and
// tells the media server.
func TestMetadataFlow(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	r.acquire(shiro3, shiroSize, "")
	r.publishAll()
	r.clock.Advance(time.Minute)
	r.run(KindNotify)
	linksBefore, filesBefore := r.tree()
	if len(linksBefore) != 1 || len(filesBefore) != 1 {
		t.Fatalf("first publish: %v %v", linksBefore, filesBefore)
	}
	told := len(r.notifier.seen())
	// A release under the English title is unknown before the metadata.
	const english = "[Grp] The Storehouse Castle - 02 [1080p].mkv"
	_, titles, err := r.a.Data(r.ctx)
	r.must(err)
	if m := titles.Lookup("The Storehouse Castle"); len(m.AIDs) != 0 {
		t.Fatal("the English title is in the datasets; the test proves nothing")
	}

	r.http.Set(shiroDoc())
	sched := r.a.anidbSchedules(r.ctx)
	if len(sched) != 2 || sched[0].Kind != KindAniDBMetadata || sched[0].Every != AniDBMetadataInterval || sched[1].Kind != KindAniDBFileLookups {
		t.Fatalf("schedules %+v", sched)
	}
	_, _, err = r.a.enqueue(r.ctx, KindAniDBMetadata, KindAniDBMetadata, anidbMetadataPayload{}, schedOptions(sched[0]))
	r.must(err)
	var job AniDBMetadataJobResult
	r.must(json.Unmarshal(r.run(KindAniDBMetadata), &job))
	if len(job.Refreshed) != 1 || !job.Refreshed[0].Changed || job.Refreshed[0].Episodes != 5 || job.Refreshed[0].EpisodesUpdated != 1 || job.Stopped != "" {
		t.Fatalf("metadata job %+v", job)
	}
	if r.http.Count() != 1 {
		t.Fatalf("%d HTTP requests", r.http.Count())
	}

	// Stored with provenance.
	q := r.a.Store.Q()
	row, err := q.GetAniDBAnime(r.ctx, testfakes.AIDShiro)
	r.must(err)
	if row.Source != ProvenanceAniDBHTTP || row.FetchedAt == "" || row.EpisodeCount != 4 || row.Picture != "800001.png" || row.StartDate != "2020-01-05" {
		t.Errorf("anidb_anime %+v", row)
	}
	// The library's episode row got its AniDB episode ID and titles.
	anime, err := q.GetAnimeByAID(r.ctx, sql.NullInt64{Int64: testfakes.AIDShiro, Valid: true})
	r.must(err)
	var eid sql.NullInt64
	var title, romaji sql.NullString
	r.must(r.a.Store.ReadDB().QueryRowContext(r.ctx, `SELECT anidb_eid, title, title_romaji FROM episodes WHERE anime_id = ? AND kind = 'R' AND number = 3`, anime.ID).Scan(&eid, &title, &romaji))
	if eid.Int64 != 8100003 || title.Valid || romaji.String != "Kura" {
		t.Errorf("episode row: eid %v title %v romaji %v", eid, title, romaji)
	}

	// Titles: identification and the search planner.
	_, titles, err = r.a.Data(r.ctx)
	r.must(err)
	for _, name := range []string{"The Storehouse Castle", "Castle of Kura", "蔵の城"} {
		if m := titles.Lookup(name); !reflect.DeepEqual(m.AIDs, []int{testfakes.AIDShiro}) {
			t.Errorf("title %q resolves to %v", name, m.AIDs)
		}
	}
	if m := titles.Lookup("KnS"); len(m.AIDs) != 0 {
		t.Errorf("the short title was indexed: %v", m.AIDs)
	}
	second := r.acquire(english, shiroSize+5, "")
	if i := r.ident(second); i.Status != "auto" || !reflect.DeepEqual(r.episodes(second), []coverRow{{"R", 2, 0, 100}}) {
		t.Errorf("a release under the English title: %s/%s %v", i.Status, i.Reason, r.episodes(second))
	}
	third := r.acquire("[Grp] Castle of Kura - 04 [1080p].mkv", shiroSize+6, "")
	if i := r.ident(third); i.Status != "auto" || !reflect.DeepEqual(r.episodes(third), []coverRow{{"R", 4, 0, 100}}) {
		t.Errorf("a release under a synonym: %s/%s %v", i.Status, i.Reason, r.episodes(third))
	}
	data, _, err := r.a.Data(r.ctx)
	r.must(err)
	var queries []string
	for _, qy := range indexer.Plan(testfakes.AIDShiro, r.a.SearchTitles(r.ctx, data), []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: "R", Number: 1}}, data.Index, indexer.PlanOptions{}) {
		queries = append(queries, qy.Text)
	}
	if queries[0] != "Kura no Shiro" || !strings.Contains(strings.Join(queries, "|"), "The Storehouse Castle") {
		t.Errorf("search queries %v", queries)
	}

	// Sidecars were rewritten in place; the link is the same link.
	links, files := r.tree()
	if !reflect.DeepEqual(links, linksBefore) {
		t.Fatalf("a metadata refresh changed links: %v -> %v", linksBefore, links)
	}
	show := files[shiroFolder+"/tvshow.nfo"]
	for _, want := range []string{"<title>The Storehouse Castle</title>", "<originaltitle>蔵の城</originaltitle>", "<plot>The keeper Kura guards a castle.</plot>",
		"<premiered>2020-01-05</premiered>", "<status>Ended</status>", "<tag>castle</tag>", `<uniqueid type="anidb" default="true">800001</uniqueid>`} {
		if !strings.Contains(show, want) {
			t.Errorf("tvshow.nfo lacks %s:\n%s", want, show)
		}
	}
	if strings.Contains(show, "maintenance") || strings.Contains(show, "<genre>") {
		t.Errorf("tvshow.nfo:\n%s", show)
	}
	ep := files[shiroFolder+"/Season 01/Kura no Shiro - S01E03.nfo"]
	for _, want := range []string{"<title>Kura</title>", "<season>1</season>", "<episode>3</episode>", "<aired>2020-01-19</aired>", "<runtime>24</runtime>",
		`<uniqueid type="anidb" default="true">8100003</uniqueid>`} {
		if !strings.Contains(ep, want) {
			t.Errorf("episode .nfo lacks %s:\n%s", want, ep)
		}
	}
	if files[shiroFolder+"/Season 01/season.nfo"] == "" || len(files) != 3 {
		t.Errorf("sidecars on disk: %v", reflect.ValueOf(files).MapKeys())
	}
	for name := range files {
		info, err := os.Lstat(filepath.Join(r.pub, name))
		if err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s is not a regular file", name)
		}
	}
	// The media server was told about the show directory, and only that.
	if !reflect.DeepEqual(job.Republished, []string{filepath.Join(r.pub, shiroFolder)}) {
		t.Errorf("republished %v", job.Republished)
	}
	r.clock.Advance(time.Minute)
	r.run(KindNotify)
	seen := r.notifier.seen()[told:]
	if !reflect.DeepEqual(seen, []string{filepath.Join(r.pub, shiroFolder)}) {
		t.Errorf("media server was told %v", seen)
	}

	// The backfill has nothing to do until the stored answer is a week old
	// (the anime is finished); asking again changes nothing and rewrites
	// nothing.
	for _, wait := range []time.Duration{0, 6 * 24 * time.Hour} {
		r.clock.Advance(wait)
		_, _, err = r.a.enqueue(r.ctx, KindAniDBMetadata, KindAniDBMetadata, anidbMetadataPayload{}, schedOptions(sched[0]))
		r.must(err)
		r.must(json.Unmarshal(r.run(KindAniDBMetadata), &job))
		if len(job.Refreshed) != 0 || r.http.Count() != 1 {
			t.Fatalf("backfill after %v: %+v, %d requests", wait, job, r.http.Count())
		}
	}
	r.clock.Advance(25 * time.Hour)
	_, _, err = r.a.enqueue(r.ctx, KindAniDBMetadata, KindAniDBMetadata, anidbMetadataPayload{}, schedOptions(sched[0]))
	r.must(err)
	r.must(json.Unmarshal(r.run(KindAniDBMetadata), &job))
	if len(job.Refreshed) != 1 || job.Refreshed[0].Changed || len(job.Republished) != 0 || r.http.Count() != 2 {
		t.Errorf("unchanged refresh after a week: %+v, %d requests", job, r.http.Count())
	}
}

// TestMetadataReplanIsWriteOnly: after metadata changed, a full plan of the
// presentation holds write_file operations and nothing else.
func TestMetadataReplanIsWriteOnly(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	r.acquire(shiro3, shiroSize, "")
	r.acquire("[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD0001].mkv", shiroSize+1, "")
	r.publishAll()
	plan := func() map[string]int {
		out, err := r.a.Publish(r.ctx, r.pres, PublishOptions{DryRun: true})
		r.must(err)
		return out.OpCounts
	}
	if got := plan(); len(got) != 0 {
		t.Fatalf("a second plan has work: %v", got)
	}
	r.http.Set(shiroDoc())
	res, err := r.a.RefreshAnimeMetadata(r.ctx, testfakes.AIDShiro, false)
	r.must(err)
	if !res.Changed {
		t.Fatal("first metadata is not a change")
	}
	// tvshow.nfo rewritten, season.nfo and two episode files new.
	if got := plan(); !reflect.DeepEqual(got, map[string]int{string(publish.OpWriteFile): 4}) {
		t.Fatalf("plan after first metadata: %v", got)
	}
	dirs, err := r.a.PublishMetadata(r.ctx, []int{testfakes.AIDShiro})
	r.must(err)
	if len(dirs) != 1 || len(plan()) != 0 {
		t.Fatalf("after the sidecars were written: dirs %v, plan %v", dirs, plan())
	}
	// Changed metadata: a new description, a renamed episode, another
	// preferred language.
	doc := shiroDoc()
	doc.Description = "Rewritten."
	doc.Episodes[0].Titles["en"] = "The Great Gate"
	r.http.Set(doc)
	r.clock.Advance(8 * 24 * time.Hour)
	res, err = r.a.RefreshAnimeMetadata(r.ctx, testfakes.AIDShiro, false)
	r.must(err)
	if !res.Changed || res.FromCache {
		t.Fatalf("refresh %+v", res)
	}
	if got := plan(); !reflect.DeepEqual(got, map[string]int{string(publish.OpWriteFile): 2}) {
		t.Fatalf("plan after changed metadata: %v", got)
	}
	if bad, err := r.a.SetSettings(r.ctx, map[string]json.RawMessage{"metadata.title_language_order": raw("ja, x-jat")}); err != nil || len(bad) != 0 {
		t.Fatal(bad, err)
	}
	// tvshow.nfo and the one episode that has a Japanese title.
	if got := plan(); !reflect.DeepEqual(got, map[string]int{string(publish.OpWriteFile): 2}) {
		t.Fatalf("plan after the title preference changed: %v", got)
	}
	links, _ := r.tree()
	r.publishAll()
	after, files := r.tree()
	if !reflect.DeepEqual(links, after) || !strings.Contains(files[shiroFolder+"/tvshow.nfo"], "<title>蔵の城</title>") ||
		!strings.Contains(files[shiroFolder+"/Season 01/Kura no Shiro - S01E01.nfo"], "<title>門</title>") {
		t.Errorf("after the publish: links %v, tvshow.nfo %s", after, files[shiroFolder+"/tvshow.nfo"])
	}
}

// TestBackfillOrderAndBudget: library anime first, never fetched before
// oldest fetch, monitored anime after them, and the daily budget ends the
// batch.
func TestBackfillOrderAndBudget(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(func(c *AniDBSettings) { c.HTTPDailyBudget = 2 })
	r.acquire(shiro3, shiroSize, "")
	r.acquire("[SubsPlease] Nagai Tabi - 05 (1080p) [ABCD0005].mkv", shiroSize+1, "")
	for _, aid := range []int{testfakes.AIDShiro, testfakes.AIDShiroZoku, testfakes.AIDNagai} {
		doc := shiroDoc()
		doc.AID, doc.EndDate, doc.Related = aid, "", nil
		r.http.Set(doc)
	}
	now := r.a.Store.Now()
	doc, _ := json.Marshal(map[string]any{})
	prof, err := r.a.Store.Q().InsertQualityProfile(r.ctx, db.InsertQualityProfileParams{Name: "p", SchemaVersion: 1, Document: string(doc), CreatedAt: now, UpdatedAt: now})
	r.must(err)
	_, err = r.a.Store.Q().InsertMonitor(r.ctx, db.InsertMonitorParams{AnidbAid: testfakes.AIDShiroZoku, Mode: "all", ProfileID: prof, Episodes: "[]", Baseline: "{}", Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	order := func() []int {
		c, err := r.a.metadataCandidates(r.ctx, r.a.anidbClients(r.ctx))
		r.must(err)
		var out []int
		for _, x := range c {
			out = append(out, x.AID)
		}
		return out
	}
	if got := order(); !reflect.DeepEqual(got, []int{testfakes.AIDShiro, testfakes.AIDNagai, testfakes.AIDShiroZoku}) {
		t.Fatalf("order of the backfill: %v", got)
	}
	st, err := r.a.AniDBStatus(r.ctx)
	r.must(err)
	if st.Metadata.Due != 3 || st.QueueLength != 3 {
		t.Errorf("status %+v queue %d", st.Metadata, st.QueueLength)
	}
	backfill := func() AniDBMetadataJobResult {
		_, _, err := r.a.enqueue(r.ctx, KindAniDBMetadata, KindAniDBMetadata, anidbMetadataPayload{}, schedOptions(r.a.anidbSchedules(r.ctx)[0]))
		r.must(err)
		var job AniDBMetadataJobResult
		r.must(json.Unmarshal(r.run(KindAniDBMetadata), &job))
		return job
	}
	job := backfill()
	if len(job.Refreshed) != 2 || job.Stopped != "daily_budget_used" || job.Remaining != 1 || r.http.Count() != 2 {
		t.Fatalf("first day: %+v, %d requests", job, r.http.Count())
	}
	for i := 1; i < len(r.http.Times); i++ {
		if d := r.http.Times[i].Sub(r.http.Times[i-1]); d < 4*time.Second {
			t.Errorf("request %d followed after %v", i, d)
		}
	}
	if job := backfill(); len(job.Refreshed) != 0 || job.Stopped != "daily_budget_used" || r.http.Count() != 2 {
		t.Fatalf("same day again: %+v", job)
	}
	if st, _ := r.a.AniDBStatus(r.ctx); st.HTTP.UsedToday != 2 || st.HTTP.DailyBudget != 2 || st.CacheSize.Entries != 2 || st.CacheSize.Bytes == 0 {
		t.Errorf("status %+v %+v", st.HTTP, st.CacheSize)
	}
	// Next day: the monitored anime, then the two airing ones again,
	// oldest fetch first, as far as the budget goes.
	r.clock.Advance(24*time.Hour + time.Minute)
	if got := order(); !reflect.DeepEqual(got, []int{testfakes.AIDShiro, testfakes.AIDNagai, testfakes.AIDShiroZoku}) {
		t.Fatalf("order on the second day: %v", got)
	}
	job = backfill()
	if len(job.Refreshed) != 2 || job.Refreshed[0].AID != testfakes.AIDShiro || job.Stopped != "daily_budget_used" {
		t.Errorf("second day: %+v", job)
	}
}

func schedOptions(s worker.Schedule) store.EnqueueOptions {
	return store.EnqueueOptions{MaxAttempts: s.MaxAttempts}
}

// pngBytes is a minimal file with the PNG signature.
var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)

// TestPosterIsOffByDefault: no image is requested until the setting is on;
// with it on the poster is downloaded once, checked, cached under the data
// directory and published as a regular poster.<ext> file.
func TestPosterIsOffByDefault(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	r.acquire(shiro3, shiroSize, "")
	r.publishAll()
	r.http.Set(shiroDoc())
	r.http.SetImage("800001.png", pngBytes)
	if _, err := r.a.RefreshAnimeMetadata(r.ctx, testfakes.AIDShiro, false); err != nil {
		t.Fatal(err)
	}
	r.publishAll()
	if _, files := r.tree(); len(r.http.Images) != 0 || files[shiroFolder+"/poster.png"] != "" {
		t.Fatalf("an image was requested or published with the setting off: %v", r.http.Images)
	}
	if bad, err := r.a.SetSettings(r.ctx, map[string]json.RawMessage{SettingAniDBImages: raw(true)}); err != nil || len(bad) != 0 {
		t.Fatal(bad, err)
	}
	res, err := r.a.RefreshAnimeMetadata(r.ctx, testfakes.AIDShiro, false)
	r.must(err)
	if !res.FromCache || !res.Changed || !reflect.DeepEqual(r.http.Images, []string{"800001.png"}) {
		t.Fatalf("refresh %+v, images %v", res, r.http.Images)
	}
	out, err := r.a.Publish(r.ctx, r.pres, PublishOptions{DryRun: true})
	r.must(err)
	if !reflect.DeepEqual(out.OpCounts, map[string]int{string(publish.OpWriteFile): 1}) {
		t.Fatalf("plan with a poster: %v", out.OpCounts)
	}
	if dirs, err := r.a.PublishMetadata(r.ctx, []int{testfakes.AIDShiro}); err != nil || len(dirs) != 1 {
		t.Fatal(dirs, err)
	}
	_, files := r.tree()
	if files[shiroFolder+"/poster.png"] != string(pngBytes) {
		t.Errorf("poster on disk: %d bytes", len(files[shiroFolder+"/poster.png"]))
	}
	if info, err := os.Lstat(filepath.Join(r.pub, shiroFolder, "poster.png")); err != nil || !info.Mode().IsRegular() {
		t.Errorf("poster is not a regular file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.a.DataDir, "anidb", "images", "800001.png")); err != nil {
		t.Errorf("poster is not in the cache under the data directory: %v", err)
	}
	// Once cached it is never requested again.
	r.a.closeAniDB()
	if _, err := r.a.RefreshAnimeMetadata(r.ctx, testfakes.AIDShiro, false); err != nil || len(r.http.Images) != 1 {
		t.Errorf("the poster was requested again: %v (%v)", r.http.Images, err)
	}
	// What is not an image, or is too large, is refused and not retried
	// within a day.
	c := r.a.anidbClients(r.ctx)
	r.http.SetImage("1.jpg", []byte("<html>challenge</html>"))
	r.http.SetImage("2.jpg", append([]byte("\xff\xd8\xff\xe0"), make([]byte, anidb.DefaultImageMaxBytes)...))
	for _, name := range []string{"1.jpg", "2.jpg", "3.jpg"} {
		if _, _, err := c.images.Poster(r.ctx, name); err == nil {
			t.Errorf("%s was accepted", name)
		}
		before := len(r.http.Images)
		if _, _, err := c.images.Poster(r.ctx, name); err == nil || len(r.http.Images) != before {
			t.Errorf("%s was requested a second time", name)
		}
	}
	if _, _, err := c.images.Poster(r.ctx, "../kura.db"); err == nil {
		t.Error("a path was accepted as a picture name")
	}
}

// TestFranchise: relations stored from the HTTP API, read in both
// directions, give connected components; a manual override wins.
func TestFranchise(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	r.acquire(shiro3, shiroSize, "")
	docs := map[int][][3]string{
		testfakes.AIDShiro:     {{"800002", "Sequel", "Kura no Shiro Zoku"}},
		testfakes.AIDShiroZoku: {{"800001", "Prequel", "Kura no Shiro"}, {"800009", "Side Story", "Kura no Niwa"}, {"800020", "Summary", "Kura Digest"}},
		testfakes.AIDNagai:     {{"800001", "Character", "Kura no Shiro"}, {"800030", "Alternative Version", "Nagai Tabi (1988)"}, {"800031", "Other", "x"}},
	}
	for aid, rel := range docs {
		doc := shiroDoc()
		doc.AID, doc.Related = aid, rel
		r.http.Set(doc)
		if _, err := r.a.RefreshAnimeMetadata(r.ctx, aid, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		aid     int
		id      int
		members []int
	}{
		{800001, 800001, []int{800001, 800002, 800009, 800020}},
		{800009, 800001, []int{800001, 800002, 800009, 800020}}, // known only through another anime's record
		{800003, 800003, []int{800003, 800030}},                 // "character" and "other" tie nothing together
		{800031, 800031, []int{800031}},
		{812345, 812345, []int{812345}}, // an anime with no relations is its own franchise
	} {
		f, err := r.a.FranchiseOf(r.ctx, c.aid)
		r.must(err)
		if f.ID != c.id || !reflect.DeepEqual(f.Members, c.members) || f.Override {
			t.Errorf("franchise of %d: %+v", c.aid, f)
		}
	}
	rel, err := r.a.Related(r.ctx, testfakes.AIDShiro)
	r.must(err)
	var got []string
	for _, x := range rel {
		got = append(got, fmt.Sprintf("%d:%s:%s:%v:%v", x.AID, x.Type, x.Direction, x.InFranchise, x.AnimeID != nil))
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"800002:sequel:outgoing:true:false", "800003:character:incoming:false:false"}) {
		t.Errorf("related: %v", got)
	}
	// An override moves one anime and nothing else.
	r.must(r.a.SetFranchiseOverride(r.ctx, 800009, 800003, "it belongs with the journey"))
	if f, _ := r.a.FranchiseOf(r.ctx, 800009); f.ID != 800003 || !f.Override || !reflect.DeepEqual(f.Members, []int{800003, 800009, 800030}) {
		t.Errorf("after the override: %+v", f)
	}
	if f, _ := r.a.FranchiseOf(r.ctx, 800001); !reflect.DeepEqual(f.Members, []int{800001, 800002, 800020}) {
		t.Errorf("the franchise it left: %+v", f)
	}
	r.must(r.a.SetFranchiseOverride(r.ctx, 800009, 0, ""))
	if f, _ := r.a.FranchiseOf(r.ctx, 800009); f.ID != 800001 || f.Override {
		t.Errorf("after the override was removed: %+v", f)
	}
}

// TestAniDBSettings: validation, the write-only password, and what a
// change of configuration does to a back-off.
func TestAniDBSettings(t *testing.T) {
	r := newAniDBRig(t)
	def, err := r.a.AniDBSettings(r.ctx)
	r.must(err)
	if def.Enabled || def.HTTPClient != "" || def.HTTPDailyBudget != 100 || def.UDPKeepAlive || !def.HTTPEnabled {
		t.Fatalf("defaults %+v", def)
	}
	bad := DefaultAniDBSettings()
	bad.HTTPClient, bad.UDPClientVersion, bad.HTTPDailyBudget, bad.UDPDailyBudget, bad.UDPLocalPort, bad.Username = "my client", -1, 100000, 0, 80, "a\nb"
	var inv *ErrInvalidAniDBSettings
	if err := r.a.SetAniDBSettings(r.ctx, bad, false); !errors.As(err, &inv) || len(inv.Fields) != 6 {
		t.Fatalf("invalid settings: %v", err)
	}
	r.configure(nil)
	// An update without the password keeps it; clear removes it.
	cfg, _ := r.a.AniDBSettings(r.ctx)
	cfg.Password, cfg.HTTPDailyBudget = "", 50
	r.must(r.a.SetAniDBSettings(r.ctx, cfg, false))
	if got, _ := r.a.AniDBSettings(r.ctx); got.Password != anidbPass || got.HTTPDailyBudget != 50 || !got.UDPConfigured() {
		t.Fatalf("after an update without the password: configured %v", got.UDPConfigured())
	}
	// The password is in no event and no log line; the event names the key.
	rows, err := r.a.Store.Q().ListEventsAfter(r.ctx, db.ListEventsAfterParams{ID: 0, Limit: 1000})
	r.must(err)
	named := false
	for _, e := range rows {
		if strings.Contains(e.Payload, anidbPass) || strings.Contains(e.Payload, "kura\\u0026pass") {
			t.Errorf("event %s holds the password", e.Kind)
		}
		named = named || (e.Kind == "settings.changed" && strings.Contains(e.Payload, `"anidb"`))
	}
	if !named {
		t.Error("no settings.changed event names the AniDB settings")
	}
	// A wrong password: one AUTH, then a back-off, lifted by the correction.
	cfg.Password = "wrong"
	r.must(r.a.SetAniDBSettings(r.ctx, cfg, false))
	if _, err := r.a.AniDBFile(r.ctx, ed2kOf(1), 5); !errors.Is(err, anidb.ErrLoginFailed) {
		t.Fatalf("wrong password: %v", err)
	}
	var be *anidb.BackoffError
	if _, err := r.a.AniDBFile(r.ctx, ed2kOf(1), 5); !errors.As(err, &be) || be.Kind != anidb.BackoffAuth || r.count("AUTH") != 1 {
		t.Fatalf("second attempt with a wrong password: %v (%d AUTH)", err, r.count("AUTH"))
	}
	cfg.Password = anidbPass
	r.must(r.a.SetAniDBSettings(r.ctx, cfg, false))
	if m, err := r.a.AniDBFile(r.ctx, ed2kOf(1), 5); err != nil || m != nil {
		t.Errorf("after the password was corrected: %v", err)
	}
	cfg.Password = ""
	r.must(r.a.SetAniDBSettings(r.ctx, cfg, true))
	if got, _ := r.a.AniDBSettings(r.ctx); got.Password != "" || got.UDPConfigured() {
		t.Error("clear_password kept the password")
	}
	// The test: PING, AUTH, one HTTP request; a second one costs no HTTP
	// request.
	r.configure(nil)
	r.http.Set(testfakes.AniDBXMLAnime{AID: AniDBTestAID, Type: "TV Series", Titles: [][3]string{{"x-jat", "main", "Test"}}})
	before := len(r.udp.Packets())
	res, err := r.a.TestAniDB(r.ctx)
	r.must(err)
	if !res.OK || res.UDP.Outcome != "ok" || res.Auth.Outcome != "ok" || res.HTTP.Outcome != "ok" || res.AID != 1 || r.http.Count() != 1 {
		t.Fatalf("test %+v", res)
	}
	if got := r.udp.Commands()[before:]; !reflect.DeepEqual(got, []string{"PING", "AUTH"}) {
		t.Errorf("test packets %v", got)
	}
	if res, _ := r.a.TestAniDB(r.ctx); !res.OK || r.http.Count() != 1 || !strings.Contains(res.HTTP.Detail, "cache") {
		t.Errorf("second test: %+v, %d requests", res.HTTP, r.http.Count())
	}
	// Closing the application logs out.
	r.must(r.a.Close())
	if cmds := r.udp.Commands(); cmds[len(cmds)-1] != "LOGOUT" {
		t.Errorf("last packet %s", cmds[len(cmds)-1])
	}
}

// TestUnresolvedRecordDoesNotBlockTheQueue: a record that names an episode
// nobody knows waits on the schedule, and the files behind it are asked
// about in the same run.
func TestUnresolvedRecordDoesNotBlockTheQueue(t *testing.T) {
	r := newAniDBRig(t)
	r.configure(nil)
	for n := 1; n <= 2; n++ {
		r.acquire(fmt.Sprintf("[SubsPlease] Kura no Shiro - %02d (1080p) [ABCD000%d].mkv", n, n), shiroSize+int64(n), ed2kOf(n))
		rec := shiroRecord(8100000+n, fmt.Sprintf("%02d", n))
		if n == 1 {
			rec["other_episodes"] = "8199999,50"
		}
		r.file(9900000+n, shiroSize+int64(n), ed2kOf(n), rec)
	}
	if res := r.lookups(); res.Unresolved != 1 || res.Found != 1 || res.Stopped != "" || res.Remaining != 0 {
		t.Fatalf("first run: %+v", res)
	}
	r.clock.Advance(FileLookupSchedule[0] - 10*time.Minute)
	if res := r.lookups(); res.Unresolved != 0 || r.count("EPISODE") != 1 {
		t.Fatalf("tried again early: %+v, %d EPISODE packets", res, r.count("EPISODE"))
	}
	// However long it stays unknown, it is only asked at the last interval.
	for range 2 * len(FileLookupSchedule) {
		r.clock.Advance(FileLookupSchedule[len(FileLookupSchedule)-1])
		if res := r.lookups(); res.Unresolved != 1 {
			t.Fatalf("a due retry: %+v", res)
		}
	}
	r.udp.AddEpisode(testfakes.AniDBEpisode{EID: 8199999, AID: testfakes.AIDShiro, EpNo: "3", Type: 1, Title: "Kura"})
	r.clock.Advance(FileLookupSchedule[len(FileLookupSchedule)-1])
	if res := r.lookups(); res.Found != 1 || r.count("FILE") != 2 {
		t.Fatalf("after AniDB learned the episode: %+v, %d FILE packets", res, r.count("FILE"))
	}
}

// TestLookupsOfGoneFilesDoNotFillTheBatch: older lookups whose files are
// gone are neither asked about, nor counted, nor in the way of newer ones.
func TestLookupsOfGoneFilesDoNotFillTheBatch(t *testing.T) {
	f := newFilesRig(t)
	f.configure(nil)
	for n := range anizipLookupBatch {
		_, err := f.a.Store.Q().InsertAniDBFileLookup(f.ctx, db.InsertAniDBFileLookupParams{Ed2k: ed2kOf(100 + n), Size: 1000, CreatedAt: f.a.Store.Now(), UpdatedAt: f.a.Store.Now()})
		f.must(err)
	}
	f.clock.Advance(time.Minute)
	f.acquire(shiro3, shiroSize, ed2kOf(3))
	f.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))
	res := f.lookups()
	if res.AniZip.Asked != 1 || res.Asked != 1 || res.Found != 1 || res.Remaining != 0 {
		t.Fatalf("with ani.zip first: %+v", res)
	}
	// The same with AniDB alone.
	f.must(f.a.SetSettingText(f.ctx, SettingAniZipFileLookups, "false"))
	f.acquire("[SubsPlease] Kura no Shiro - 02 (1080p) [ABCD0002].mkv", shiroSize+2, ed2kOf(2))
	f.file(9900002, shiroSize+2, ed2kOf(2), shiroRecord(8100002, "02"))
	if res := f.lookups(); res.Asked != 1 || res.Found != 1 || res.Remaining != 0 {
		t.Fatalf("AniDB alone: %+v", res)
	}
}

// TestMovedEpisodeFollowsTheNewerDocument: an episode AniDB moved to another
// anime is stored under it, whichever of the two is refreshed first; an
// older document does not take it back.
func TestMovedEpisodeFollowsTheNewerDocument(t *testing.T) {
	r := newAniDBRig(t)
	const from, to, eid = 800001, 800002, 8100009
	doc := func(aid int, eps ...int) *anidb.Anime {
		an := &anidb.Anime{AID: aid, Type: "TV Series"}
		for n, e := range eps {
			an.Episodes = append(an.Episodes, anidb.Episode{EID: e, Kind: "R", Number: n + 1, Titles: []anidb.EpisodeTitle{{Lang: "en", Value: "Moved"}}})
		}
		return an
	}
	put := func(an *anidb.Anime, at time.Time) {
		t.Helper()
		_, _, err := r.a.storeAnimeMetadata(r.ctx, an, at)
		r.must(err)
	}
	under := func() int64 {
		t.Helper()
		e, err := r.a.Store.Q().GetAniDBEpisode(r.ctx, eid)
		r.must(err)
		return e.Aid
	}
	t0 := r.clock.Now()
	put(doc(from, eid), t0)
	put(doc(to, eid), t0.Add(time.Hour))
	if got := under(); got != to {
		t.Fatalf("after the new anime's refresh the episode is under %d", got)
	}
	put(doc(from), t0.Add(2*time.Hour))
	if got := under(); got != to {
		t.Fatalf("after the old anime's refresh the episode is under %d", got)
	}
	put(doc(from, eid), t0)
	if got := under(); got != to {
		t.Fatalf("an older document took the episode back to %d", got)
	}
}

// TestUnansweredEpisodeStopsTheRun: a network failure says nothing about the
// record, so it does not use up a retry.
func TestUnansweredEpisodeStopsTheRun(t *testing.T) {
	r := newAniDBRigWith(t, func(o *Options) {
		tune := o.TuneAniDB
		o.TuneAniDB = func(h *anidb.HTTPConfig, u *anidb.UDPConfig, i *anidb.ImagesConfig, d *anidb.Deps) {
			tune(h, u, i, d)
			u.Addr = "nowhere"
		}
	})
	r.configure(nil)
	r.acquire(shiro3, shiroSize, ed2kOf(3))
	_, err := r.a.Store.Q().InsertAniDBFileLookup(r.ctx, db.InsertAniDBFileLookupParams{Ed2k: ed2kOf(3), Size: shiroSize, CreatedAt: r.a.Store.Now(), UpdatedAt: r.a.Store.Now()})
	r.must(err)
	rec, err := json.Marshal(anidb.FileRecord{FID: 9900003, EID: 8199999})
	r.must(err)
	r.must(r.a.keepLookupRecord(r.ctx, ed2kOf(3), shiroSize, string(rec)))
	if res := r.lookups(); res.Stopped != "error" || res.Unresolved != 0 || res.Remaining != 1 {
		t.Fatalf("without a network: %+v", res)
	}
}
