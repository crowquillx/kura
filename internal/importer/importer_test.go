package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/store/storetest"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

// loadFixtures builds the in-memory mapping data from the hand-written
// fixtures of internal/mapping (Naruto, aid 239, TVDB 78857, among others).
func loadFixtures(t testing.TB) *datasets.Loaded {
	t.Helper()
	open := func(name string) *os.File {
		f, err := os.Open(filepath.Join("..", "mapping", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	al, err := mapping.ParseAnimeLists(open("anime-lists.xml"))
	if err != nil {
		t.Fatal(err)
	}
	am, err := mapping.ParseAnimap(open("animap.json"))
	if err != nil {
		t.Fatal(err)
	}
	return loaded(mapping.Merge(al, am))
}

func loaded(eff *mapping.Effective) *datasets.Loaded {
	l := &datasets.Loaded{Effective: eff, Index: mapping.NewIndex(eff), Version: "test", EIDs: map[domain.EpisodeRef]int{}}
	for _, e := range eff.Episodes {
		if e.EID > 0 {
			l.EIDs[e.Ref] = e.EID
		}
	}
	return l
}

const (
	libRoot   = "/library"
	mountRoot = "/mnt/remote"
	show      = "anime/Naruto (2002) [tvdbid-78857]"
	release   = mountRoot + "/__all__/Naruto.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE"
)

type env struct {
	t   *testing.T
	ctx context.Context
	mem *fsmeta.MemFS
	st  *store.Store
	e   *Engine
	now time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	v := &env{t: t, ctx: ctx, mem: fsmeta.NewMemFS(), st: st, now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	st.Clock = func() time.Time { return v.now }
	for _, r := range []db.InsertStorageRootParams{
		{Name: "reference", Kind: "library", Path: libRoot, MediaPath: "/media/library", CreatedAt: st.Now()},
		{Name: "debrid", Kind: "mount", Path: mountRoot, MediaPath: "/media/remote", Sentinel: "__all__", CreatedAt: st.Now()},
	} {
		if _, err := st.Q().InsertStorageRoot(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	v.must(v.mem.AddDir(libRoot))
	v.must(v.mem.Mount(mountRoot, 7))
	v.e = New(v.mem, st, loadFixtures(t))
	return v
}

func (v *env) must(err error) {
	v.t.Helper()
	if err != nil {
		v.t.Fatal(err)
	}
}

// link adds a release file and a Sonarr-style link to it.
func (v *env) link(linkRel, target string, size int64) {
	v.t.Helper()
	if _, err := v.mem.Lstat(v.ctx, target); err != nil {
		v.must(v.mem.AddFile(target, size))
	}
	v.must(v.mem.AddSymlink(filepath.Join(libRoot, linkRel), target))
}

func (v *env) run() Report {
	v.t.Helper()
	rep, err := v.e.Run(v.ctx, "reference", 0)
	v.must(err)
	if got := v.mem.Violations(); len(got) != 0 {
		v.t.Fatalf("content access: %v", got)
	}
	return rep
}

func (v *env) dump() string {
	v.t.Helper()
	d, err := v.st.Dump(v.ctx, store.StateTables...)
	v.must(err)
	return d
}

type assetView struct {
	db.MediaAsset
	Ident db.Identification
	Eps   []string
}

func (v *env) asset(relSuffix string) assetView {
	v.t.Helper()
	assets, err := v.st.Q().ListAssets(v.ctx)
	v.must(err)
	for _, a := range assets {
		if !strings.HasSuffix(a.RelPath, relSuffix) {
			continue
		}
		full, err := v.st.Q().GetAsset(v.ctx, a.ID)
		v.must(err)
		out := assetView{MediaAsset: full}
		out.Ident, err = v.st.Q().GetCurrentIdentification(v.ctx, a.ID)
		if err != nil && err != sql.ErrNoRows {
			v.t.Fatal(err)
		}
		eps, err := v.st.Q().ListAssetEpisodes(v.ctx)
		v.must(err)
		anime, _ := v.st.Q().ListAnime(v.ctx)
		aid := map[int64]int64{}
		for _, an := range anime {
			aid[an.ID] = an.AnidbAid.Int64
		}
		for _, e := range eps {
			if e.AssetID == a.ID {
				out.Eps = append(out.Eps, domain.EpisodeRef{AID: int(aid[e.AnimeID]), Kind: domain.EpKind(e.Kind), Number: int(e.Number)}.Label())
			}
		}
		return out
	}
	v.t.Fatalf("no asset ending in %q", relSuffix)
	return assetView{}
}

// seed creates: a correct link (ep 1), a wrong link on its own (S01E03 ->
// file 103), a file linked from two episodes of which one is wrong (S01E04
// and S03E21 -> file 104), a regular file in the library, and entries that
// are not media.
func (v *env) seed() {
	v.link(show+"/Season 01/Naruto (2002) - S01E01 - 001 - Enter Naruto Uzumaki! [DVD v4][FLAC 2.0][JA+EN][10bit][x264]-JySzE.mkv", release+"/Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1001)
	v.link(show+"/Season 01/Naruto (2002) - S01E03 - 003 - Sasuke and Sakura Friends or Foes [DVD v4][FLAC 2.0][JA+EN][10bit][x264]-JySzE.mkv", release+"/Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1103)
	v.link(show+"/Season 01/Naruto (2002) - S01E04 - 004 - Pass or Fail Survival Test [DVD v4]-JySzE.mkv", release+"/Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1104)
	v.link(show+"/Season 03/Naruto (2002) - S03E21 - 104 - Run Idate Run! [DVD v4]-JySzE.mkv", release+"/Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1104)
	v.must(v.mem.AddFile(libRoot+"/"+show+"/Season 01/Naruto (2002) - S01E05 - 005 - You Failed! [DVD]-Local.mkv", 555))
	v.must(v.mem.AddFile(libRoot+"/"+show+"/tvshow.nfo", 10))
	v.must(v.mem.AddSymlink(libRoot+"/"+show+"/poster.jpg", "/somewhere/poster.jpg"))
}

func TestImportIdentifiesAndIsIdempotent(t *testing.T) {
	v := newEnv(t)
	v.seed()
	rep := v.run()
	if rep.Links != 4 || rep.LocalFiles != 1 || rep.Assets != 4 || rep.AssetsNew != 4 || rep.SourcesNew != 5 || rep.SkippedEntries != 2 {
		t.Fatalf("report: %+v", rep)
	}
	if rep.Identify.ByStatus["auto"] != 3 || rep.Identify.ByStatus["review"] != 1 {
		t.Fatalf("identify: %+v", rep.Identify)
	}
	for name, s := range rep.IO {
		if s.ContentOpens != 0 || s.ContentBytesRead != 0 {
			t.Errorf("%s: content counters %d/%d", name, s.ContentOpens, s.ContentBytesRead)
		}
	}
	if rep.IO["debrid"].Stat.Calls != 3+3 || rep.IO["reference"].Readlink.Calls != 4 {
		t.Errorf("io: one stat per distinct target plus the probe, one readlink per link: %+v", rep.IO)
	}

	ok := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if ok.State != StateAvailable || ok.Size != 1001 || ok.Ident.Status != "auto" || ok.Ident.Tier != "inferred" || ok.Ident.Confidence != 0.95 ||
		strings.Join(ok.Eps, ",") != "1" || ok.Resolution != 480 || ok.ReleaseVersion != 4 || ok.Ident.ContentVerified != 0 {
		t.Errorf("correct link: %+v eps %v", ok, ok.Eps)
	}
	if !strings.HasPrefix(ok.RelPath, "__all__/") {
		t.Errorf("rel_path is the content path inside the mount: %q", ok.RelPath)
	}
	// File 104 has a right link and a wrong one: the identity stands at
	// 0.90 and the wrong link is recorded as a finding.
	linked := v.asset("Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if linked.Ident.Status != "auto" || linked.Ident.Tier != "inferred" || linked.Ident.Confidence != 0.90 || linked.Ident.Reason != "source_link_conflict" ||
		strings.Join(linked.Eps, ",") != "104" {
		t.Errorf("file with a right and a wrong link: %+v eps %v", linked.Ident, linked.Eps)
	}
	findings, _ := v.st.Q().ListOpenSourceFindings(v.ctx)
	if len(findings) != 1 || findings[0].Kind != "wrong_link" || findings[0].AssetID != linked.ID ||
		findings[0].Claimed != `[{"aid":239,"kind":"R","number":4}]` || findings[0].Actual != `[{"aid":239,"kind":"R","number":104}]` || findings[0].DetectedAt == "" {
		t.Fatalf("source findings: %+v", findings)
	}
	if srcs, _ := v.st.Q().ListAssetSourcesOfAsset(v.ctx, linked.ID); len(srcs) != 2 || srcs[0].ID != findings[0].AssetSourceID || !strings.Contains(srcs[0].LinkPath, "S01E04") {
		t.Errorf("the finding names the wrong link: %+v", srcs)
	}
	// File 103 has only the wrong link: the release name is the lone
	// dissenter, and a person decides.
	wrong := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if wrong.Ident.Status != "review" || wrong.Ident.Tier != "weak" || wrong.Ident.Reason != "positional_conflict" || len(wrong.Eps) != 0 {
		t.Errorf("file with only the wrong link: %+v eps %v", wrong.Ident, wrong.Eps)
	}
	ev, _ := v.st.Q().ListEvidence(v.ctx, wrong.Ident.ID)
	conflicts := 0
	for _, e := range ev {
		if e.Verdict == "conflicts" && e.Candidates != "[]" {
			conflicts++
		}
	}
	if conflicts < 3 {
		t.Errorf("want conflicting evidence with candidates stored, got %d of %d rows", conflicts, len(ev))
	}
	local := v.asset("S01E05 - 005 - You Failed! [DVD]-Local.mkv")
	if local.Size != 555 || local.Ident.Status != "auto" || local.Ident.Confidence != 0.70 || strings.Join(local.Eps, ",") != "5" {
		t.Errorf("local file: %+v eps %v", local.Ident, local.Eps)
	}
	eps, _ := v.st.Q().ListEpisodes(v.ctx)
	anime, _ := v.st.Q().ListAnime(v.ctx)
	if len(anime) != 1 || anime[0].AnidbAid.Int64 != 239 || anime[0].MainTitle != "Naruto" || anime[0].FolderName.Valid || len(eps) != 3 {
		t.Errorf("anime %+v, episodes %+v", anime, eps)
	}

	// Second run over the unchanged tree: nothing changes, no events.
	before := v.dump()
	v.now = v.now.Add(time.Hour)
	rep2 := v.run()
	if rep2.Changed() || rep2.Events != 0 || rep2.Identify.Considered != 0 {
		t.Errorf("second run: %+v", rep2)
	}
	if after := v.dump(); after != before {
		t.Error("second run changed state tables")
	}
	// A forced re-run of the identifier reaches the same results.
	st, err := v.e.Reidentify(v.ctx)
	v.must(err)
	if st.Considered != 4 || st.Unchanged != 4 || st.Created != 0 {
		t.Errorf("reidentify: %+v", st)
	}
	if after := v.dump(); after != before {
		t.Error("reidentify changed state tables")
	}
}

func TestMountDownDowngradesNothing(t *testing.T) {
	for _, mode := range []fsmeta.DownMode{fsmeta.DownVanish, fsmeta.DownHang} {
		v := newEnv(t)
		v.seed()
		v.run()
		okBefore := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
		epsBefore, _ := v.st.Q().ListAssetEpisodes(v.ctx)

		v.mem.SetDown(mountRoot, mode)
		v.now = v.now.Add(time.Hour)
		rep := v.run()
		if rep.Mounts["debrid"].OK() || rep.ByState[StateMountUnavailable] != 3 || rep.ByState[StateMissing] != 0 {
			t.Fatalf("mode %d: report %+v", mode, rep)
		}
		if rep.Identify.Created != 0 {
			t.Errorf("mode %d: identifications were rewritten: %+v", mode, rep.Identify)
		}
		ok := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
		if ok.State != StateMountUnavailable || ok.MissingSince.Valid || ok.Size != 1001 || ok.Ident.ID != okBefore.Ident.ID || ok.Ident.Status != "auto" {
			t.Errorf("mode %d: asset was downgraded: %+v", mode, ok)
		}
		if epsAfter, _ := v.st.Q().ListAssetEpisodes(v.ctx); len(epsAfter) != len(epsBefore) {
			t.Errorf("mode %d: episode links changed: %d -> %d", mode, len(epsBefore), len(epsAfter))
		}
		if local := v.asset("-Local.mkv"); local.State != StateAvailable {
			t.Errorf("mode %d: a local file depends on no mount: %s", mode, local.State)
		}
		// The mount comes back: everything is available again.
		v.mem.SetUp(mountRoot)
		rep = v.run()
		if rep.ByState[StateAvailable] != 4 || v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv").State != StateAvailable {
			t.Errorf("mode %d: after recovery %+v", mode, rep.ByState)
		}
	}
}

func TestDanglingLinkAndRemovedLink(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	target := release + "/Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	v.must(v.mem.Remove(target))
	v.now = v.now.Add(time.Hour)
	firstMissing := store.FormatTime(v.now)
	rep := v.run()
	a := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if rep.ByState[StateMissing] != 1 || a.State != StateMissing || a.MissingSince.String != firstMissing || a.Ident.Status != "auto" || len(a.Eps) != 1 {
		t.Fatalf("dangling link on a healthy mount: %+v (report %+v)", a, rep.ByState)
	}
	// Still missing an hour later: missing_since keeps the first time.
	v.now = v.now.Add(time.Hour)
	if rep := v.run(); rep.Changed() {
		t.Errorf("unchanged missing asset was rewritten: %+v", rep)
	}
	if a := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"); a.MissingSince.String != firstMissing {
		t.Errorf("missing_since moved: %s", a.MissingSince.String)
	}
	// A mount outage must not turn "missing" into something else.
	v.mem.SetDown(mountRoot, fsmeta.DownVanish)
	v.run()
	if a := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"); a.State != StateMissing || a.MissingSince.String != firstMissing {
		t.Errorf("outage changed a missing asset: %+v", a.MediaAsset)
	}
	v.mem.SetUp(mountRoot)
	v.must(v.mem.AddFile(target, 2002))
	v.run()
	if a := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"); a.State != StateAvailable || a.MissingSince.Valid || a.Size != 2002 {
		t.Errorf("target back: %+v", a.MediaAsset)
	}

	// Removing the wrong one of two links leaves the right link and the
	// release name in agreement; the row of the removed link is kept, and
	// the finding about it is resolved, not deleted.
	if open, _ := v.st.Q().ListOpenSourceFindings(v.ctx); len(open) != 1 {
		t.Fatalf("open findings before the link is removed: %+v", open)
	}
	v.must(v.mem.Remove(libRoot + "/" + show + "/Season 01/Naruto (2002) - S01E04 - 004 - Pass or Fail Survival Test [DVD v4]-JySzE.mkv"))
	rep = v.run()
	if rep.SourcesGone != 1 {
		t.Fatalf("report: %+v", rep)
	}
	srcs, _ := v.st.Q().ListAssetSources(v.ctx)
	gone := 0
	for _, s := range srcs {
		if s.Present == 0 {
			gone++
		}
	}
	if len(srcs) != 5 || gone != 1 {
		t.Errorf("sources: %d rows, %d gone", len(srcs), gone)
	}
	fixed := v.asset("Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if fixed.Ident.Status != "auto" || fixed.Ident.Confidence != 0.95 || fixed.Ident.Reason != "" || strings.Join(fixed.Eps, ",") != "104" {
		t.Errorf("after the wrong link is gone: %+v eps %v", fixed.Ident, fixed.Eps)
	}
	rows, _ := v.st.Dump(v.ctx, "identifications")
	if superseded := strings.Count(rows, "source_link_conflict"); superseded != 1 {
		t.Errorf("superseded identifications are kept, not deleted: found %d rows with the old reason", superseded)
	}
	if open, _ := v.st.Q().ListOpenSourceFindings(v.ctx); len(open) != 0 {
		t.Errorf("the finding outlived its link: %+v", open)
	}
	if all, _ := v.st.Dump(v.ctx, "asset_source_findings"); strings.Count(all, "wrong_link") != 1 || !strings.Contains(all, store.FormatTime(v.now)) {
		t.Errorf("the resolved finding is kept with its resolution time:\n%s", all)
	}
	if ev, _ := v.st.Dump(v.ctx, "events"); strings.Count(ev, "source_finding.detected") != 1 || strings.Count(ev, "source_finding.resolved") != 1 {
		t.Error("finding events: want one detected and one resolved")
	}
}

func TestManualDecisionSurvivesRerun(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	wrong := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	v.must(v.e.Confirm(v.ctx, wrong.ID, []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 103}}, "the file name is right"))
	confirmed := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if confirmed.Ident.Status != "confirmed" || confirmed.Ident.Manual != 1 || strings.Join(confirmed.Eps, ",") != "103" || confirmed.Ident.ID == wrong.Ident.ID {
		t.Fatalf("confirm: %+v eps %v", confirmed.Ident, confirmed.Eps)
	}
	// The automatic review row is kept and points at the manual one.
	all, _ := v.st.Dump(v.ctx, "identifications")
	if !strings.Contains(all, "positional_conflict") {
		t.Error("the superseded identification was deleted")
	}

	st, err := v.e.Reidentify(v.ctx)
	v.must(err)
	if st.ManualKept != 1 || st.Created != 0 {
		t.Errorf("reidentify: %+v", st)
	}
	// A change that would normally trigger identification must not either.
	v.must(v.mem.AddSymlink(libRoot+"/"+show+"/Season 03/Naruto (2002) - S03E20 - 103 - The Race Is On! [DVD v4]-JySzE.mkv", release+"/Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"))
	rep := v.run()
	if rep.SourcesNew != 1 || rep.Identify.ManualKept != 1 || rep.Identify.Created != 0 {
		t.Errorf("import after a new link: %+v", rep)
	}
	after := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if after.Ident.ID != confirmed.Ident.ID || after.Ident.Status != "confirmed" || strings.Join(after.Eps, ",") != "103" {
		t.Errorf("manual decision was replaced: %+v", after.Ident)
	}
	if err := v.e.Confirm(v.ctx, 9999, []domain.EpisodeRef{{AID: 239, Kind: "R", Number: 1}}, ""); err == nil {
		t.Error("confirming an unknown asset was accepted")
	}
}

func TestRunsAsDedupedJob(t *testing.T) {
	v := newEnv(t)
	v.seed()
	id, created, err := v.e.Enqueue(v.ctx, "reference")
	v.must(err)
	id2, created2, err := v.e.Enqueue(v.ctx, "reference")
	v.must(err)
	if !created || created2 || id != id2 {
		t.Fatalf("dedupe per storage root: %d/%v then %d/%v", id, created, id2, created2)
	}
	rep, err := v.e.RunJob(v.ctx, "test-worker", id)
	v.must(err)
	if rep.Assets != 4 {
		t.Fatalf("report: %+v", rep)
	}
	job, _ := v.st.Q().GetJob(v.ctx, id)
	lib, _ := v.st.Q().GetStorageRootByName(v.ctx, "reference")
	if job.State != "succeeded" || job.Kind != "scan_root" || job.DedupeKey != fmt.Sprintf("scan_root:%d", lib.ID) || !strings.Contains(job.Result, `"assets":4`) {
		t.Errorf("job: %+v", job)
	}
	io, _ := v.st.Q().SumIOCounters(v.ctx)
	if len(io) != 2 || io[0].Snapshots != 1 || io[0].ContentOpens != 0 || io[0].ContentBytesRead != 0 || io[0].ReadlinkCalls != 4 {
		t.Errorf("io counters: %+v", io)
	}
	// A finished job cannot be run again, and a job another worker holds
	// cannot be taken: the command line and the server share one job kind
	// and one dedupe key per root, so they cannot overlap.
	if _, err := v.e.RunJob(v.ctx, "test-worker", id); !errors.Is(err, ErrJobTaken) {
		t.Errorf("running a finished job: %v", err)
	}
	held, created, err := v.e.Enqueue(v.ctx, "reference")
	v.must(err)
	if !created {
		t.Fatal("a new scan was not queued after the first finished")
	}
	if l, err := v.st.LeaseJob(v.ctx, JobKind, "the-server", time.Minute); err != nil || l == nil || l.JobID != held {
		t.Fatalf("server lease: %+v %v", l, err)
	}
	if again, created, err := v.e.Enqueue(v.ctx, "reference"); err != nil || created || again != held {
		t.Errorf("a second scan of the root was queued next to a running one: %d %v %v", again, created, err)
	}
	if _, err := v.e.RunJob(v.ctx, "test-worker", held); !errors.Is(err, ErrJobTaken) {
		t.Errorf("the command line ran a job the server holds: %v", err)
	}
	if _, _, err := v.e.Enqueue(v.ctx, "no-such-root"); err == nil {
		t.Fatal("a scan of an unknown root was queued")
	}
	jobs, _ := v.st.Q().CountJobsByState(v.ctx)
	if len(jobs) != 2 {
		t.Errorf("jobs by state: %+v", jobs)
	}
}

func TestUnmappedTargetAndPathMap(t *testing.T) {
	v := newEnv(t)
	// The link was written in another namespace (/data/debrid); the map
	// translates it to Kura's view of the mount.
	v.must(v.mem.AddFile(mountRoot+"/__all__/[Grp] Naruto - 002 [480p]/[Grp] Naruto - 002 [480p].mkv", 77))
	v.must(v.mem.AddSymlink(libRoot+"/"+show+"/Season 01/Naruto (2002) - S01E02 - 002 - My Name Is Konohamaru!.mkv", "/data/debrid/__all__/[Grp] Naruto - 002 [480p]/[Grp] Naruto - 002 [480p].mkv"))
	v.must(v.mem.AddSymlink(libRoot+"/"+show+"/Season 01/Naruto (2002) - S01E06 - 006 - x.mkv", "/elsewhere/file.mkv"))
	rep := v.run()
	if rep.UnmappedTarget != 2 || rep.Assets != 0 {
		t.Fatalf("without a map: %+v", rep)
	}
	v.must(v.st.SetSetting(v.ctx, SettingPathMap, []fsmeta.Mapping{{From: "/data/debrid", To: mountRoot}}))
	rep = v.run()
	if rep.UnmappedTarget != 1 || rep.Assets != 1 {
		t.Fatalf("with a map: %+v", rep)
	}
	a := v.asset("[Grp] Naruto - 002 [480p].mkv")
	if a.Size != 77 || a.Ident.Status != "auto" || strings.Join(a.Eps, ",") != "2" {
		t.Errorf("mapped asset: %+v eps %v", a.Ident, a.Eps)
	}
	srcs, _ := v.st.Q().ListAssetSources(v.ctx)
	if len(srcs) != 1 || !strings.HasPrefix(srcs[0].LinkTarget, "/data/debrid/") {
		t.Errorf("the link target is stored as written: %+v", srcs)
	}
}

// TestConfirmManyIsAllOrNothing: several decisions are written together,
// and one that cannot be written leaves every asset as it was.
// TestConfirmWithIsOneWrite: what a caller adds to a confirm is written
// with the decision or not at all.
func TestConfirmWithIsOneWrite(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	const name = "Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	before := v.asset(name)
	refs := []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 103}}
	failed := errors.New("the rule could not be stored")
	sawDecision := false
	err := v.e.ConfirmWith(v.ctx, before.ID, refs, "", func(q *db.Queries) error {
		// The decision is visible to what is written with it.
		rows, err := q.ListAssetEpisodes(v.ctx)
		for _, r := range rows {
			sawDecision = sawDecision || (r.AssetID == before.ID && r.Number == 103 && r.IdentificationID != before.Ident.ID)
		}
		if err != nil {
			return err
		}
		return failed
	})
	if !errors.Is(err, failed) || !sawDecision {
		t.Fatalf("a failing addition: %v (decision seen: %v)", err, sawDecision)
	}
	if after := v.asset(name); after.Ident.ID != before.Ident.ID || after.Ident.Manual != 0 {
		t.Fatalf("the decision outlived the failed addition: %+v", after.Ident)
	}
	ran := false
	v.must(v.e.ConfirmWith(v.ctx, before.ID, refs, "by hand", func(*db.Queries) error { ran = true; return nil }))
	if after := v.asset(name); !ran || after.Ident.Status != "confirmed" || after.Ident.Manual != 1 || strings.Join(after.Eps, ",") != "103" {
		t.Fatalf("confirm with an addition (ran %v): %+v eps %v", ran, after.Ident, after.Eps)
	}
}

func TestConfirmManyIsAllOrNothing(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	const name = "Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	wrong := v.asset(name)
	err := v.e.ConfirmMany(v.ctx, []Confirmation{
		{AssetID: wrong.ID, Refs: []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 103}}},
		{AssetID: 9999, Refs: []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 1}}},
	})
	if !errors.Is(err, ErrNoAsset) {
		t.Fatalf("an unknown asset: %v", err)
	}
	if after := v.asset(name); after.Ident.ID != wrong.Ident.ID {
		t.Fatalf("a failed batch wrote: %+v", after.Ident)
	}
	v.must(v.e.ConfirmMany(v.ctx, []Confirmation{
		{AssetID: wrong.ID, Refs: []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 103}}, Note: "pack"},
	}))
	if after := v.asset(name); after.Ident.Status != "confirmed" || after.Ident.Manual != 1 || strings.Join(after.Eps, ",") != "103" {
		t.Fatalf("batch confirm: %+v eps %v", after.Ident, after.Eps)
	}
}

