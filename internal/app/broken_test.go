package app

import (
	"database/sql"
	"net/http"
	"testing"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/fsmeta"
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
