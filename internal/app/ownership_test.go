package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/testfakes"
)

const shokoRoot = "/shoko"

// ownedRig is the acquisition rig plus a reference library that holds the
// sequel of the monitored anime, and a franchise that joins the two.
func ownedRig(t *testing.T) *acqRig {
	t.Helper()
	r := newAcqRig(t)
	r.must(r.mem.AddDir(shokoRoot + "/Kura no Shiro [AniDB Anime=800002]/Season 1"))
	r.must(r.mem.AddSymlink(shokoRoot+"/Kura no Shiro [AniDB Anime=800002]/Season 1/Kura no Shiro Zoku - 01.mkv", "/elsewhere/z01.mkv"))
	r.must(r.a.UpsertRoot(r.ctx, "shoko", importer.RootReference, shokoRoot, "", "", false))
	// The sequel and the first season are one franchise, as a franchise
	// presentation would lay them out.
	r.must(r.a.SetFranchiseOverride(r.ctx, testfakes.AIDShiro, testfakes.AIDShiroZoku, "test"))
	res, err := r.a.ScanReference(r.ctx, "shoko")
	r.must(err)
	if res.Added != 1 || res.Ownership.Conflicts != 0 {
		t.Fatalf("reference scan %+v", res)
	}
	return r
}

func setPolicy(r *acqRig, v string) {
	r.t.Helper()
	raw, _ := json.Marshal(v)
	invalid, err := r.a.SetSettings(r.ctx, map[string]json.RawMessage{SettingOwnedElsewhere: raw})
	if err != nil || len(invalid) != 0 {
		r.t.Fatal(invalid, err)
	}
}

func TestOwnershipCheck(t *testing.T) {
	r := ownedRig(t)
	ctx := r.ctx
	want := &library.Ownership{Root: "shoko", ShowFolder: "Kura no Shiro [AniDB Anime=800002]", ViaAID: testfakes.AIDShiroZoku}
	for aid, relation := range map[int]string{testfakes.AIDShiroZoku: library.OwnedSame, testfakes.AIDShiro: library.OwnedFranchise, testfakes.AIDNagai: ""} {
		o, err := r.a.OwnedElsewhere(ctx, aid)
		r.must(err)
		switch {
		case relation == "":
			if o != nil {
				t.Errorf("anime %d: %+v, want not owned", aid, o)
			}
		case o == nil || o.Relation != relation || o.Root != want.Root || o.ShowFolder != want.ShowFolder || o.ViaAID != want.ViaAID || o.RootID == 0:
			t.Errorf("anime %d: %+v, want %s through %d", aid, o, relation, want.ViaAID)
		}
	}
	if got := r.a.OwnedPolicy(ctx); got != OwnedRefuse {
		t.Errorf("default policy %q", got)
	}
	raw, _ := json.Marshal("sometimes")
	if invalid, _ := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingOwnedElsewhere: raw}); invalid[SettingOwnedElsewhere] == "" {
		t.Error("an unknown policy was accepted")
	}
	// The reference root gets its own schedule and needs no dataset.
	plan, err := r.a.Schedules(ctx)
	r.must(err)
	found := false
	for _, s := range plan {
		found = found || (s.Kind == KindScanReference && strings.HasPrefix(s.DedupeKey, "scan_reference:"))
	}
	if !found {
		t.Errorf("no reference scan is scheduled: %+v", plan)
	}
	// It is not a library root: the importer refuses to walk it.
	root, _ := r.a.Store.Q().GetStorageRootByName(ctx, "shoko")
	if _, _, err := r.a.EnqueueScan(ctx, root); err == nil {
		t.Error("a reference root was queued for import")
	}
	if _, created, err := r.a.EnqueueReferenceScan(ctx, root); err != nil || !created {
		t.Errorf("reference scan job: %v %v", created, err)
	}
}

