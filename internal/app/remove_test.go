package app

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

func (r *acqRig) queuedJobs(kind string) int {
	r.t.Helper()
	var n int
	r.must(r.a.Store.ReadDB().QueryRowContext(r.ctx, `SELECT COUNT(*) FROM jobs WHERE kind = ? AND state = 'queued'`, kind).Scan(&n))
	return n
}

func (r *acqRig) auditOf(id int64) []string {
	r.t.Helper()
	rows, err := r.a.Store.Q().ListBackendAudit(r.ctx, 100)
	r.must(err)
	var out []string
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].AcquisitionID.Int64 == id {
			out = append(out, rows[i].Action+":"+rows[i].Outcome)
		}
	}
	return out
}

// TestRemoveAvailableAcquisition: a finished, imported and published grab is
// removed by a person. Its release is blocklisted, its files leave the
// library, the link goes away, the backend deletes the content through its
// API although acquire.remove_replaced is off, the mount is untouched by
// Kura, and the episode is wanted and grabbable again.
func TestRemoveAvailableAcquisition(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	a, _ := r.a.Store.Q().GetAcquisition(ctx, id)
	if a.State != acquire.StAvailable || a.InfoHash != h40('a') || len(r.links()) != 1 {
		t.Fatalf("before: %s %s links %v", a.State, a.InfoHash, r.links())
	}
	if r.a.SettingBool(ctx, SettingRemoveReplaced) {
		t.Fatal("acquire.remove_replaced is on by default")
	}
	res, err := r.a.RemoveAcquisition(ctx, id, acquire.RemoveOptions{Blocklist: true, Reason: "a film of the same name"})
	r.must(err)
	want := acquire.RemoveResult{ID: id, From: acquire.StAvailable, Blocklisted: true, AssetsRetired: 1, Republished: true, Content: acquire.ContentRemoved, MonitorID: r.monitor}
	if !reflect.DeepEqual(res.RemoveResult, want) || !res.SearchQueued {
		t.Fatalf("result %+v", res)
	}
	a, _ = r.a.Store.Q().GetAcquisition(ctx, id)
	if h := r.history(id); a.State != acquire.StRetired || h[len(h)-1] != "available>retired:removed" {
		t.Fatalf("state %s history %q", a.State, h)
	}
	if len(r.links()) != 0 {
		t.Fatalf("links after the removal: %v", r.links())
	}
	assets, _ := r.a.Store.Q().ListAssetsOfAcquisition(ctx, store.NullInt(id))
	if len(assets) != 1 || assets[0].State != "retired" {
		t.Fatalf("assets %+v", assets)
	}
	if got := r.auditOf(id); !reflect.DeepEqual(got, []string{"remove:requested", "remove:ok"}) {
		t.Fatalf("audit %v", got)
	}
	if !reflect.DeepEqual(r.dec.DebridRemoves, []string{h40('a')}) {
		t.Fatalf("debrid removes %v", r.dec.DebridRemoves)
	}
	r.assertMountUntouched()
	blocks, _ := r.a.Store.Q().ListBlocklist(ctx)
	manual := 0
	for _, b := range blocks {
		if b.Reason == "manual" && !b.ExpiresAt.Valid && b.Key == "btih:"+h40('a') && b.Detail == "a film of the same name" {
			manual++
		}
	}
	if manual != 1 {
		t.Fatalf("blocklist %+v", blocks)
	}
	if n := r.queuedJobs(KindMonitorSearch); n != 1 {
		t.Fatalf("monitor searches queued: %d", n)
	}
	// It is over: no second removal, no retry, no cancel.
	e := r.engine()
	if _, err := e.Remove(ctx, id, acquire.RemoveOptions{}); !errors.Is(err, acquire.ErrNotAllowed) {
		t.Fatalf("second removal: %v", err)
	}
	if err := e.Retry(ctx, id); !errors.Is(err, acquire.ErrNotAllowed) {
		t.Fatalf("retry of a removed acquisition: %v", err)
	}
	// The episode is wanted again, and the next search does not take the
	// blocklisted release: a better one arrived meanwhile.
	r.prow.Add(nyaa(relBatch, 'c', 103, 4, 4_000_000_010))
	rep, err = r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	if len(rep.Grabbed) == 0 {
		t.Fatalf("nothing grabbed after the removal: %+v", rep)
	}
	for _, g := range rep.Grabbed {
		if b, _ := r.a.Store.Q().GetAcquisition(ctx, g); b.InfoHash == h40('a') {
			t.Fatalf("the blocklisted release was grabbed again: %+v", b)
		}
	}
	if _, target := linkFor(r.links(), "S01E03"); !strings.Contains(target, "[Kulot]") {
		t.Fatalf("episode 3 points at %q", target)
	}
}

