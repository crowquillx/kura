package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
	"github.com/crowquillx/kura/internal/worker"
)

// The tests in this file stage what a running Decypharr did, or would do,
// that the first fake did not: an entry another manager holds, an outage,
// a refusal, a failed entry, a restart, files that stop resolving, and a
// removal after a cancel.

var ep3 = []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 3}}

// grab3 grabs episode 3 with the given candidates.
func (r *acqRig) grab3(cands ...acquire.Candidate) int64 {
	r.t.Helper()
	id, err := r.engine().Grab(r.ctx, acquire.GrabInput{AID: testfakes.AIDShiro, ProfileID: r.profile, Claims: ep3, Cause: "test", Candidates: cands})
	r.must(err)
	return id
}

func torrentCand(key, title string, c byte) acquire.Candidate {
	return acquire.Candidate{Key: key, Title: title, Protocol: "torrent", InfoHash: h40(c), Magnet: "magnet:?xt=urn:btih:" + h40(c), Coverage: ep3}
}

// runAdvance runs the advance job once, as the worker does, and returns
// its error.
func (r *acqRig) runAdvance(id int64) error {
	payload, _ := json.Marshal(advancePayload{AcquisitionID: id})
	_, err := r.a.Handlers()[KindAcquisitionAdvance](r.ctx, worker.Job{Payload: payload})
	return err
}

func (r *acqRig) acq(id int64) (state string, errors int64, lastError string) {
	r.t.Helper()
	a, err := r.a.Store.Q().GetAcquisition(r.ctx, id)
	r.must(err)
	return a.State, a.Errors, a.LastError
}

// TestHeldInAnotherCategory: Decypharr keeps one entry per info hash. When
// Sonarr (or a person) already added the release in its own category, an
// add by Kura changes nothing there; Kura reads that entry, finds its
// folder under the other category, imports the files, and never cancels,
// forgets or removes it.
func TestHeldInAnotherCategory(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.dec.AddAs(h40('a'), "sonarr")
	id := r.grab3(torrentCand("a", relSubs, 'a'))
	r.must(r.drive())
	a, err := r.a.Store.Q().GetAcquisition(ctx, id)
	r.must(err)
	if a.State != acquire.StAvailable || a.ImportStep != "settled" || a.Ownership != acquire.External || a.ContentPath != "/downloads/sonarr/"+strings.TrimSuffix(relSubs, ".mkv") {
		t.Fatalf("state %s step %s ownership %s content %q", a.State, a.ImportStep, a.Ownership, a.ContentPath)
	}
	if r.dec.Adds[h40('a')] != 0 {
		t.Fatalf("Kura added a release another manager holds: %d adds", r.dec.Adds[h40('a')])
	}
	if _, target := linkFor(r.links(), "E03"); target == "" {
		t.Fatalf("no link for episode 3: %v", r.links())
	}
	h := r.history(id)
	if !strings.Contains(strings.Join(h, " "), "submitted") {
		t.Fatalf("history %q", h)
	}
	res, err := r.a.RemoveAcquisition(ctx, id, acquire.RemoveOptions{Reason: "test"})
	r.must(err)
	if res.Content != acquire.ContentKept || r.dec.QueueLen() != 1 || len(r.dec.DebridRemoves) != 0 || r.dec.QueueDeletes != 0 {
		t.Fatalf("removal %+v: queue %d, provider removals %v, queue deletes %d", res, r.dec.QueueLen(), r.dec.DebridRemoves, r.dec.QueueDeletes)
	}
	if got := r.auditOf(id); len(got) != 0 {
		t.Fatalf("backend calls for another manager's entry: %v", got)
	}
	r.assertMountUntouched()
}

