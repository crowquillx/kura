package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
	"github.com/crowquillx/kura/internal/worker"
)

// runSweep runs the scheduled wanted sweep in place.
func (r *acqRig) runSweep() WantedSweepResult {
	r.t.Helper()
	out, err := r.a.Handlers()[KindWantedSweep](r.ctx, worker.Job{Payload: []byte(`{"kind":"all"}`), Beat: func(context.Context) error { return nil }})
	r.must(err)
	return out.(WantedSweepResult)
}

// runQueued leases and runs the next runnable job of a kind and returns its
// result; ok is false when none is runnable.
func (r *acqRig) runQueued(kind string) (any, bool) {
	r.t.Helper()
	l, err := r.a.Store.LeaseJob(r.ctx, kind, "test", time.Minute)
	if errors.Is(err, sql.ErrNoRows) || l == nil {
		return nil, false
	}
	r.must(err)
	res, err := r.a.Handlers()[kind](r.ctx, worker.Job{ID: l.JobID, Kind: l.Kind, Payload: []byte(l.Payload), Beat: func(context.Context) error { return nil }})
	r.must(err)
	r.must(r.a.Store.CompleteJob(r.ctx, l, res))
	return res, true
}

func (r *acqRig) lastSearch() (time.Time, acquire.SearchReport) {
	r.t.Helper()
	m, err := r.a.Store.Q().GetMonitor(r.ctx, r.monitor)
	r.must(err)
	var rep acquire.SearchReport
	_ = json.Unmarshal([]byte(m.LastSearch), &rep)
	if !m.LastSearchAt.Valid {
		return time.Time{}, rep
	}
	t, err := store.ParseTime(m.LastSearchAt.String)
	r.must(err)
	return t, rep
}

// TestWantedSweep: the scheduled sweep searches the oldest-searched monitor
// and leaves it alone through the cooldown; the hourly cap per indexer
// stops it; a person's sweep goes past the cooldown, goes on in a later job
// when a cap stops it, and records nothing when there is nothing of its
// kind to look for.
func TestWantedSweep(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	clock := testfakes.NewFakeClock()
	r.a.Store.Clock = clock.Now

	res := r.runSweep()
	if res.Visited != 1 || res.Searched != 1 || res.Grabbed != 1 || len(res.AirSearches) != 0 || res.Stopped != "" {
		t.Fatalf("first sweep: %+v", res)
	}
	searches := r.prow.Searches()
	rows, err := r.a.Store.Q().ListIndexers(ctx)
	r.must(err)
	if n := r.a.IndexerRequests(rows[0].ID); n < searches {
		t.Errorf("the indexer was sent %d searches and %d requests were counted", searches, n)
	}
	if _, rep := r.lastSearch(); rep.Cause != "wanted sweep" || rep.Queries == 0 {
		t.Errorf("report of the sweep's search: %+v", rep)
	}

	// Inside the cooldown nothing is searched.
	clock.Advance(2 * time.Hour)
	if res := r.runSweep(); res.Visited != 0 || res.Searched != 0 || r.prow.Searches() != searches {
		t.Fatalf("sweep inside the cooldown: %+v", res)
	}

	// Past it, a cap below one search's worth of queries stops the sweep
	// before it asks anything.
	clock.Advance(23 * time.Hour)
	r.must(r.a.SetSettingText(ctx, SettingIndexerHourlyCap, "5"))
	if res := r.runSweep(); res.Stopped != "indexer caps reached" || res.Remaining != 1 || res.Continued != 0 || r.prow.Searches() != searches {
		t.Fatalf("sweep at the cap: %+v", res)
	}

	// A person's sweep is stopped by the cap too, and goes on later.
	if _, _, err := r.a.SearchWanted(ctx, "sometimes"); !errors.Is(err, ErrBadWantKind) {
		t.Fatalf("a bad kind: %v", err)
	}
	id, created, err := r.a.SearchWanted(ctx, acquire.WantMissing)
	r.must(err)
	if again, created2, err := r.a.SearchWanted(ctx, acquire.WantMissing); err != nil || again != id || !created || created2 {
		t.Fatalf("a second sweep of the same kind: %d %v %v", again, created2, err)
	}
	out, ok := r.runQueued(KindWantedSweep)
	if !ok {
		t.Fatal("the sweep was not queued")
	}
	manual := out.(WantedSweepResult)
	if !manual.Manual || manual.Stopped != "indexer caps reached" || manual.Continued == 0 || r.prow.Searches() != searches {
		t.Fatalf("manual sweep at the cap: %+v", manual)
	}
	if _, ok := r.runQueued(KindWantedSweep); ok {
		t.Fatal("the rest of the sweep ran before the cap allowed it")
	}
	// The cap is lifted; the rest runs once its delay is over.
	r.must(r.a.SetSettingText(ctx, SettingIndexerHourlyCap, "0"))
	clock.Advance(time.Hour)
	out, ok = r.runQueued(KindWantedSweep)
	if !ok {
		t.Fatal("the rest of the sweep did not run")
	}
	if rest := out.(WantedSweepResult); rest.Searched != 1 || rest.Stopped != "" || r.prow.Searches() == searches {
		t.Fatalf("the rest of the sweep: %+v", rest)
	}
	at, rep := r.lastSearch()
	if rep.Want != acquire.WantMissing || !at.Equal(clock.Now()) {
		t.Errorf("report of the manual sweep: %v %+v", at, rep)
	}

	// No upgrade is wanted: an upgrades sweep sends nothing and leaves the
	// monitor's last search as it was.
	clock.Advance(time.Hour)
	if _, _, err := r.a.SearchWanted(ctx, acquire.WantUpgrades); err != nil {
		t.Fatal(err)
	}
	before := r.prow.Searches()
	out, _ = r.runQueued(KindWantedSweep)
	if up := out.(WantedSweepResult); up.Visited != 0 || up.Searched != 0 || r.prow.Searches() != before {
		t.Fatalf("upgrades sweep: %+v", up)
	}
	if at2, _ := r.lastSearch(); !at2.Equal(at) {
		t.Errorf("an upgrades sweep with nothing to look for was recorded at %v", at2)
	}
}