// A link that moves to another file while part of the library cannot be read
// still has the file it left identified again; the links the walk did not
// reach keep counting.
func TestMovedLinkDuringAnIncompleteWalk(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	const file = "Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	if a := v.asset(file); a.Ident.Reason != "source_link_conflict" {
		t.Fatalf("before: %+v", a.Ident)
	}
	wrong := libRoot + "/" + show + "/Season 01/Naruto (2002) - S01E04 - 004 - Pass or Fail Survival Test [DVD v4]-JySzE.mkv"
	right := release + "/Naruto.004.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	v.must(v.mem.Remove(wrong))
	v.must(v.mem.AddFile(right, 1004))
	v.must(v.mem.AddSymlink(wrong, right))
	v.e.FS = failDir{v.mem, libRoot + "/" + show + "/Season 03"}
	rep := v.run()
	if len(rep.WalkErrors) != 1 || rep.SourcesGone != 0 {
		t.Fatalf("report: %+v", rep)
	}
	check := func(when string) {
		t.Helper()
		if a := v.asset(file); a.Ident.Status != "auto" || a.Ident.Reason != "" || a.Ident.Confidence != 0.95 {
			t.Errorf("%s: %+v", when, a.Ident)
		}
	}
	check("after the incomplete walk")
	v.e.FS = v.mem
	if rep := v.run(); rep.Changed() {
		t.Errorf("the clean scan changed something: %+v", rep)
	}
	check("after the clean walk")
}