// TestOutageWaits: a backend that cannot answer while it holds the job
// leaves the acquisition waiting, with the reason shown, however long the
// outage lasts; it is not counted towards too_many_errors. When the
// backend is back, the acquisition goes on, and a transition starts the
// count again.
func TestOutageWaits(t *testing.T) {
	r := newAcqRig(t)
	r.a.SetAcquireHook(nil, func(s *acquire.Settings) { s.PollInterval, s.Polls, s.MaxErrors = time.Millisecond, 2, 3 })
	r.dec.HoldLinks = true
	id := r.grab3(torrentCand("a", relSubs, 'a'))
	r.must(r.drive())
	if st, _, _ := r.acq(id); st != acquire.StProcessing && st != acquire.StSubmitted {
		t.Fatalf("before the outage: %s", st)
	}
	r.dec.DownStatus = 503
	for i := 0; i < 10; i++ {
		if err := r.runAdvance(id); err == nil {
			t.Fatalf("run %d: no error during the outage", i)
		}
	}
	st, n, why := r.acq(id)
	if !acquire.InFlight(st) || n != 0 || !strings.Contains(why, "503") {
		t.Fatalf("during the outage: state %s, errors %d, reason %q", st, n, why)
	}
	r.dec.DownStatus = 0
	r.dec.ReleaseLinks()
	r.must(r.drive())
	if st, n, why := r.acq(id); st != acquire.StAvailable || n != 0 || why != "" {
		t.Fatalf("after the outage: state %s, errors %d, reason %q", st, n, why)
	}
}

