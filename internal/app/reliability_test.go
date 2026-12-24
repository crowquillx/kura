package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/store/storetest"
	"github.com/crowquillx/kura/internal/testfakes"
	"github.com/crowquillx/kura/internal/worker"
)

// TestPublishGateHoldsRemovalsOnly: a scheduled publish whose plan removes
// more than the gate allows applies the rest, reports the refused removals
// in its result and in an event, and keeps the links.
func TestPublishGateHoldsRemovalsOnly(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	before := r.links()
	if len(before) != 1 {
		t.Fatalf("links %v", before)
	}
	// The only asset leaves the library behind Kura's back: the plan would
	// remove every published link.
	assets, err := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: rep.Grabbed[0], Valid: true})
	r.must(err)
	r.must(r.a.Store.Q().SetAssetState(ctx, db.SetAssetStateParams{State: "retired", LastSeenAt: r.a.Store.Now(), ID: assets[0].ID}))
	pres, err := r.a.Store.Q().ListPresentations(ctx)
	r.must(err)
	payload, _ := json.Marshal(publishPayload{PresentationID: pres[0].ID})
	out, err := r.a.runPublish(ctx, worker.Job{Kind: KindPublish, Payload: payload})
	r.must(err)
	res := out.(PublishJobResult)
	if res.RemovalsRefused != 1 || len(res.Warnings) == 0 || !strings.Contains(res.Warnings[len(res.Warnings)-1], "held back") {
		t.Fatalf("result %+v", res)
	}
	if got := r.links(); len(got) != 1 {
		t.Fatalf("a link was removed past the gate: %v", got)
	}
	if n := eventKinds(t, r.a, "publish.removals_refused"); n != 1 {
		t.Fatalf("%d publish.removals_refused events", n)
	}
	// A conversion is all or nothing: it refuses with the gate's error.
	if _, err := r.a.ConvertPresentation(ctx, pres[0], "franchise", PublishOptions{}); err == nil || !strings.Contains(err.Error(), "too large a share") {
		t.Fatalf("conversion over the gate: %v", err)
	}
	r.assertMountUntouched()
}

// TestPublishRefusesOverlap: a storage root that overlaps the presentation
// root is refused with a clear error, never skipped, and the comparison
// stays in one namespace.
func TestPublishRefusesOverlap(t *testing.T) {
	cases := []struct {
		name, path, media, want string
	}{
		// Kura sees the root inside the published tree; the media server
		// sees it elsewhere. Comparing the media path alone missed it.
		{"path inside", "/inside", "/media/elsewhere", "write inside a storage root"},
		{"path above", "/..", "/media/other", "write inside a storage root"},
		{"media path inside", "/srv/other", "/inside", "point into the published tree"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			resolve := func(p string) string {
				if strings.HasPrefix(p, "/srv") || strings.HasPrefix(p, "/media") {
					return p
				}
				return filepath.Clean(r.pub + p)
			}
			r.must(r.a.UpsertRoot(ctx, "overlap", "library", resolve(c.path), resolve(c.media), "", false))
			pres, err := r.a.Store.Q().ListPresentations(ctx)
			r.must(err)
			_, err = r.a.Publish(ctx, pres[0], PublishOptions{DryRun: true})
			if !errors.Is(err, publish.ErrConfig) || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), `"overlap"`) {
				t.Fatalf("publish = %v", err)
			}
		})
	}
}

