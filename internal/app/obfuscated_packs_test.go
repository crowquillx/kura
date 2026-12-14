package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// Usenet grabs fetch their NZB, upload it, and pass over obfuscated packs
// (ADR 0028). Everything here runs against the Prowlarr and Decypharr
// fakes; nothing was tried against a live indexer or a live Decypharr.

// nzbRig is an acquisition rig with a usenet backend, whose log is kept so
// that a test can look for the indexer key in it.
type nzbRig struct {
	*acqRig
	log *bytes.Buffer
}

func newNZBRig(t *testing.T) *nzbRig {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	r := &nzbRig{acqRig: newAcqRig(t), log: &buf}
	now := r.a.Store.Now()
	_, err := r.a.Store.Q().InsertBackend(r.ctx, db.InsertBackendParams{Name: "decypharr-usenet", Kind: acquire.KindDecypharrUsenet, BaseUrl: r.dec.Server.URL,
		Secret: acqToken, Category: "kura", DownloadDir: "/downloads", Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	return r
}

var nzbEp3 = []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 3}}

// candidate lists a usenet release at the Prowlarr fake (indexer row 1,
// upstream 2) and tells both fakes what it holds. serve false leaves its
// download link answering 404. fail makes the backend's job fail.
func (r *nzbRig) candidate(key string, nyaa int, title string, serve, fail bool, files ...testfakes.FakeFile) acquire.Candidate {
	r.t.Helper()
	var size int64
	var fake []testfakes.FakeFile
	for _, f := range files {
		size += f.Size
		if strings.HasSuffix(f.Name, ".mkv") {
			fake = append(fake, f)
		}
	}
	item := testfakes.Item{Title: title, Size: size, IndexerID: 2, Indexer: "Usenet", NyaaID: nyaa, Usenet: true, Published: at}
	link := r.prow.DownloadURL(item)
	if serve {
		doc := testfakes.NZBDoc(title, files...)
		r.prow.ServeNZB(item, doc)
		sum := sha256.Sum256(doc)
		r.dec.FileKeys[hex.EncodeToString(sum[:])] = link
	}
	r.dec.NZB(link, title, fail, fake...)
	return acquire.Candidate{Key: key, Title: title, Protocol: "usenet", DownloadURL: link, Indexer: "Usenet", IndexerID: "1:2", Size: size,
		Coverage: nzbEp3, Confidence: 0.8}
}

func (r *nzbRig) setPolicy(v string) {
	r.t.Helper()
	raw, _ := json.Marshal(v)
	invalid, err := r.a.SetSettings(r.ctx, map[string]json.RawMessage{SettingObfuscatedPacks: raw})
	if err != nil || len(invalid) != 0 {
		r.t.Fatal(invalid, err)
	}
}

func (r *nzbRig) grab(action string, cands ...acquire.Candidate) int64 {
	r.t.Helper()
	id, err := r.engine().Grab(r.ctx, acquire.GrabInput{AID: testfakes.AIDShiro, ProfileID: r.profile, Claims: nzbEp3, Action: action, Cause: "test", Candidates: cands})
	r.must(err)
	r.must(r.drive())
	return id
}

func (r *nzbRig) acquisition(id int64) db.Acquisition {
	r.t.Helper()
	a, err := r.a.Store.Q().GetAcquisition(r.ctx, id)
	r.must(err)
	return a
}

// outcomes returns the outcome state of each candidate, "" for none.
func outcomes(t *testing.T, a db.Acquisition) []acquire.Outcome {
	t.Helper()
	var list []struct {
		Outcome *acquire.Outcome `json:"outcome"`
	}
	if err := json.Unmarshal([]byte(a.Candidates), &list); err != nil {
		t.Fatal(err)
	}
	out := make([]acquire.Outcome, len(list))
	for i, c := range list {
		if c.Outcome != nil {
			out[i] = *c.Outcome
		}
	}
	return out
}