// TestRemoveKeepsWhatIsStillUsed: with automatic publishing off the links
// still point at the files, so the backend is not asked to delete them.
// After a publish the removal is repeated and the content goes.
func TestRemoveKeepsWhatIsStillUsed(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	raw, _ := json.Marshal(false)
	if invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingPublishAuto: raw}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	res, err := r.a.RemoveAcquisition(ctx, id, acquire.RemoveOptions{})
	r.must(err)
	if res.Republished || res.Content != acquire.ContentKept || !strings.Contains(res.ContentDetail, "a published link still points at") || res.Blocklisted {
		t.Fatalf("result %+v", res)
	}
	if len(r.dec.DebridRemoves) != 0 || len(r.links()) != 1 {
		t.Fatalf("removes %v links %v", r.dec.DebridRemoves, r.links())
	}
	if got := r.auditOf(id); !reflect.DeepEqual(got, []string{"remove:requested", "remove:refused"}) {
		t.Fatalf("audit %v", got)
	}
	pres, err := r.a.Store.Q().ListPresentations(ctx)
	r.must(err)
	_, err = r.a.Publish(ctx, pres[0], PublishOptions{Force: true})
	r.must(err)
	if len(r.links()) != 0 {
		t.Fatalf("links after the publish: %v", r.links())
	}
	res, err = r.a.RemoveAcquisition(ctx, id, acquire.RemoveOptions{})
	r.must(err)
	if res.Content != acquire.ContentRemoved || res.SearchQueued || !reflect.DeepEqual(r.dec.DebridRemoves, []string{h40('a')}) {
		t.Fatalf("second removal %+v, removes %v", res, r.dec.DebridRemoves)
	}
	if _, err := r.a.RemoveAcquisition(ctx, id, acquire.RemoveOptions{}); !errors.Is(err, acquire.ErrNotAllowed) {
		t.Fatalf("third removal: %v", err)
	}
	r.assertMountUntouched()
}