// TestEachRootHasItsOwnFS: the real filesystem is routed per storage root,
// so a hung mount fills only its own in-flight slots.
func TestEachRootHasItsOwnFS(t *testing.T) {
	ctx := context.Background()
	a, err := Open(ctx, Options{DataDir: storetest.Dir(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	one, two := t.TempDir(), t.TempDir()
	if err := a.UpsertRoot(ctx, "one", "library", one, "", "", false); err != nil {
		t.Fatal(err)
	}
	if err := a.UpsertRoot(ctx, "two", "mount", two, "/media/two", "", false); err != nil {
		t.Fatal(err)
	}
	fsys, err := a.FS()
	if err != nil {
		t.Fatal(err)
	}
	r := a.RootsFS()
	if fsys != fsmeta.FS(r) {
		t.Fatal("FS is not the router")
	}
	f1, f2, other := r.For(one+"/x.mkv"), r.For(two+"/y.mkv"), r.For("/srv/elsewhere")
	if f1 == f2 || f1 == other || f2 == other || fsmeta.FS(a.LocalFS()) == f1 || a.LocalFS() == other {
		t.Fatalf("roots share a filesystem: %p %p %p local %p", f1, f2, other, a.LocalFS())
	}
	// A restart registers the stored roots again.
	a.Close()
	a, err = Open(ctx, Options{DataDir: a.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if got := a.RootsFS().Prefixes(); len(got) != 2 {
		t.Fatalf("after a restart: %q", got)
	}
}

// TestAcquisitionAcrossNamespaces: Decypharr sees the mount at another path
// than Kura. With import.path_map the job resolves and imports; without it
// the job does not resolve.
func TestAcquisitionAcrossNamespaces(t *testing.T) {
	for _, mapped := range []bool{true, false} {
		t.Run(fmt.Sprintf("mapped=%v", mapped), func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			r.dec.LinkMountDir = "/decypharr/mnt"
			if mapped {
				raw, _ := json.Marshal([]fsmeta.Mapping{{From: "/decypharr/mnt", To: "/mnt/debrid"}})
				if invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{"import.path_map": raw}); err != nil || len(invalid) != 0 {
					t.Fatal(invalid, err)
				}
			}
			rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			r.must(r.drive())
			a, err := r.a.Store.Q().GetAcquisition(ctx, rep.Grabbed[0])
			r.must(err)
			if !mapped {
				if a.State == "available" {
					t.Fatalf("resolved without a path map: %s", a.State)
				}
				return
			}
			if a.State != "available" || a.ImportStep != "settled" {
				t.Fatalf("acquisition %s %q", a.State, a.ImportStep)
			}
			assets, err := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
			r.must(err)
			if len(assets) != 1 || assets[0].Size != 700<<20 || !strings.HasPrefix(assets[0].RelPath, "__all__/") {
				t.Fatalf("assets %+v", assets)
			}
			if links := r.links(); len(links) != 1 {
				t.Fatalf("links %v", links)
			}
			r.assertMountUntouched()
		})
	}
}

// TestResolveDeadline: a job the backend reports complete whose files never
// resolve is given up after acquire.resolve_timeout_hours with the cause
// unresolvable and a detail that says what was missing; nothing is asked of
// the backend.
func TestResolveDeadline(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *acqRig)
		why   string
	}{
		{"folder never appears", func(r *acqRig) { r.dec.HoldLinks = true }, "no folder"},
		{"links point at nothing", func(r *acqRig) { r.dec.LinkMountDir = "/decypharr/mnt" }, "import.path_map"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			q := r.a.Store.Q()
			if got := r.a.SettingInt(ctx, SettingResolveTimeout); got != 6 {
				t.Fatalf("default resolve timeout %d", got)
			}
			c.setup(r)
			start := time.Now()
			r.a.Store.Clock = func() time.Time { return start }
			rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			r.must(r.drive())
			id := rep.Grabbed[0]
			a, _ := q.GetAcquisition(ctx, id)
			if a.State != acquire.StSubmitted && a.State != acquire.StProcessing || a.CompleteAt == "" {
				t.Fatalf("state %s, complete at %q", a.State, a.CompleteAt)
			}
			r.a.Store.Clock = func() time.Time { return start.Add(5 * time.Hour) }
			r.must(r.drive())
			if a, _ = q.GetAcquisition(ctx, id); a.InfoHash != h40('a') {
				t.Fatalf("gave up before the deadline: %s %s", a.State, a.InfoHash)
			}
			r.a.Store.Clock = func() time.Time { return start.Add(6*time.Hour + time.Minute) }
			r.must(r.drive())
			hist, _ := q.ListAcquisitionHistory(ctx, id)
			found := false
			for _, h := range hist {
				if h.Cause == acquire.CauseUnresolvable {
					found = true
					if !strings.Contains(h.Detail, c.why) {
						t.Errorf("detail %s", h.Detail)
					}
				}
			}
			if !found {
				t.Fatalf("history %q", r.history(id))
			}
			if got := r.auditOf(id); len(got) != 0 {
				t.Fatalf("the backend was asked to change something: %v", got)
			}
			r.assertMountUntouched()
		})
	}
}