// TestOwnedElsewhereRefuse: under the default policy a monitor skips the
// anime with a recorded reason and sends no query, RSS grabs nothing, an
// interactive search marks every candidate and a grab needs an override.
// The override is recorded, the import goes through, and the conflict is
// raised once.
func TestOwnedElsewhereRefuse(t *testing.T) {
	r := ownedRig(t)
	ctx := r.ctx
	before := r.prow.Searches()
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	if len(rep.Grabbed) != 0 || !strings.HasPrefix(rep.Skipped, "owned elsewhere") || rep.OwnedElsewhere == nil || rep.OwnedElsewhere.Relation != library.OwnedFranchise {
		t.Fatalf("monitor search %+v", rep)
	}
	if r.prow.Searches() != before {
		t.Error("a skipped monitor still queried the indexer")
	}
	m, err := r.a.Store.Q().GetMonitor(ctx, r.monitor)
	r.must(err)
	if !m.LastSearchAt.Valid || !strings.Contains(m.LastSearch, "owned elsewhere") {
		t.Errorf("the reason was not recorded on the monitor: %q", m.LastSearch)
	}
	if n := eventKinds(t, r.a, "monitor.skipped"); n != 1 {
		t.Errorf("%d monitor.skipped events", n)
	}
	rss, err := r.engine().RSSSync(ctx, nil)
	r.must(err)
	if len(rss.Grabbed) != 0 || rss.OwnedElsewhere == 0 {
		t.Fatalf("rss %+v", rss)
	}
	if n := len(r.acquisitions()); n != 0 {
		t.Fatalf("%d acquisitions under refuse", n)
	}

	// Interactive search: everything is marked, nothing is planned.
	e := r.engine()
	wants, p, lib, err := e.WantedOf(ctx, m)
	r.must(err)
	res, err := e.Search(ctx, testfakes.AIDShiro, monitor.Grabbable(wants), p, lib)
	r.must(err)
	if res.OwnedElsewhere == nil || res.OwnedPolicy != acquire.OwnedRefuse || len(res.Plan.Chosen) != 0 || len(res.Candidates) == 0 {
		t.Fatalf("search: owned %+v policy %q chosen %d candidates %d", res.OwnedElsewhere, res.OwnedPolicy, len(res.Plan.Chosen), len(res.Candidates))
	}
	key := ""
	for _, f := range res.Candidates {
		marked := false
		for _, flag := range f.Flags {
			marked = marked || flag == "owned_elsewhere"
		}
		if !marked {
			t.Errorf("candidate %q is not marked owned_elsewhere: %v", f.Release.Title, f.Flags)
		}
		if f.Release.Title == relSubs {
			key = f.Key
		}
	}
	if _, err := e.GrabFound(ctx, res, key, r.profile, lib, false); !errors.Is(err, acquire.ErrOwnedElsewhere) {
		t.Fatalf("a grab without the override: %v", err)
	}
	if n := len(r.acquisitions()); n != 0 {
		t.Fatalf("%d acquisitions after a refused grab", n)
	}
	id, err := e.GrabFound(ctx, res, key, r.profile, lib, true)
	r.must(err)
	hist, err := r.a.Store.Q().ListAcquisitionHistory(ctx, id)
	r.must(err)
	if len(hist) != 1 || !strings.Contains(hist[0].Detail, `"owned_elsewhere_override":true`) {
		t.Errorf("the override is not in the history: %+v", hist)
	}
	if n := eventKinds(t, r.a, "acquisition.owned_elsewhere"); n != 1 {
		t.Errorf("%d acquisition.owned_elsewhere events", n)
	}
	r.must(r.drive())
	a, _ := r.a.Store.Q().GetAcquisition(ctx, id)
	if a.State != acquire.StAvailable {
		t.Fatalf("state %s (%s)", a.State, a.LastError)
	}

	// The library now holds an anime whose franchise lives elsewhere.
	ch, err := r.a.RefreshOwnership(ctx)
	r.must(err)
	if ch.Conflicts != 1 || ch.Raised != 1 {
		t.Fatalf("refresh %+v", ch)
	}
	conflicts, err := r.a.OwnershipConflicts(ctx)
	r.must(err)
	if len(conflicts) != 1 || conflicts[0].AID != testfakes.AIDShiro || conflicts[0].Owned.Relation != library.OwnedFranchise || conflicts[0].Owned.ViaAID != testfakes.AIDShiroZoku {
		t.Fatalf("conflicts %+v", conflicts)
	}
	// A second refresh writes nothing.
	dump, err := r.a.Store.Dump(ctx, store.StateTables...)
	r.must(err)
	ch, err = r.a.RefreshOwnership(ctx)
	r.must(err)
	again, _ := r.a.Store.Dump(ctx, store.StateTables...)
	if ch.Raised != 0 || ch.Conflicts != 1 || dump != again || eventKinds(t, r.a, "ownership.conflict") != 1 {
		t.Fatalf("the second refresh changed state: %+v", ch)
	}
	// The reference library drops the show: the conflict is resolved.
	r.must(r.mem.Remove(shokoRoot + "/Kura no Shiro [AniDB Anime=800002]"))
	r.must(r.mem.AddDir(shokoRoot + "/Something Else [AniDB Anime=5]"))
	scan, err := r.a.ScanReference(ctx, "shoko")
	r.must(err)
	if scan.Removed != 1 || scan.Ownership.Resolved != 1 || eventKinds(t, r.a, "ownership.resolved") != 1 {
		t.Fatalf("after the show left the reference library: %+v", scan)
	}
	if vs := r.mem.Violations(); len(vs) > 0 {
		t.Errorf("content access: %v", vs)
	}
}