// TestRemoveInFlightAndFailed: an acquisition that hangs at its backend
// ends, and its job with it: the removal deletes the queue entry together
// with the provider torrent, without a cancel first, which would delete the
// queue entry that names the torrent. Its episodes are free for another
// grab at once. A failed one ends too and can no longer be retried.
func TestRemoveInFlightAndFailed(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.dec.HoldLinks = true
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	a, _ := r.a.Store.Q().GetAcquisition(ctx, id)
	if !acquire.InFlight(a.State) || r.dec.QueueLen() != 1 {
		t.Fatalf("before: %s, queue %d", a.State, r.dec.QueueLen())
	}
	res, err := r.a.RemoveAcquisition(ctx, id, acquire.RemoveOptions{Reason: "stuck"})
	r.must(err)
	if res.Cancelled || res.AssetsRetired != 0 || res.Content != acquire.ContentRemoved || r.dec.QueueLen() != 0 || len(r.dec.DebridRemoves) != 1 {
		t.Fatalf("result %+v, queue %d, provider removals %v", res, r.dec.QueueLen(), r.dec.DebridRemoves)
	}
	if got := r.auditOf(id); !reflect.DeepEqual(got, []string{"remove:requested", "remove:ok"}) {
		t.Fatalf("audit %v", got)
	}
	a, _ = r.a.Store.Q().GetAcquisition(ctx, id)
	if h := r.history(id); a.State != acquire.StRetired || !strings.HasSuffix(h[len(h)-1], ">retired:removed") {
		t.Fatalf("state %s history %q", a.State, h)
	}
	var flying int
	r.must(r.a.Store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM acquisition_episodes WHERE in_flight = 1`).Scan(&flying))
	if flying != 0 {
		t.Fatalf("episodes still held: %d", flying)
	}
	// The same episode is grabbed again at once.
	rep, err = r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	if len(rep.Grabbed) != 1 || rep.Grabbed[0] == id {
		t.Fatalf("after the removal: %+v", rep)
	}
	r.must(r.drive())
	second := rep.Grabbed[0]
	e := r.engine()
	r.must(e.Cancel(ctx, second, "no"))
	if b, _ := r.a.Store.Q().GetAcquisition(ctx, second); b.State != acquire.StFailed {
		t.Fatalf("cancelled: %s", b.State)
	}
	if _, err := e.Remove(ctx, second, acquire.RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.a.Store.Q().GetAcquisition(ctx, second); b.State != acquire.StRetired {
		t.Fatalf("a failed acquisition after its removal: %s", b.State)
	}
	if err := e.Retry(ctx, second); !errors.Is(err, acquire.ErrNotAllowed) {
		t.Fatalf("retry of a removed acquisition: %v", err)
	}
	r.assertMountUntouched()
}

// TestStalledAcquisition: a job whose progress does not change for the stall
// timeout, at 0 % or at 40 %, is cancelled at its backend, its release is
// blocklisted for a while, and the acquisition goes on with its next
// candidate. A change of progress starts the clock again.
func TestStalledAcquisition(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	second := testfakes.NewDecypharr(acqToken, r.mem, "/downloads-uncached", "/mnt/debrid")
	second.DownloadUncached, second.ZeroProgress = true, true
	t.Cleanup(second.Close)
	second.Torrent(h40('b'), relErai, false, testfakes.FakeFile{Name: relErai, Size: 710 << 20})
	q := r.a.Store.Q()
	now := r.a.Store.Now()
	_, err := q.InsertBackend(ctx, db.InsertBackendParams{Name: "decypharr-uncached", Kind: acquire.KindDecypharrTorrent, BaseUrl: second.Server.URL, Secret: acqToken,
		Category: "kura", DownloadDir: "/downloads-uncached", Enabled: 1, Uncached: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	p := quality.Default()
	p.Uncached = quality.UncachedBest
	doc, _ := json.Marshal(p)
	_, err = q.UpdateQualityProfile(ctx, db.UpdateQualityProfileParams{Name: "default", SchemaVersion: quality.SchemaVersion, Document: string(doc), UpdatedAt: now, ID: r.profile})
	r.must(err)
	if got := r.a.SettingInt(ctx, SettingStallTimeout); got != 6 {
		t.Fatalf("default stall timeout: %d hours", got)
	}
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	id := rep.Grabbed[0]
	a, _ := q.GetAcquisition(ctx, id)
	if a.State != acquire.StProcessing || a.InfoHash != h40('b') {
		t.Fatalf("state %s hash %s", a.State, a.InfoHash)
	}
	// Five hours without progress: it keeps waiting.
	start := time.Now()
	r.a.Store.Clock = func() time.Time { return start.Add(5 * time.Hour) }
	r.must(r.drive())
	if a, _ = q.GetAcquisition(ctx, id); a.State != acquire.StProcessing || second.QueueLen() != 1 {
		t.Fatalf("after five hours: %s, queue %d", a.State, second.QueueLen())
	}
	// With the timeout off it would wait for ever.
	raw, _ := json.Marshal(0)
	if invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingStallTimeout: raw}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	r.a.Store.Clock = func() time.Time { return start.Add(100 * time.Hour) }
	r.must(r.drive())
	if a, _ = q.GetAcquisition(ctx, id); a.State != acquire.StProcessing {
		t.Fatalf("with the timeout off: %s", a.State)
	}
	// The progress moves (to 40 %): the clock starts again, although the
	// job was submitted a hundred hours ago.
	second.ZeroProgress = false
	raw, _ = json.Marshal(6)
	if invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingStallTimeout: raw}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	r.must(r.drive())
	if a, _ = q.GetAcquisition(ctx, id); a.State != acquire.StProcessing || a.Progress != 0.4 {
		t.Fatalf("with progress: %s at %v", a.State, a.Progress)
	}
	r.a.Store.Clock = func() time.Time { return start.Add(105 * time.Hour) }
	r.must(r.drive())
	if a, _ = q.GetAcquisition(ctx, id); a.State != acquire.StProcessing {
		t.Fatalf("five hours at 40 %%: %s", a.State)
	}
	// Stuck at 40 % for the timeout: a stall like one at 0 %.
	r.a.Store.Clock = func() time.Time { return start.Add(106*time.Hour + time.Minute) }
	r.must(r.drive())
	a, _ = q.GetAcquisition(ctx, id)
	h := strings.Join(r.history(id), " ")
	if a.State != acquire.StAvailable || a.InfoHash != h40('a') || !strings.Contains(h, "processing>searching:stalled") {
		t.Fatalf("after the timeout: %s %s, history %q", a.State, a.InfoHash, h)
	}
	hist, _ := q.ListAcquisitionHistory(ctx, id)
	for _, row := range hist {
		if row.Cause == acquire.CauseStalled && !strings.Contains(row.Detail, "stuck at 40%") {
			t.Errorf("stall detail %s", row.Detail)
		}
	}
	if second.QueueLen() != 0 {
		t.Fatalf("the stalled job is still at its backend: %d", second.QueueLen())
	}
	if got := r.auditOf(id); !reflect.DeepEqual(got, []string{"cancel:requested", "cancel:ok"}) {
		t.Fatalf("audit %v", got)
	}
	blocks, _ := q.ListBlocklist(ctx)
	stalled := 0
	for _, b := range blocks {
		if b.Reason == acquire.CauseStalled && b.ExpiresAt.Valid && b.Key == "btih:"+h40('b') {
			stalled++
		}
	}
	if stalled != 1 {
		t.Fatalf("blocklist %+v", blocks)
	}
}
