package app

import (
	"database/sql"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestBackendReportsBroken: Decypharr's repair report makes an acquisition
// temporarily_unavailable while its file still stats, with the cause
// backend_reports_broken; it comes back only when the backend clears it and
// the file is there; a report that cannot be read concludes nothing; and
// the report is only ever read.
func TestBackendReportsBroken(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	acq := func() (state, cause string) {
		a, err := r.a.Store.Q().GetAcquisition(ctx, id)
		r.must(err)
		hist, err := r.a.Store.Q().ListAcquisitionHistory(ctx, id)
		r.must(err)
		return a.State, hist[len(hist)-1].Cause
	}
	assetState := func() string {
		rows, err := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: id, Valid: true})
		r.must(err)
		return rows[0].State
	}
	reconcile := func() acquire.ReconcileReport {
		rep, err := r.engine().Reconcile(ctx)
		r.must(err)
		return rep
	}
	hash := h40('a') // the release that was imported

	// The capability is declared.
	row, _ := r.a.Store.Q().GetBackend(ctx, 1)
	b, _, err := r.a.BackendAdapter(ctx, row)
	r.must(err)
	if !b.Capabilities().RepairHealth {
		t.Fatal("the Decypharr adapter does not declare repair_health")
	}

	// Healthy: the report is read, nothing changes.
	if rep := reconcile(); rep.BackendReports != 1 || rep.BackendBroken != 0 {
		t.Fatalf("healthy: %+v", rep)
	}
	if state, _ := acq(); state != acquire.StAvailable {
		t.Fatalf("healthy: %s", state)
	}

	// Another entry is broken, or another file of this one: not this asset.
	r.dec.SetBroken(h40('9'), "something else.mkv")
	r.dec.SetBroken(hash, "a file Kura does not hold.mkv")
	if rep := reconcile(); rep.BackendBroken != 0 {
		t.Fatalf("an unrelated broken entry: %+v", rep)
	}
	if state, _ := acq(); state != acquire.StAvailable {
		t.Fatalf("an unrelated broken entry moved the acquisition: %s", state)
	}

	// The file Kura holds is reported broken. It still stats.
	r.dec.SetBroken(hash, relSubs)
	out := reconcile()
	state, cause := acq()
	if out.BackendBroken != 1 || state != acquire.StTempUnavailable || cause != acquire.CauseBackendBroken {
		t.Fatalf("reported broken: %+v, %s (%s)", out, state, cause)
	}
	if assetState() != "available" {
		t.Errorf("the asset was marked %s: a report is not a missing file", assetState())
	}
	if n := eventKinds(t, r.a, "asset.backend_broken"); n != 1 {
		t.Errorf("%d asset.backend_broken events", n)
	}
	// Reported again and again: it stays, it is not counted as missing, and
	// it never becomes permanently removed on the report alone.
	for i := 0; i < 4; i++ {
		reconcile()
	}
	if state, cause := acq(); state != acquire.StTempUnavailable || cause != acquire.CauseBackendBroken {
		t.Fatalf("still reported broken: %s (%s)", state, cause)
	}
	if a, _ := r.a.Store.Q().GetAcquisition(ctx, id); a.MissingChecks != 0 {
		t.Errorf("missing checks %d", a.MissingChecks)
	}
	if n := eventKinds(t, r.a, "asset.backend_broken"); n != 1 {
		t.Errorf("the report was recorded again: %d events", n)
	}

	// The report cannot be read: not cleared, as far as Kura knows.
	r.dec.ClearBroken(hash)
	r.dec.SetHealthStatus(http.StatusInternalServerError, false)
	if rep := reconcile(); rep.BackendReports != 0 {
		t.Fatalf("a failing report was counted: %+v", rep)
	}
	if state, _ := acq(); state != acquire.StTempUnavailable {
		t.Fatalf("an unreadable report cleared the acquisition: %s", state)
	}
	// The mount is down while the backend has cleared it: mount_unavailable,
	// and no way back to available without a stat.
	r.dec.SetHealthStatus(0, true) // and the list arrives wrapped in an object
	r.mem.SetDown("/mnt/debrid", fsmeta.DownVanish)
	reconcile()
	if state, _ := acq(); state == acquire.StAvailable {
		t.Fatal("cleared by the backend, but the file was not seen: it must not be available")
	}
	r.mem.SetUp("/mnt/debrid")
	// Cleared, and the file stats.
	reconcile()
	if state, _ := acq(); state != acquire.StAvailable {
		t.Fatalf("cleared and present: %s", state)
	}

	// Broken with no file named: the whole entry.
	r.dec.SetBroken(hash)
	reconcile()
	if state, cause := acq(); state != acquire.StTempUnavailable || cause != acquire.CauseBackendBroken {
		t.Fatalf("entry-level report: %s (%s)", state, cause)
	}
	r.dec.ClearBroken(hash)
	reconcile()
	if state, cause := acq(); state != acquire.StAvailable || cause != acquire.CauseBackendCleared {
		t.Fatalf("cleared: %s (%s)", state, cause)
	}

	// A version without the route: nothing is known, nothing is held back.
	r.dec.SetBroken(hash, relSubs)
	r.dec.SetHealthStatus(http.StatusNotFound, false)
	reconcile()
	if state, _ := acq(); state != acquire.StAvailable {
		t.Fatalf("a backend without the repair API: %s", state)
	}

	// Kura only ever read the report: no check, no repair, no config.
	reads, writes := r.dec.Health()
	if reads == 0 || writes != 0 || r.dec.ConfigCalls != 0 {
		t.Errorf("health reads %d, writes %d, config calls %d", reads, writes, r.dec.ConfigCalls)
	}
	r.assertMountUntouched()
}