// TestRefusedMovesOn: a release the provider keeps refusing
// (provider_error) is tried a few times, then kept off the plans while
// the next candidate is tried. Before, the refusals failed the whole
// acquisition after MaxErrors with candidates left.
func TestRefusedMovesOn(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.a.SetAcquireHook(nil, func(s *acquire.Settings) { s.PollInterval, s.Polls, s.MaxErrors = time.Millisecond, 2, 30 })
	// h40('7') is unknown to the provider: every add is a 502 provider_error.
	id := r.grab3(torrentCand("z", "refused by the provider", '7'), torrentCand("a", relSubs, 'a'))
	for i := 0; i < 2; i++ {
		if err := r.runAdvance(id); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	if st, n, _ := r.acq(id); st != acquire.StSearching || n != 2 {
		t.Fatalf("after two refusals: %s, errors %d", st, n)
	}
	r.must(r.runAdvance(id))
	r.must(r.drive())
	a, err := r.a.Store.Q().GetAcquisition(ctx, id)
	r.must(err)
	if a.State != acquire.StAvailable || a.InfoHash != h40('a') || a.Errors != 0 {
		t.Fatalf("state %s hash %s errors %d", a.State, a.InfoHash, a.Errors)
	}
	if r.dec.Adds[h40('7')] != 3 {
		t.Fatalf("refused release added %d times, want 3", r.dec.Adds[h40('7')])
	}
	blocked, err := r.a.Store.Q().ListBlocklist(ctx)
	r.must(err)
	found := false
	for _, b := range blocked {
		found = found || (strings.Contains(b.Key, h40('7')) && b.Reason == acquire.CauseRefusedByProvider)
	}
	if !found {
		t.Fatalf("the refused release is not kept off the plans: %+v", blocked)
	}
}

// TestFailedEntryIsForgotten: an entry Decypharr failed says why only in
// its REST listing; the reason reaches the acquisition. A later add of the
// same release would be answered "already there" and fail at once with
// the old error, so Kura forgets its own failed entry first, audited.
func TestFailedEntryIsForgotten(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	r.dec.TorrentFails(h40('a'), relSubs, "provider: torrent is dead")
	id := r.grab3(torrentCand("a", relSubs, 'a'))
	r.must(r.drive())
	st, _, why := r.acq(id)
	if st != acquire.StFailed || !strings.Contains(why, "torrent is dead") {
		t.Fatalf("state %s, reason %q", st, why)
	}
	// The provider has it again; a person retries.
	r.dec.Torrent(h40('a'), relSubs, true, testfakes.FakeFile{Name: relSubs, Size: 700 << 20})
	blocked, err := r.a.Store.Q().ListBlocklist(ctx)
	r.must(err)
	for _, b := range blocked {
		_, err := r.a.Store.Q().DeleteBlock(ctx, b.ID)
		r.must(err)
	}
	r.must(r.engine().Retry(ctx, id))
	r.must(r.drive())
	if st, _, why := r.acq(id); st != acquire.StAvailable {
		t.Fatalf("after the retry: %s %q", st, why)
	}
	if got := r.auditOf(id); !reflect.DeepEqual(got, []string{"forget:requested", "forget:ok"}) {
		t.Fatalf("audit %v", got)
	}
	if r.dec.Adds[h40('a')] != 2 || len(r.dec.DebridRemoves) != 0 {
		t.Fatalf("adds %d, provider removals %v", r.dec.Adds[h40('a')], r.dec.DebridRemoves)
	}
	r.assertMountUntouched()
}

// TestGoneNeedsConfirmation: Decypharr lists nothing for a moment after it
// starts. One such answer is not the end of the job: it is given up only
// when the backend has not listed it for the grace period.
func TestGoneNeedsConfirmation(t *testing.T) {
	r := newAcqRig(t)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	r.a.Store.Clock = func() time.Time { return now }
	r.dec.HoldLinks = true
	id := r.grab3(torrentCand("a", relSubs, 'a'))
	r.must(r.drive())
	r.dec.Starting = true
	r.must(r.drive())
	st, _, why := r.acq(id)
	if !acquire.InFlight(st) || !strings.Contains(why, "does not list the job") {
		t.Fatalf("after one empty answer: %s %q", st, why)
	}
	now = now.Add(5 * time.Minute)
	r.dec.Starting = false
	r.dec.ReleaseLinks()
	r.must(r.drive())
	if st, _, why := r.acq(id); st != acquire.StAvailable {
		t.Fatalf("after the restart: %s %q", st, why)
	}

	// A job that stays gone is given up after the grace period.
	r2 := newAcqRig(t)
	now2 := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	r2.a.Store.Clock = func() time.Time { return now2 }
	r2.dec.HoldLinks = true
	id2 := r2.grab3(torrentCand("a", relSubs, 'a'))
	r2.must(r2.drive())
	r2.dec.Starting = true
	r2.must(r2.drive())
	now2 = now2.Add(11 * time.Minute)
	r2.must(r2.drive())
	if h := strings.Join(r2.history(id2), " "); !strings.Contains(h, "job_gone") {
		t.Fatalf("history %q", h)
	}
}

// TestImportWaitsWithReason: files that resolved when the job completed
// and no longer do at the import keep the acquisition waiting with the
// reason shown, and after the resolve deadline it fails where a person can
// retry it.
func TestImportWaitsWithReason(t *testing.T) {
	r := newAcqRig(t)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	r.a.Store.Clock = func() time.Time { return now }
	r.hook = func(p string) error {
		if p == "before_import" {
			r.dec.Expire(h40('a'))
		}
		return nil
	}
	id := r.grab3(torrentCand("a", relSubs, 'a'))
	r.must(r.drive())
	st, _, why := r.acq(id)
	if st != acquire.StAvailable || !strings.Contains(why, "no longer resolve") {
		t.Fatalf("state %s, reason %q", st, why)
	}
	r.hook = nil
	now = now.Add(7 * time.Hour)
	r.must(r.drive())
	if st, _, why := r.acq(id); st != acquire.StFailed || !strings.Contains(why, acquire.CauseUnresolvable) {
		t.Fatalf("after the deadline: %s %q", st, why)
	}
}

// TestRemoveWithoutQueueEntry: Decypharr's queue route answers 500 for a
// hash with no queue entry, as after a cancel or a delete by hand. The
// removal then deletes the library entry by its hash.
func TestRemoveWithoutQueueEntry(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	id := r.grab3(torrentCand("a", relSubs, 'a'))
	r.must(r.drive())
	if st, _, _ := r.acq(id); st != acquire.StAvailable {
		t.Fatalf("state %s", st)
	}
	// Someone deletes the queue entry in Decypharr's interface, without
	// "remove from debrid".
	b, cfg, err := r.engine().Backend(ctx, 1)
	r.must(err)
	r.must(b.Cancel(ctx, acquire.JobID(h40('a'))))
	if r.dec.QueueLen() != 0 {
		t.Fatal("the queue entry is still there")
	}
	r.must(b.Remove(ctx, acquire.JobID(h40('a')), cfg.Category))
	if !reflect.DeepEqual(r.dec.DebridRemoves, []string{h40('a')}) {
		t.Fatalf("provider removals %v", r.dec.DebridRemoves)
	}
	// Nothing left: the answer says so.
	if err := b.Remove(ctx, acquire.JobID(h40('a')), cfg.Category); err == nil || !strings.Contains(err.Error(), "job not found") {
		t.Fatalf("second removal: %v", err)
	}
}

// TestRefusedUsenetMovesOn is TestRefusedMovesOn for usenet, where a
// candidate has no info hash that says it was selected before.
func TestRefusedUsenetMovesOn(t *testing.T) {
	r := newAcqRig(t)
	r.addUsenetBackend()
	const link = "http://indexer.invalid/unknown.nzb"
	id := r.grab3(acquire.Candidate{Key: "u", Title: relUsenet, Protocol: "usenet", DownloadURL: link, Coverage: ep3}, torrentCand("a", relSubs, 'a'))
	for i := 1; i <= 2; i++ {
		if err := r.runAdvance(id); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("run %d: %v", i, err)
		}
		if st, n, _ := r.acq(id); st != acquire.StSearching || n != int64(i) {
			t.Fatalf("after run %d: %s, errors %d", i, st, n)
		}
	}
	r.must(r.runAdvance(id))
	r.must(r.drive())
	if a, err := r.a.Store.Q().GetAcquisition(r.ctx, id); err != nil || a.State != acquire.StAvailable || a.InfoHash != h40('a') {
		t.Fatalf("state %s hash %s: %v", a.State, a.InfoHash, err)
	}
	if r.dec.Adds[link] != 3 {
		t.Fatalf("refused release added %d times, want 3", r.dec.Adds[link])
	}
}