// failDir fails the listing of one directory.
type failDir struct {
	fsmeta.FS
	dir string
}

func (f failDir) ReadDir(ctx context.Context, p string) ([]fsmeta.Entry, error) {
	if p == f.dir {
		return nil, errors.New("input/output error")
	}
	return f.FS.ReadDir(ctx, p)
}

// An empty root is what a library on a mount that is down looks like.
func TestEmptyLibraryRootKeepsTheLinks(t *testing.T) {
	v := newEnv(t)
	if rep := v.run(); len(rep.WalkErrors) != 0 {
		t.Fatalf("a new, empty library: %+v", rep.WalkErrors)
	}
	v.must(v.mem.Mount(libRoot, 9))
	v.seed()
	v.run()
	before := v.dump()
	v.mem.SetDown(libRoot, fsmeta.DownVanish)
	if rep := v.run(); rep.Changed() || len(rep.WalkErrors) != 1 {
		t.Errorf("report: %+v", rep)
	}
	if v.dump() != before {
		t.Error("the scan of an empty root changed the library state")
	}
}

// A run that stops before the release folders are judged still replaces the
// identification of a file that lost the link it rested on.
func TestStoppedScanJudgesTheFileALinkLeft(t *testing.T) {
	v := newEnv(t)
	v.seed()
	for i := range batchSize {
		v.must(v.mem.AddFile(fmt.Sprintf("%s/zz/Filler - %03d.mkv", libRoot, i), 555))
	}
	v.run()
	const file = "Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	if a := v.asset(file); a.Ident.Status != "auto" {
		t.Fatalf("before: %+v", a.Ident)
	}
	right := libRoot + "/" + show + "/Season 03/Naruto (2002) - S03E21 - 104 - Run Idate Run! [DVD v4]-JySzE.mkv"
	other := release + "/Naruto.104.v5.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	v.must(v.mem.Remove(right))
	v.must(v.mem.AddFile(other, 1104))
	v.must(v.mem.AddSymlink(right, other))
	stop, beats := errors.New("stop"), 0
	v.e.Beat = func(context.Context) error {
		if beats++; beats == 2 {
			return stop
		}
		return nil
	}
	if _, err := v.e.Run(v.ctx, "reference", 0); !errors.Is(err, stop) {
		t.Fatalf("the run was not stopped: %v", err)
	}
	check := func(when string) {
		t.Helper()
		if a := v.asset(file); a.Ident.Status != "review" || a.Ident.Reason != "positional_conflict" {
			t.Errorf("%s: %+v", when, a.Ident)
		}
	}
	check("after the stopped scan")
	v.e.Beat = nil
	v.run()
	check("after the next scan")
}
