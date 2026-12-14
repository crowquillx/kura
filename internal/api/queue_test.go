package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// syntheticHarness is a harness on the synthetic datasets of testfakes,
// with a Decypharr fake on the in-memory filesystem.
func syntheticHarness(t *testing.T) (*harness, *testfakes.Decypharr) {
	t.Helper()
	mem := fsmeta.NewMemFS()
	if err := mem.AddDir(libRoot); err != nil {
		t.Fatal(err)
	}
	if err := mem.Mount(mountRoot, 7); err != nil {
		t.Fatal(err)
	}
	dec := testfakes.NewDecypharr(e2eToken, mem, "/downloads", mountRoot)
	t.Cleanup(dec.Close)
	h := newHarness(t, harnessOptions{mem: mem,
		datasets: func(rt *app.App) error {
			lists, animap, err := testfakes.WriteDatasets(t.TempDir())
			if err != nil {
				return err
			}
			if _, err := rt.Datasets().ImportFile(context.Background(), "anime-lists", lists); err != nil {
				return err
			}
			_, err = rt.Datasets().ImportFile(context.Background(), "animap", animap)
			return err
		}})
	h.rt.SetAcquireHook(nil, func(s *acquire.Settings) { s.PollInterval, s.Polls = 5*time.Millisecond, 3 })
	h.setupAndLogin()
	h.addRoots()
	h.want(h.do("POST", "/backends", M{"name": "decypharr", "kind": "decypharr-torrent", "base_url": dec.Server.URL, "secret": e2eToken, "download_dir": "/downloads"}), 201)
	return h, dec
}

func magnetFor(hash byte, name string) string {
	return "magnet:?xt=urn:btih:" + hx(hash) + "&dn=" + strings.ReplaceAll(name, " ", "+")
}

// TestQueueThroughTheAPI: the list carries what a queue shows (the release
// being got, its size, the progress the engine's own poll saw, when the
// state began), and the bulk route applies one action per acquisition with
// an outcome for each.
func TestQueueThroughTheAPI(t *testing.T) {
	h, dec := syntheticHarness(t)
	dec.DownloadUncached = true
	aid := testfakes.AIDShiro
	ep1 := "[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD1234].mkv"
	ep2 := "[SubsPlease] Kura no Shiro - 02 (1080p) [ABCD1234].mkv"
	dec.Torrent(hx('a'), ep1, false, testfakes.FakeFile{Name: ep1, Size: 700 << 20})
	dec.Torrent(hx('b'), ep2, true, testfakes.FakeFile{Name: ep2, Size: 710 << 20})
	slow := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "magnet": magnetFor('a', ep1)}), 201).Body["acquisition_id"]
	done := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "magnet": magnetFor('b', ep2)}), 201).Body["acquisition_id"]

	row := func(id any) map[string]any {
		for _, it := range items(h.want(h.do("GET", "/acquisitions", nil), 200)) {
			if it["id"] == id {
				return it
			}
		}
		t.Fatalf("acquisition %v not listed", id)
		return nil
	}
	h.eventually("the slow download to be polled", func() bool {
		p, _ := row(slow)["progress"].(map[string]any)
		return p != nil && p["backend_state"] == "downloading"
	})
	it := row(slow)
	p := it["progress"].(map[string]any)
	if it["state"] != "processing" || p["fraction"] != 0.4 || it["candidate_title"] != ep1 || it["size"] == nil || it["state_since"] == nil || it["stuck"] != nil {
		t.Fatalf("in flight: %v", it)
	}
	h.eventually("the cached one to be settled", func() bool { return row(done)["state"] == "available" })
	if it := row(done); it["progress"] != nil || it["stuck"] != nil {
		t.Fatalf("available: %v", it)
	}

	// One refusal does not stop the other.
	r := h.want(h.do("POST", "/acquisitions/bulk", M{"ids": []any{done, slow}, "action": "cancel"}), 200)
	res := r.Body["results"].([]any)
	first, second := res[0].(map[string]any), res[1].(map[string]any)
	if r.Body["succeeded"] != float64(1) || r.Body["failed"] != float64(1) || first["id"] != done || first["ok"] != false || first["code"] != "state_conflict" ||
		second["id"] != slow || second["ok"] != true {
		t.Fatalf("bulk cancel: %s", r.Raw)
	}
	if st := row(slow)["state"]; st != "failed" {
		t.Fatalf("cancelled acquisition is %v", st)
	}
	if code := row(slow)["stuck"].(map[string]any)["code"]; code != "failed" {
		t.Fatalf("stuck of a failed acquisition: %v", code)
	}
	// The queue holds what is on its way or waits for a person.
	queued := items(h.want(h.do("GET", "/acquisitions?queue=true", nil), 200))
	if len(queued) != 1 || queued[0]["id"] != slow {
		t.Fatalf("queue: %v", queued)
	}
	r = h.want(h.do("POST", "/acquisitions/bulk", M{"ids": []any{9999}, "action": "retry"}), 200)
	if fmt.Sprint(r.Body["results"]) != "[map[code:not_found id:9999 message:acquisition not found ok:false]]" {
		t.Fatalf("unknown id: %s", r.Raw)
	}
	for _, bad := range []M{{"ids": []any{1}, "action": "delete"}, {"ids": []any{}, "action": "retry"}, {"ids": []any{1, 1}, "action": "retry"},
		{"ids": []any{1}, "action": "retry", "blocklist": true}} {
		if r := h.do("POST", "/acquisitions/bulk", bad); r.Status != 422 {
			t.Fatalf("%v: %d %s", bad, r.Status, r.Raw)
		}
	}
}

// TestStuckOf names each code from the state, the age of the state and the
// last poll.
func TestStuckOf(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }
	cases := []struct {
		state  string
		age    time.Duration
		prog   app.Progress
		polled bool
		want   string
	}{
		{acquire.StNotCached, 0, app.Progress{}, false, "not_cached"},
		{acquire.StAuthFailure, 0, app.Progress{}, false, "backend_auth"},
		{acquire.StMountUnavailable, 0, app.Progress{}, false, "mount_unavailable"},
		{acquire.StTempUnavailable, 0, app.Progress{}, false, "file_missing"},
		{acquire.StFailed, 0, app.Progress{}, false, "failed"},
		{acquire.StSearching, 10 * time.Minute, app.Progress{}, false, ""},
		{acquire.StSearching, 2 * time.Hour, app.Progress{}, false, "slow_search"},
		{acquire.StProcessing, 2 * time.Hour, app.Progress{BackendState: "downloading"}, false, ""},
		{acquire.StProcessing, 2 * time.Hour, app.Progress{BackendState: "downloading"}, true, "no_progress"},
		{acquire.StProcessing, 2 * time.Hour, app.Progress{BackendState: "downloading", Fraction: 0.1}, true, ""},
		{acquire.StProcessing, 20 * time.Minute, app.Progress{BackendState: "complete", Fraction: 1}, true, "waiting_for_files"},
		{acquire.StProcessing, 5 * time.Minute, app.Progress{BackendState: "complete", Fraction: 1}, true, ""},
		{acquire.StAvailable, 0, app.Progress{}, false, ""},
	}
	for _, c := range cases {
		got := stuckOf(db.Acquisition{State: c.state}, ago(c.age), now, c.prog, c.polled)
		code := ""
		if m, ok := got.(M); ok {
			code = m["code"].(string)
		}
		if code != c.want {
			t.Errorf("%s after %s (%+v, polled %v): %q, want %q", c.state, c.age, c.prog, c.polled, code, c.want)
		}
	}
}