// permanentlyRemoved grabs episode 3, imports it, and lets the provider drop
// it until Reconcile calls it permanently removed. It returns the
// acquisition.
func (r *acqRig) permanentlyRemoved() int64 {
	r.t.Helper()
	ctx := r.ctx
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	// Another entry stays, or the probe would call an empty __all__
	// unhealthy.
	r.dec.Seed("another entry", testfakes.FakeFile{Name: "file.mkv", Size: 1})
	r.dec.Expire(h40('a'))
	for i := 0; i < 2; i++ {
		_, err := r.engine().Reconcile(ctx)
		r.must(err)
	}
	a, err := r.a.Store.Q().GetAcquisition(ctx, id)
	r.must(err)
	if a.State != acquire.StPermanentlyRemoved {
		r.t.Fatalf("setup: %s", a.State)
	}
	return id
}

// TestSameReleaseAgain: an asset that went missing does not hold its own
// release as "in the library"; the next search grabs the same info hash
// first, Kura drops Decypharr's stale entry (audited) so the add asks the
// provider again, and the file comes back at the same link.
func TestSameReleaseAgain(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	old := r.permanentlyRemoved()
	linksBefore := r.links() // kept through the grace period
	if len(linksBefore) != 1 {
		t.Fatalf("links %v", linksBefore)
	}
	// The provider still has it cached; Kura's search sees it again.
	r.dec.Torrent(h40('a'), relSubs, true, testfakes.FakeFile{Name: relSubs, Size: 700 << 20})
	m, err := r.a.Store.Q().GetMonitor(ctx, r.monitor)
	r.must(err)
	wants, p, lib, err := r.engine().WantedOf(ctx, m)
	r.must(err)
	if !lib.MissingHashes[h40('a')] || lib.Hashes[h40('a')] {
		t.Fatalf("library hashes %v, missing %v", lib.Hashes, lib.MissingHashes)
	}
	var refs []domain.EpisodeRef
	for _, w := range wants {
		refs = append(refs, w.Ref)
	}
	res, err := r.engine().Search(ctx, testfakes.AIDShiro, refs, p, lib)
	r.must(err)
	for _, f := range res.Candidates {
		for _, flag := range f.Flags {
			if flag == "in_library" && f.Release.InfoHash == h40('a') {
				t.Fatalf("the missing release is flagged in_library: %v", f.Flags)
			}
		}
	}
	// A person may hand the same magnet over again.
	if _, err := r.engine().Handoff(ctx, acquire.HandoffInput{AID: testfakes.AIDShiro, Magnet: "magnet:?xt=urn:btih:" + h40('a') + "&dn=" + url.QueryEscape(relSubs),
		DryRun: true}); err != nil {
		t.Fatalf("hand-off of the missing release: %v", err)
	}
	// The scheduled search grabs it, the same hash first.
	r.a.Store.Clock = func() time.Time { return time.Now().Add(time.Hour) }
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	if len(rep.Grabbed) == 0 {
		t.Fatalf("nothing grabbed: %+v", rep)
	}
	r.must(r.drive())
	var again db.Acquisition
	for _, id := range rep.Grabbed {
		a, err := r.a.Store.Q().GetAcquisition(ctx, id)
		r.must(err)
		if a.InfoHash == h40('a') {
			again = a
		}
	}
	if again.ID == 0 || again.State != acquire.StAvailable || again.ImportStep != "settled" {
		t.Fatalf("re-grab of the same release: %+v", again)
	}
	if got := r.auditOf(old); !reflect.DeepEqual(got, []string{"forget:requested", "forget:ok"}) {
		t.Fatalf("audit of the old acquisition %v", got)
	}
	if len(r.dec.DebridRemoves) != 0 {
		t.Fatalf("content was removed at the provider: %v", r.dec.DebridRemoves)
	}
	assets, err := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: again.ID, Valid: true})
	r.must(err)
	if len(assets) != 1 || assets[0].State != "available" {
		t.Fatalf("assets %+v", assets)
	}
	if got := r.links(); !reflect.DeepEqual(got, linksBefore) {
		t.Fatalf("links %v, before %v", got, linksBefore)
	}
	r.assertMountUntouched()
}