// assertNoLink fails when the indexer key, or a download link, is in an
// event, the log or an acquisition's stored NZB file list.
func (r *nzbRig) assertNoLink() {
	r.t.Helper()
	events, err := r.a.Store.Q().ListEventsAfter(r.ctx, db.ListEventsAfterParams{ID: 0, Limit: 100000})
	r.must(err)
	for _, ev := range events {
		if strings.Contains(ev.Payload, acqKey) || strings.Contains(ev.Payload, "apikey") || strings.Contains(ev.Payload, "/download") {
			r.t.Errorf("event %s holds the link: %s", ev.Kind, ev.Payload)
		}
	}
	if s := r.log.String(); strings.Contains(s, acqKey) || strings.Contains(s, "apikey") {
		r.t.Errorf("the log holds the indexer key:\n%s", s)
	}
	for _, a := range r.acquisitions() {
		if strings.Contains(a.NzbFiles, acqKey) || strings.Contains(a.NzbFiles, "apikey") || strings.Contains(a.LastError, acqKey) {
			r.t.Errorf("acquisition %d holds the link: %s %s", a.ID, a.NzbFiles, a.LastError)
		}
	}
}

func historyHas(h []string, want string) bool {
	return strings.Contains(strings.Join(h, " "), want)
}

// TestUsenetGrabUploadsTheNZB: the NZB is fetched through the indexer's
// client, counted once against the hourly cap, uploaded with addfile, and
// its file list is stored in the order the NZB lists the files.
func TestUsenetGrabUploadsTheNZB(t *testing.T) {
	r := newNZBRig(t)
	files := []testfakes.FakeFile{
		{Name: relUsenet + ".par2", Size: 1000},
		{Name: relUsenet + ".mkv", Size: 800 << 20},
		{Size: 10}, // a subject that quotes no name
		{Name: relUsenet + ".nfo", Size: 200},
	}
	c := r.candidate("u", 107, relUsenet, true, false, files...)
	id := r.grab("grab", c)
	a := r.acquisition(id)
	if a.State != acquire.StAvailable || a.JobID == "" {
		t.Fatalf("state %s job %q (%s)", a.State, a.JobID, a.LastError)
	}
	if r.dec.Uploads["nzb"] != 1 || r.dec.Adds[c.DownloadURL] != 1 || r.prow.Downloads() != 1 {
		t.Fatalf("uploads %v, adds %d, downloads %d", r.dec.Uploads, r.dec.Adds[c.DownloadURL], r.prow.Downloads())
	}
	if n := r.a.IndexerRequests(1); n != 1 {
		t.Fatalf("the fetch counted %d requests against the hourly cap", n)
	}
	var stored []acquire.NZBFile
	r.must(json.Unmarshal([]byte(a.NzbFiles), &stored))
	want := []acquire.NZBFile{{Name: relUsenet + ".par2", Size: 1000, Index: 0}, {Name: relUsenet + ".mkv", Size: 800 << 20, Index: 1}, {Name: relUsenet + ".nfo", Size: 200, Index: 3}}
	if len(stored) != len(want) {
		t.Fatalf("nzb_files %s", a.NzbFiles)
	}
	for i := range want {
		if stored[i] != want[i] {
			t.Fatalf("nzb_files %s", a.NzbFiles)
		}
	}
	if a.NzbObfuscated != 0 || a.LastResort != 0 {
		t.Fatalf("obfuscated %d last resort %d", a.NzbObfuscated, a.LastResort)
	}
	rows, err := r.a.Store.Q().ListAcquisitionHistory(r.ctx, id)
	r.must(err)
	uploaded := false
	for _, h := range rows {
		uploaded = uploaded || (h.ToState == acquire.StSubmitted && strings.Contains(h.Detail, `"nzb_uploaded":true`))
	}
	if !uploaded {
		t.Fatalf("history %v does not say the NZB was uploaded", r.history(id))
	}
	r.assertNoLink()
	r.assertMountUntouched()
}