// TestOwnedElsewhereWarnAndAllow: the other two policies grab; the grab is
// recorded as owned elsewhere, without an override.
func TestOwnedElsewhereWarnAndAllow(t *testing.T) {
	for _, policy := range []string{OwnedWarn, OwnedAllow} {
		t.Run(policy, func(t *testing.T) {
			r := ownedRig(t)
			setPolicy(r, policy)
			rep, err := r.engine().RunMonitorSearch(r.ctx, r.monitor, true)
			r.must(err)
			if len(rep.Grabbed) != 1 || rep.Skipped != "" {
				t.Fatalf("monitor search %+v", rep)
			}
			if n := eventKinds(t, r.a, "acquisition.owned_elsewhere"); n != 1 {
				t.Errorf("%d acquisition.owned_elsewhere events", n)
			}
			// A direct grab is not refused either.
			ep4 := []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 4}}
			if _, err := r.engine().Grab(r.ctx, acquire.GrabInput{AID: testfakes.AIDShiro, Claims: ep4,
				Candidates: []acquire.Candidate{{Title: "x", Protocol: "torrent", InfoHash: h40('9'), Magnet: "magnet:?xt=urn:btih:" + h40('9'), Coverage: ep4}}}); err != nil {
				t.Errorf("direct grab under %s: %v", policy, err)
			}
		})
	}
	// Under refuse the same direct grab is the one that fails.
	r := ownedRig(t)
	ep4 := []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 4}}
	if _, err := r.engine().Grab(r.ctx, acquire.GrabInput{AID: testfakes.AIDShiro, Claims: ep4,
		Candidates: []acquire.Candidate{{Title: "x", Protocol: "torrent", InfoHash: h40('9'), Magnet: "magnet:?xt=urn:btih:" + h40('9'), Coverage: ep4}}}); !errors.Is(err, acquire.ErrOwnedElsewhere) {
		t.Errorf("direct grab under refuse: %v", err)
	}
	// An anime outside the franchise is untouched by all of it.
	ep1 := []domain.EpisodeRef{{AID: testfakes.AIDNagai, Kind: domain.KindRegular, Number: 1}}
	if _, err := r.engine().Grab(r.ctx, acquire.GrabInput{AID: testfakes.AIDNagai, Claims: ep1,
		Candidates: []acquire.Candidate{{Title: "y", Protocol: "torrent", InfoHash: h40('8'), Magnet: "magnet:?xt=urn:btih:" + h40('8'), Coverage: ep1}}}); err != nil {
		t.Errorf("an unrelated anime was refused: %v", err)
	}
}