func TestSameReleaseFirst(t *testing.T) {
	c := func(h byte) acquire.Candidate { return acquire.Candidate{Title: string(h), InfoHash: h40(h)} }
	cases := []struct {
		name    string
		in      []acquire.Candidate
		missing map[string]bool
		want    string
	}{
		{"none missing", []acquire.Candidate{c('b'), c('a')}, nil, "ba"},
		{"missing moves first", []acquire.Candidate{c('b'), c('c'), c('a')}, map[string]bool{h40('a'): true}, "abc"},
		{"order kept", []acquire.Candidate{c('b'), c('a'), c('c'), c('d')}, map[string]bool{h40('d'): true, h40('a'): true}, "adbc"},
	}
	for _, tc := range cases {
		got := ""
		for _, x := range acquire.SameReleaseFirst(tc.in, tc.missing) {
			got += x.Title
		}
		if got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

// TestPermanentlyRemovedComesBack: a provider outage longer than two
// reconciliation passes no longer loses the files for good. The removed
// acquisition is looked at again every acquire.removed_recheck_hours: a
// mount that is down concludes nothing, files still gone are noted, files
// back make it available again with its assets, and the history keeps
// every step.
func TestPermanentlyRemovedComesBack(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	q := r.a.Store.Q()
	start := time.Now()
	r.a.Store.Clock = func() time.Time { return start }
	id := r.permanentlyRemoved()
	// The loss queued a search of the monitor at once: a replacement at the
	// same path should land within the media server's grace.
	if n := r.queuedJobs(KindMonitorSearch); n != 1 {
		t.Fatalf("%d monitor searches queued after the files were lost", n)
	}
	if got := r.a.SettingInt(ctx, SettingRemovedRecheck); got != 24 {
		t.Fatalf("default recheck %d", got)
	}
	assetState := func() string {
		rows, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: id, Valid: true})
		r.must(err)
		return rows[0].State
	}
	reconcile := func(at time.Duration) acquire.ReconcileReport {
		r.a.Store.Clock = func() time.Time { return start.Add(at) }
		rep, err := r.engine().Reconcile(ctx)
		r.must(err)
		return rep
	}
	// Not due yet: not looked at.
	if rep := reconcile(time.Hour); rep.RemovedRechecked != 0 {
		t.Fatalf("rechecked before the interval: %+v", rep)
	}
	// Due, still gone: noted, nothing moves.
	if rep := reconcile(25 * time.Hour); rep.RemovedRechecked != 1 || rep.RemovedRecovered != 0 {
		t.Fatalf("still gone: %+v", rep)
	}
	// The next check waits for the interval again.
	if rep := reconcile(26 * time.Hour); rep.RemovedRechecked != 0 {
		t.Fatalf("rechecked twice within the interval: %+v", rep)
	}
	// The provider has it again, but the mount is down: nothing concluded.
	r.dec.Restore(h40('a'))
	r.mem.SetDown("/mnt/debrid", fsmeta.DownVanish)
	if rep := reconcile(50 * time.Hour); rep.RemovedRechecked != 1 || rep.RemovedRecovered != 0 {
		t.Fatalf("mount down: %+v", rep)
	}
	if a, _ := q.GetAcquisition(ctx, id); a.State != acquire.StPermanentlyRemoved || assetState() != "missing" {
		t.Fatalf("mount down moved it: %s, asset %s", a.State, assetState())
	}
	r.mem.SetUp("/mnt/debrid")
	// Back on a healthy mount: available, with its asset.
	if rep := reconcile(51 * time.Hour); rep.RemovedRecovered != 1 {
		t.Fatalf("files back: %+v", rep)
	}
	a, _ := q.GetAcquisition(ctx, id)
	if a.State != acquire.StAvailable || a.MissingChecks != 0 || assetState() != "available" {
		t.Fatalf("after the files came back: %s checks %d asset %s", a.State, a.MissingChecks, assetState())
	}
	h := r.history(id)
	want := []string{"available>temporarily_unavailable:target_missing", "temporarily_unavailable>permanently_removed:target_missing_twice",
		"permanently_removed>available:" + acquire.CauseTargetsBack}
	if got := h[len(h)-3:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("history %q", h)
	}
	// The episode is no longer wanted.
	m, _ := q.GetMonitor(ctx, r.monitor)
	wants, _, _, err := r.engine().WantedOf(ctx, m)
	r.must(err)
	for _, w := range wants {
		if w.Ref.Number == 3 && w.Reason == "missing" {
			t.Fatalf("episode 3 still wanted as missing: %+v", wants)
		}
	}
	r.assertMountUntouched()
}