// TestUsenetFetchFailureFallsBack: when the indexer does not hand the NZB
// over, the backend gets the link, as before, and the grab goes on.
func TestUsenetFetchFailureFallsBack(t *testing.T) {
	r := newNZBRig(t)
	c := r.candidate("u", 107, relUsenet, false, false, testfakes.FakeFile{Name: relUsenet + ".mkv", Size: 800 << 20})
	id := r.grab("grab", c)
	a := r.acquisition(id)
	if a.State != acquire.StAvailable {
		t.Fatalf("state %s (%s)", a.State, a.LastError)
	}
	if r.dec.Uploads["nzb"] != 0 || r.dec.Adds[c.DownloadURL] != 1 || r.prow.Downloads() != 1 {
		t.Fatalf("uploads %v, adds %d, downloads %d", r.dec.Uploads, r.dec.Adds[c.DownloadURL], r.prow.Downloads())
	}
	if a.NzbFiles != "[]" {
		t.Fatalf("nzb_files %s", a.NzbFiles)
	}
	events, err := r.a.Store.Q().ListEventsAfter(r.ctx, db.ListEventsAfterParams{ID: 0, Limit: 100000})
	r.must(err)
	found := false
	for _, ev := range events {
		found = found || (ev.Kind == "acquisition.nzb_fetch_failed" && strings.Contains(ev.Payload, `"code":"bad_response"`))
	}
	if !found {
		t.Fatal("no acquisition.nzb_fetch_failed event")
	}
	// The warning is logged, so the log is read by assertNoLink.
	if !strings.Contains(r.log.String(), "NZB fetch failed") {
		t.Fatal("the failed fetch is not in the log")
	}
	r.assertNoLink()
}

func scrambled(n int) []testfakes.FakeFile {
	out := []testfakes.FakeFile{}
	for i := 0; i < n; i++ {
		out = append(out, testfakes.FakeFile{Name: strings.Repeat(string(rune('a'+i)), 8) + "5f4dcc3b5aa765d61d8327de.mkv", Size: 300 << 20})
	}
	return append(out, testfakes.FakeFile{Name: "5f4dcc3b5aa765d61d8327deb882cf99.par2", Size: 1000})
}

const (
	relPack  = "Kura.no.Shiro.S01.1080p.WEB-DL.AAC2.0.H.264-OBFS"
	relNamed = "Kura.no.Shiro.S01E03.1080p.WEB-DL.AAC2.0.H.264-NAMED"
)