// TestBrokenReacquire: an entry the backend keeps reporting broken past
// acquire.broken_grace_hours leads to a recheck at the backend; still
// broken, the same release is added again in place (the stale queue entry
// forgotten, audited); still broken after a second check, the episode is
// wanted again and a replacement takes the link over once imported. Only
// the state "broken" acts: unknown, repairing and stale wait. The link
// stays on the broken file until the replacement is there.
func TestBrokenReacquire(t *testing.T) {
	cases := []struct {
		name       string
		entry      string // per-entry state override; "" follows the report
		readdHeals bool
		wantSteps  []string // broken_step after each pass, from the first one past the grace
		wantFinal  string   // acquisition state at the end
	}{
		{"re-add heals", "", true, []string{acquire.BrokenChecked, acquire.BrokenReadded, acquire.BrokenNone}, acquire.StAvailable},
		{"still broken: replace", "", false, []string{acquire.BrokenChecked, acquire.BrokenReadded, acquire.BrokenRechecked, acquire.BrokenReplace},
			acquire.StTempUnavailable},
		{"unknown waits", "unknown", false, []string{acquire.BrokenChecked, acquire.BrokenChecked, acquire.BrokenChecked}, acquire.StTempUnavailable},
		{"repairing waits", "repairing", false, []string{acquire.BrokenChecked, acquire.BrokenChecked}, acquire.StTempUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			q := r.a.Store.Q()
			start := time.Now()
			clock := start
			r.a.Store.Clock = func() time.Time { return clock }
			rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			r.must(r.drive())
			id := rep.Grabbed[0]
			hash := h40('a')
			r.dec.ReaddHeals = tc.readdHeals
			if tc.entry != "" {
				r.dec.SetEntryStatus(hash, tc.entry)
			}
			reconcile := func(after time.Duration) acquire.ReconcileReport {
				clock = clock.Add(after)
				out, err := r.engine().Reconcile(ctx)
				r.must(err)
				return out
			}
			get := func() db.Acquisition {
				a, err := q.GetAcquisition(ctx, id)
				r.must(err)
				return a
			}
			r.dec.SetBroken(hash, relSubs)
			reconcile(0)
			linksBefore := r.links()
			// Within the grace period nothing is asked.
			reconcile(23 * time.Hour)
			if checks, _ := r.dec.Checks(); checks != 0 || get().BrokenStep != acquire.BrokenNone {
				t.Fatalf("asked within the grace period: %d checks, step %q", checks, get().BrokenStep)
			}
			// Past it: one pass per step, a grace period apart where a step
			// waits for one.
			for i, want := range tc.wantSteps {
				after := time.Hour
				if prev := get().BrokenStep; prev == acquire.BrokenReadded || (tc.entry != "" && i > 0) {
					after = 25 * time.Hour
				}
				reconcile(after)
				if got := get().BrokenStep; got != want {
					t.Fatalf("pass %d: step %q, want %q (%v)", i, got, want, r.history(id))
				}
			}
			a := get()
			if a.State != tc.wantFinal {
				t.Fatalf("state %s, want %s", a.State, tc.wantFinal)
			}
			if got := r.links(); !reflect.DeepEqual(got, linksBefore) {
				t.Fatalf("links moved before a replacement was imported: %v, before %v", got, linksBefore)
			}
			readded := r.dec.Adds[hash] > 1
			if wantReadd := tc.entry == ""; readded != wantReadd {
				t.Fatalf("re-added %v (adds %d)", readded, r.dec.Adds[hash])
			}
			if readded {
				if got := r.auditOf(id); !reflect.DeepEqual(got, []string{"forget:requested", "forget:ok"}) {
					t.Errorf("audit %v", got)
				}
			}
			if checks, _ := r.dec.Checks(); tc.entry != "" && checks != len(tc.wantSteps) {
				t.Errorf("%d checks asked for while the entry was %s, want one per grace period", checks, tc.entry)
			}
			_, writes := r.dec.Health()
			if writes != 0 || r.dec.ConfigCalls != 0 {
				t.Errorf("repair writes %d, config calls %d", writes, r.dec.ConfigCalls)
			}
			if tc.name != "still broken: replace" {
				if n := r.queuedJobs(KindMonitorSearch); n != 0 {
					t.Errorf("%d monitor searches queued while nothing was wanted", n)
				}
				r.assertMountUntouched()
				return
			}
			if n := r.queuedJobs(KindMonitorSearch); n != 1 {
				t.Fatalf("%d monitor searches queued when a replacement became wanted", n)
			}
			// The episode is wanted again; the same release is not grabbed
			// again, the next one is, and it takes the link over.
			m, err := q.GetMonitor(ctx, r.monitor)
			r.must(err)
			wants, _, _, err := r.engine().WantedOf(ctx, m)
			r.must(err)
			wanted := false
			for _, w := range wants {
				wanted = wanted || (w.Ref.Number == 3 && w.Reason == "missing")
			}
			if !wanted {
				t.Fatalf("episode 3 not wanted: %+v", wants)
			}
			r.dec.Torrent(h40('b'), relErai, true, testfakes.FakeFile{Name: relErai, Size: 710 << 20})
			srep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			if len(srep.Grabbed) != 1 {
				t.Fatalf("search %+v", srep)
			}
			if got := get().State; got != acquire.StReplacementPending {
				t.Fatalf("the broken acquisition is %s while its replacement runs", got)
			}
			r.must(r.drive())
			next, err := q.GetAcquisition(ctx, srep.Grabbed[0])
			r.must(err)
			if next.InfoHash != h40('b') || next.State != acquire.StAvailable {
				t.Fatalf("replacement %s %s", next.InfoHash, next.State)
			}
			_, err = r.engine().Reconcile(ctx)
			r.must(err)
			if got := get().State; got != acquire.StRetired {
				t.Fatalf("the broken acquisition is %s after its replacement was imported (%v)", got, r.history(id))
			}
			links := r.links()
			if len(links) != 1 {
				t.Fatalf("links %v", links)
			}
			for _, target := range links {
				if !strings.Contains(target, "Erai-raws") {
					t.Fatalf("the link points at %s", target)
				}
			}
			r.assertMountUntouched()
		})
	}
}