// uncachedRig adds a second Decypharr marked uncached that knows the
// releases of episode 3, and sets the profile's uncached policy.
func (r *acqRig) uncachedRig(policy string) *testfakes.Decypharr {
	r.t.Helper()
	second := testfakes.NewDecypharr(acqToken, r.mem, "/downloads-uncached", "/mnt/debrid")
	second.DownloadUncached = true
	r.t.Cleanup(second.Close)
	for _, c := range "123" {
		r.dec.Torrent(h40(byte(c)), string(c), false, testfakes.FakeFile{Name: string(c) + ".mkv", Size: 700 << 20})
		second.Torrent(h40(byte(c)), string(c), false, testfakes.FakeFile{Name: string(c) + ".mkv", Size: 700 << 20})
	}
	q, now := r.a.Store.Q(), r.a.Store.Now()
	_, err := q.InsertBackend(r.ctx, db.InsertBackendParams{Name: "decypharr-uncached", Kind: acquire.KindDecypharrTorrent, BaseUrl: second.Server.URL, Secret: acqToken,
		Category: "kura", DownloadDir: "/downloads-uncached", Enabled: 1, Uncached: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	p := quality.Default()
	p.Uncached = policy
	doc, _ := json.Marshal(p)
	_, err = q.UpdateQualityProfile(r.ctx, db.UpdateQualityProfileParams{Name: "default", SchemaVersion: quality.SchemaVersion, Document: string(doc), UpdatedAt: now, ID: r.profile})
	r.must(err)
	return second
}

// TestUncachedFallbackIsRepeated: an uncached backend that is busy when the
// fallback reaches it is asked again for the same release.
func TestUncachedFallbackIsRepeated(t *testing.T) {
	r := newAcqRig(t)
	second := r.uncachedRig(quality.UncachedFallback)
	second.AddStatus = 503
	id := r.grab3(torrentCand("x", "x", '1'), torrentCand("y", "y", '2'))
	for i := 0; i < 2; i++ {
		if err := r.runAdvance(id); err == nil {
			t.Fatalf("run %d: no error while the backend is busy", i)
		}
		if st, _, _ := r.acq(id); st != acquire.StNotCached {
			t.Fatalf("run %d: %s", i, st)
		}
	}
	second.AddStatus = 0
	r.must(r.runAdvance(id))
	a, err := r.a.Store.Q().GetAcquisition(r.ctx, id)
	r.must(err)
	if a.State != acquire.StProcessing || a.InfoHash != h40('1') || a.Title != "x" || a.CandidateIndex != 0 || second.Adds[h40('1')] != 1 {
		t.Fatalf("state %s hash %s title %q index %d adds %v", a.State, a.InfoHash, a.Title, a.CandidateIndex, second.Adds)
	}
}

// TestUncachedFallbackSkipsBlocklisted: the fallback downloads the best
// release that missed the cache, not one that was left for another reason.
func TestUncachedFallbackSkipsBlocklisted(t *testing.T) {
	r := newAcqRig(t)
	second := r.uncachedRig(quality.UncachedFallback)
	_, err := r.a.Store.Q().InsertBlock(r.ctx, db.InsertBlockParams{Key: "btih:" + h40('1'), Title: "x", Reason: "manual", CreatedAt: r.a.Store.Now()})
	r.must(err)
	id := r.grab3(torrentCand("x", "x", '1'), torrentCand("y", "y", '2'), torrentCand("z", "z", '3'))
	r.must(r.drive())
	a, err := r.a.Store.Q().GetAcquisition(r.ctx, id)
	r.must(err)
	if a.State != acquire.StProcessing || a.InfoHash != h40('2') || a.CandidateIndex != 1 || second.Adds[h40('1')] != 0 {
		t.Fatalf("state %s hash %s index %d adds %v", a.State, a.InfoHash, a.CandidateIndex, second.Adds)
	}
}

// TestAuthFailureBeforeSubmission: a backend that refuses the credential at
// the first submission has no job and is not recorded; the acquisition
// still resumes when the credential is right.
func TestAuthFailureBeforeSubmission(t *testing.T) {
	for _, c := range []struct {
		resume, hash string
		backend      int // which backend's token is wrong
	}{
		{acquire.StSearching, h40('a'), 0},
		{acquire.StNotCached, h40('1'), 1},
	} {
		t.Run(c.resume, func(t *testing.T) {
			r := newAcqRig(t)
			fakes := []*testfakes.Decypharr{r.dec, r.uncachedRig(quality.UncachedFallback)}
			cands := []acquire.Candidate{torrentCand("a", relSubs, 'a')}
			if c.resume == acquire.StNotCached {
				cands = []acquire.Candidate{torrentCand("x", "x", '1'), torrentCand("y", "y", '2')}
			}
			fakes[c.backend].Token = "another-token"
			id := r.grab3(cands...)
			r.must(r.drive())
			a, err := r.a.Store.Q().GetAcquisition(r.ctx, id)
			r.must(err)
			if a.State != acquire.StAuthFailure || a.ResumeState != c.resume || a.BackendID.Valid {
				t.Fatalf("state %s resume %q backend %v", a.State, a.ResumeState, a.BackendID)
			}
			if rep, err := r.engine().Reconcile(r.ctx); err != nil || rep.AuthRestored != 0 {
				t.Fatalf("reconcile with the bad token: %+v %v", rep, err)
			}
			fakes[c.backend].Token = acqToken
			if rep, err := r.engine().Reconcile(r.ctx); err != nil || rep.AuthRestored != 1 {
				t.Fatalf("reconcile with the good token: %+v %v", rep, err)
			}
			r.must(r.drive())
			if a, err = r.a.Store.Q().GetAcquisition(r.ctx, id); err != nil || a.InfoHash != c.hash || fakes[c.backend].Adds[c.hash] != 1 {
				t.Fatalf("after the return: %s hash %s adds %v: %v", a.State, a.InfoHash, fakes[c.backend].Adds, err)
			}
		})
	}
}