// TestObfuscatedPacks: search.obfuscated_packs and a person's grab.
func TestObfuscatedPacks(t *testing.T) {
	cases := []struct {
		name   string
		policy string
		action string
		// other: a second candidate after the pack. "" none, "ok" one the
		// backend completes, "fail" one whose job fails at the backend.
		other string
		// single: the pack has one scrambled video file only.
		single bool
		// want: the candidate submitted last (0 the pack, 1 the other, -1
		// none), the history entry that must be there, the pack's outcome
		// state, last_resort, nzb_obfuscated.
		want, lastResort, obfuscated int
		history                      string
		packOutcome                  string
	}{
		{name: "avoid passes it over", policy: "avoid", other: "ok", want: 1, obfuscated: 0, history: "searching>submitted:accepted", packOutcome: acquire.OutcomeObfuscated},
		{name: "avoid, nothing else: last resort", policy: "avoid", want: 0, lastResort: 1, obfuscated: 1, history: "searching>submitted:obfuscated_last_resort", packOutcome: acquire.OutcomeSubmitted},
		{name: "avoid, the other fails: last resort", policy: "avoid", other: "fail", want: 0, lastResort: 1, obfuscated: 1, history: ">searching:obfuscated_last_resort", packOutcome: acquire.OutcomeSubmitted},
		{name: "allow", policy: "allow", other: "ok", want: 0, obfuscated: 1, history: "searching>submitted:accepted", packOutcome: acquire.OutcomeSubmitted},
		{name: "reject passes it over", policy: "reject", other: "ok", want: 1, history: "searching>submitted:accepted", packOutcome: acquire.OutcomeObfuscated},
		{name: "reject, nothing else: failed", policy: "reject", want: -1, history: "searching>failed:obfuscated_pack", packOutcome: acquire.OutcomeObfuscated},
		{name: "a person's grab is allow", policy: "reject", action: "manual", other: "ok", want: 0, obfuscated: 1, history: "searching>submitted:accepted", packOutcome: acquire.OutcomeSubmitted},
		{name: "one scrambled file is not a pack", policy: "reject", single: true, want: 0, history: "searching>submitted:accepted", packOutcome: acquire.OutcomeSubmitted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newNZBRig(t)
			r.setPolicy(c.policy)
			files := scrambled(3)
			if c.single {
				files = scrambled(1)
			}
			cands := []acquire.Candidate{r.candidate("pack", 201, relPack, true, false, files...)}
			if c.other != "" {
				cands = append(cands, r.candidate("named", 202, relNamed, true, c.other == "fail", testfakes.FakeFile{Name: relNamed + ".mkv", Size: 800 << 20}))
			}
			action := c.action
			if action == "" {
				action = "grab"
			}
			id := r.grab(action, cands...)
			a := r.acquisition(id)
			h := r.history(id)
			if !historyHas(h, c.history) {
				t.Fatalf("history %v lacks %s", h, c.history)
			}
			packAdds := r.dec.Adds[cands[0].DownloadURL]
			switch c.want {
			case -1:
				if a.State != acquire.StFailed || packAdds != 0 {
					t.Fatalf("state %s, pack adds %d", a.State, packAdds)
				}
			case 0:
				if packAdds != 1 || a.CandidateIndex != 0 || a.JobID == "" {
					t.Fatalf("pack adds %d, index %d, job %q, history %v", packAdds, a.CandidateIndex, a.JobID, h)
				}
			case 1:
				if packAdds != 0 || a.CandidateIndex != 1 || r.dec.Adds[cands[1].DownloadURL] != 1 {
					t.Fatalf("pack adds %d, index %d, other adds %d", packAdds, a.CandidateIndex, r.dec.Adds[cands[1].DownloadURL])
				}
			}
			if int(a.LastResort) != c.lastResort || int(a.NzbObfuscated) != c.obfuscated {
				t.Fatalf("last_resort %d nzb_obfuscated %d", a.LastResort, a.NzbObfuscated)
			}
			out := outcomes(t, a)
			if out[0].State != c.packOutcome {
				t.Fatalf("the pack's outcome %+v", out[0])
			}
			if c.lastResort == 1 && !strings.Contains(out[0].Reason, "last resort") {
				t.Fatalf("the outcome does not say it was a last resort: %+v", out[0])
			}
			if c.packOutcome == acquire.OutcomeObfuscated && !strings.Contains(out[0].Reason, "3 of its 3 video files have scrambled names") {
				t.Fatalf("the outcome's reason: %+v", out[0])
			}
			if c.want == 0 && !c.single {
				var stored []acquire.NZBFile
				r.must(json.Unmarshal([]byte(a.NzbFiles), &stored))
				if len(stored) != 4 || stored[0].Name != files[0].Name || stored[2].Index != 2 {
					t.Fatalf("nzb_files %s", a.NzbFiles)
				}
			}
			r.assertNoLink()
		})
	}
}

// TestRetryClearsLastResort: a retry starts the candidates again, the last
// resort included.
func TestRetryClearsLastResort(t *testing.T) {
	r := newNZBRig(t)
	pack := r.candidate("pack", 201, relPack, true, true, scrambled(3)...)
	id := r.grab("grab", pack)
	a := r.acquisition(id)
	if a.State != acquire.StFailed || a.LastResort != 1 {
		t.Fatalf("state %s last_resort %d history %v", a.State, a.LastResort, r.history(id))
	}
	r.must(r.engine().Retry(r.ctx, id))
	if a := r.acquisition(id); a.LastResort != 0 || a.CandidateIndex != 0 {
		t.Fatalf("after retry: last_resort %d index %d", a.LastResort, a.CandidateIndex)
	}
}