// TestPermanentlyRemovedRetiredWhenReplaced: once other files hold its
// episodes and no link points at its files, a removed acquisition is
// retired instead of being looked for for ever.
func TestPermanentlyRemovedRetiredWhenReplaced(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	q := r.a.Store.Q()
	start := time.Now()
	r.a.Store.Clock = func() time.Time { return start }
	old := r.permanentlyRemoved()
	// The same release comes back through a re-grab: the new acquisition
	// takes the files over.
	r.dec.Torrent(h40('a'), relSubs, true, testfakes.FakeFile{Name: relSubs, Size: 700 << 20})
	r.a.Store.Clock = func() time.Time { return start.Add(time.Hour) }
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	if len(rep.Grabbed) == 0 {
		t.Fatal("nothing grabbed")
	}
	// Even with removal of replaced content on, the release the new
	// acquisition holds is not deleted at the provider.
	raw, _ := json.Marshal(true)
	if invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingRemoveReplaced: raw}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	r.a.Store.Clock = func() time.Time { return start.Add(30 * time.Hour) }
	out, err := r.engine().Reconcile(ctx)
	r.must(err)
	if out.RemovedRetired != 1 {
		t.Fatalf("report %+v, history %q", out, r.history(old))
	}
	if a, _ := q.GetAcquisition(ctx, old); a.State != acquire.StRetired {
		t.Fatalf("old acquisition %s", a.State)
	}
	// Nothing asked the provider to delete the release the new acquisition
	// holds.
	if len(r.dec.DebridRemoves) != 0 {
		t.Fatalf("debrid removes %v", r.dec.DebridRemoves)
	}
	if got := r.auditOf(old); !reflect.DeepEqual(got, []string{"forget:requested", "forget:ok", "remove:requested", "remove:refused"}) {
		t.Fatalf("audit %v", got)
	}
	r.assertMountUntouched()
}

// TestReconcileBrake: a backend restart, a changed folder layout or a
// partial listing looks like a mass deletion. When more than
// acquire.missing_brake_percent of a root's acquisitions (and at least
// three) miss files in one pass on a mount that probes healthy, none of
// them moves toward removal and an event says so; a loss below the share,
// or with the brake off, takes the usual path.
func TestReconcileBrake(t *testing.T) {
	cases := []struct {
		name        string
		brake       int // percent; -1 keeps the default
		present     int // clones whose files are on the mount
		missing     int // clones whose files are not
		wantBraked  int
		wantTempOut int // acquisitions made temporarily_unavailable
	}{
		{"all miss", -1, 0, 3, 1, 0},
		{"most miss", -1, 1, 3, 1, 0},
		{"half miss", -1, 3, 2, 0, 3}, // 3 of 6: not above 50 %
		{"too few", -1, 0, 1, 0, 2},   // 2 of 2, but fewer than 3
		{"brake off", 0, 0, 3, 0, 4},
		{"low share", 25, 5, 2, 1, 0}, // 3 of 8 is above 25 %
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			q := r.a.Store.Q()
			if got := r.a.SettingInt(ctx, SettingMissingBrake); got != 50 {
				t.Fatalf("default brake %d", got)
			}
			if tc.brake >= 0 {
				raw, _ := json.Marshal(tc.brake)
				invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingMissingBrake: raw})
				if err != nil || len(invalid) != 0 {
					t.Fatal(invalid, err)
				}
			}
			rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			r.must(r.drive())
			orig, err := q.GetAcquisition(ctx, rep.Grabbed[0])
			r.must(err)
			origAssets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: orig.ID, Valid: true})
			r.must(err)
			// Another entry keeps __all__ from being empty, which the probe
			// calls unhealthy.
			r.dec.Seed("another entry", testfakes.FakeFile{Name: "file.mkv", Size: 1})
			// Clones of the imported acquisition on the same root, each with
			// its own release and file.
			now := r.a.Store.Now()
			for i := 0; i < tc.present+tc.missing; i++ {
				name := fmt.Sprintf("clone %d", i)
				if i < tc.present {
					r.dec.Seed(name, testfakes.FakeFile{Name: "file.mkv", Size: 100})
				}
				id, err := q.InsertAcquisition(ctx, db.InsertAcquisitionParams{AnidbAid: orig.AnidbAid, BackendID: orig.BackendID, Ownership: "managed",
					State: acquire.StAvailable, Protocol: "torrent", InfoHash: h40(byte('m' + i)), JobID: h40(byte('m' + i)), Title: name,
					Candidates: "[]", Action: "grab", CreatedAt: now, UpdatedAt: now})
				r.must(err)
				r.must(q.SetAcquisitionImportStep(ctx, db.SetAcquisitionImportStepParams{ImportStep: "settled", UpdatedAt: now, ID: id}))
				asset, err := q.InsertAsset(ctx, db.InsertAssetParams{StorageRootID: origAssets[0].StorageRootID, RelPath: "__all__/" + name + "/file.mkv",
					Size: 100, State: "available", FirstSeenAt: now, LastSeenAt: now, Release: "{}"})
				r.must(err)
				r.must(q.SetAssetAcquired(ctx, db.SetAssetAcquiredParams{InfoHash: h40(byte('m' + i)), AcquisitionID: sql.NullInt64{Int64: id, Valid: true},
					IdentHints: "{}", ID: asset}))
			}
			// The original's files go too.
			r.dec.Expire(h40('a'))
			linksBefore := r.links()

			out, err := r.engine().Reconcile(ctx)
			r.must(err)
			if out.BrakedRoots != tc.wantBraked {
				t.Fatalf("braked roots %d, want %d: %+v", out.BrakedRoots, tc.wantBraked, out)
			}
			temp, checks := 0, 0
			for _, a := range r.acquisitions() {
				switch a.State {
				case acquire.StTempUnavailable:
					temp++
				case acquire.StAvailable:
				default:
					t.Errorf("acquisition %d is %s", a.ID, a.State)
				}
				checks += int(a.MissingChecks)
			}
			if temp != tc.wantTempOut {
				t.Fatalf("%d temporarily unavailable, want %d: %+v", temp, tc.wantTempOut, out)
			}
			if n := eventKinds(t, r.a, "acquisition.reconcile_braked"); n != tc.wantBraked {
				t.Errorf("%d reconcile_braked events", n)
			}
			if tc.wantBraked > 0 {
				if out.BrakeHeld != 1+tc.missing || checks != 0 {
					t.Errorf("held %d, missing checks %d: %+v", out.BrakeHeld, checks, out)
				}
				// A second braked pass still moves nothing toward removal.
				out, err = r.engine().Reconcile(ctx)
				r.must(err)
				for _, a := range r.acquisitions() {
					if a.State != acquire.StAvailable {
						t.Errorf("second braked pass moved %d to %s", a.ID, a.State)
					}
				}
			}
			if got := r.links(); !reflect.DeepEqual(got, linksBefore) {
				t.Errorf("links %v, before %v", got, linksBefore)
			}
			r.assertMountUntouched()
		})
	}
}