// TestAirSearch: the sweep queues a search of a monitor when an episode
// becomes wanted by its air date, and again at the backoff steps.
func TestAirSearch(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	clock := testfakes.NewFakeClock()
	r.a.Store.Clock = clock.Now
	now := clock.Now()
	// Episodes 1 to 3 aired, the third four hours ago; the delay is three.
	putAniZip(t, r.a, testfakes.AIDShiro, false,
		testfakes.AniZipEpisode{Label: "1", AirDate: "2026-11-16", AirTime: "2026-11-16T08:00:00Z"},
		testfakes.AniZipEpisode{Label: "2", AirDate: "2026-11-23", AirTime: "2026-11-23T08:00:00Z"},
		testfakes.AniZipEpisode{Label: "3", AirDate: "2026-11-30", AirTime: now.Add(-4 * time.Hour).Format(time.RFC3339)})
	old := store.FormatTime(now.Add(-2 * 24 * time.Hour))
	r.must(r.a.Store.Q().SetMonitorSearched(ctx, db.SetMonitorSearchedParams{LastSearchAt: store.NullString(old), LastSearch: "{}", ID: r.monitor}))

	res := r.runSweep()
	if len(res.AirSearches) != 1 || res.AirSearches[0] != r.monitor || res.Visited != 0 {
		t.Fatalf("sweep after the episode aired: %+v", res)
	}
	// Queued once.
	if res := r.runSweep(); len(res.AirSearches) != 0 || res.Visited != 0 {
		t.Fatalf("second sweep: %+v", res)
	}
	out, ok := r.runQueued(KindMonitorSearch)
	if !ok {
		t.Fatal("no air search queued")
	}
	if rep := out.(acquire.SearchReport); rep.Cause != "air-time search" || len(rep.Grabbed) != 1 {
		t.Fatalf("air search: %+v", rep)
	}
	// The next step is three hours after air plus delay, two from now.
	clock.Advance(time.Hour)
	if res := r.runSweep(); len(res.AirSearches) != 0 {
		t.Fatalf("an air search before the next step: %+v", res)
	}
	clock.Advance(time.Hour)
	if res := r.runSweep(); len(res.AirSearches) != 1 {
		t.Fatalf("no air search at the next step: %+v", res)
	}
	// Switched off, there are none.
	r.must(r.a.SetSettingText(ctx, SettingAirSearch, "false"))
	_, _ = r.runQueued(KindMonitorSearch)
	clock.Advance(5 * time.Hour)
	if res := r.runSweep(); len(res.AirSearches) != 0 {
		t.Fatalf("air searches while switched off: %+v", res)
	}
}