// TestHealthObservation: a reconciliation pass asks each backend for its
// job list once and lists each acquisition folder once, instead of a Stat
// per file; a backend whose list cannot be read falls back to the Stat.
// The listing is recorded as evidence and never decides presence: a job
// the backend still lists whose files are gone is missing.
func TestHealthObservation(t *testing.T) {
	cases := []struct {
		name       string
		listStatus int
		expire     bool
		wantState  string
		wantList   int
		wantDirs   int
		wantStats  int
		wantJob    string // backend_job in the transition's detail
	}{
		{"present", 0, false, acquire.StAvailable, 1, 1, 0, ""},
		{"gone, job still listed", 0, true, acquire.StTempUnavailable, 1, 1, 0, "complete"},
		{"list unreadable: stat", http.StatusInternalServerError, false, acquire.StAvailable, 0, 0, 1, ""},
		{"list unreadable, gone", http.StatusInternalServerError, true, acquire.StTempUnavailable, 0, 0, 1, "-"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			r.must(r.drive())
			id := rep.Grabbed[0]
			r.dec.Seed("another entry", testfakes.FakeFile{Name: "file.mkv", Size: 1})
			r.dec.ListStatus = tc.listStatus
			if tc.expire {
				r.dec.Expire(h40('a'))
			}
			out, err := r.engine().Reconcile(ctx)
			r.must(err)
			if out.Listings != tc.wantList || out.DirReads != tc.wantDirs || out.Stats != tc.wantStats {
				t.Fatalf("listings %d, dir reads %d, stats %d: %+v", out.Listings, out.DirReads, out.Stats, out)
			}
			a, err := r.a.Store.Q().GetAcquisition(ctx, id)
			r.must(err)
			if a.State != tc.wantState {
				t.Fatalf("state %s, want %s", a.State, tc.wantState)
			}
			if tc.wantJob != "" {
				hist, err := r.a.Store.Q().ListAcquisitionHistory(ctx, id)
				r.must(err)
				var d map[string]any
				r.must(json.Unmarshal([]byte(hist[len(hist)-1].Detail), &d))
				got, ok := d["backend_job"]
				if tc.wantJob == "-" && ok || tc.wantJob != "-" && got != tc.wantJob {
					t.Fatalf("detail %v", d)
				}
			}
			r.assertMountUntouched()
		})
	}
}
