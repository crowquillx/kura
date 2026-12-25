package anizip

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/testfakes"
)

type memState struct {
	mu    sync.Mutex
	value []byte
	saves int
	fail  error
}

func (s *memState) LoadFilesState(context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value, nil
}

func (s *memState) SaveFilesState(_ context.Context, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return s.fail
	}
	s.value, s.saves = v, s.saves+1
	return nil
}

func filesSetup(t *testing.T, budget int) (*testfakes.AniZipFiles, *Files, *testfakes.FakeClock, *memState) {
	t.Helper()
	fake := testfakes.NewAniZipFiles()
	t.Cleanup(fake.Close)
	st := &memState{}
	ck := testfakes.NewFakeClock()
	c := NewFiles(FilesConfig{BaseURL: fake.URL + "/", AllowPrivate: true, Version: "1.2.3", DailyBudget: budget}, st)
	c.HTTP.Now, c.HTTP.Sleep = ck.Now, ck.Sleep
	return fake, c, ck, st
}

const sampleED2K = "000000000000000000000000000A0003"

func TestParseFile(t *testing.T) {
	rec, err := ParseFile([]byte(testfakes.AniZipFileSample))
	if err != nil {
		t.Fatal(err)
	}
	want := FileRecord{ID: 9900003, AnimeID: 800001, EpisodeID: 8100003, FileSize: 734003200, ED2K: sampleED2K, CRC32: "ABCD1234", Version: 1, Type: "VIDEO",
		GroupID: 7001, GroupName: "Fake Subs & Friends", GroupTag: "FakeSubs"}
	if rec.ID != want.ID || rec.AnimeID != want.AnimeID || rec.EpisodeID != want.EpisodeID || rec.FileSize != want.FileSize || rec.ED2K != want.ED2K ||
		rec.CRC32 != want.CRC32 || rec.Version != want.Version || rec.Type != want.Type || rec.GroupID != want.GroupID || rec.GroupName != want.GroupName ||
		rec.GroupTag != want.GroupTag || len(rec.Relations) != 0 {
		t.Errorf("record %+v", rec)
	}
	// Relations: the names the Shoko plugin reads, tolerant of what is
	// missing; an entry without an episode ID is dropped.
	rec, err = ParseFile([]byte(`{"id":"7","animeId":3,"episodeId":30,"fileSize":"1000","ed2k":"` + strings.ToLower(sampleED2K) + `","group":null,"relations":[
		{"animeId":3,"episodeId":31,"startPercentage":0,"endPercentage":100},
		{"episodeId":32,"startPercentage":0,"endPercentage":49.6},
		{"anime_id":4,"episode_id":33},
		{"animeId":3}, "junk", {"episodeId":34,"startPercentage":80,"endPercentage":20}]}`))
	if err != nil {
		t.Fatal(err)
	}
	wantRel := []FileRelation{{3, 31, 0, 100}, {0, 32, 0, 50}, {4, 33, 0, 100}, {0, 34, 0, 100}}
	if rec.ID != 7 || rec.FileSize != 1000 || rec.ED2K != sampleED2K || len(rec.Relations) != len(wantRel) {
		t.Fatalf("record %+v", rec)
	}
	for i, r := range rec.Relations {
		if r != wantRel[i] {
			t.Errorf("relation %d: %+v, want %+v", i, r, wantRel[i])
		}
	}
	for _, bad := range []string{``, `[]`, `"x"`, `{}`, `{"id":0}`, `{"id":"abc"}`} {
		if _, err := ParseFile([]byte(bad)); err == nil {
			t.Errorf("%q was read as a file record", bad)
		}
	}
}

func FuzzParseFile(f *testing.F) {
	f.Add([]byte(testfakes.AniZipFileSample))
	f.Add([]byte(`{"id":1,"relations":[{"episodeId":"x","startPercentage":null}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if rec, err := ParseFile(b); err == nil && rec.ID <= 0 {
			t.Fatalf("a record without a file ID: %+v", rec)
		}
	})
}

func TestFilesByED2K(t *testing.T) {
	fake, c, _, st := filesSetup(t, 0)
	ctx := context.Background()
	fake.Add(sampleED2K, testfakes.AniZipFileSample)
	rec, err := c.ByED2K(ctx, strings.ToLower(sampleED2K))
	if err != nil || rec.ID != 9900003 || rec.FileSize != 734003200 {
		t.Fatalf("record %+v, %v", rec, err)
	}
	if ua := fake.LastUserAgent(); ua != "Kura/1.2.3 (anime library manager; file record lookup)" || fake.Accepts[0] != "application/json" {
		t.Errorf("User-Agent %q, Accept %q", ua, fake.Accepts[0])
	}
	if _, err := c.ByED2K(ctx, strings.Repeat("F", 32)); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("unknown hash: %v", err)
	}
	for _, bad := range []string{"", "xyz", strings.Repeat("G", 32), sampleED2K + "0", "../" + sampleED2K[3:]} {
		if _, err := c.ByED2K(ctx, bad); err == nil {
			t.Errorf("%q was sent", bad)
		}
	}
	if fake.Total() != 2 {
		t.Errorf("%d requests", fake.Total())
	}
	status, err := c.Status(ctx)
	if err != nil || status.UsedToday != 2 || status.DailyBudget != DefaultFilesDailyBudget || status.BackoffUntil != nil || status.MinIntervalSecs != 1 {
		t.Errorf("status %+v, %v", status, err)
	}
	// A 200 that is no record.
	fake.Add(strings.Repeat("A", 32), `{"message":"hello"}`)
	if _, err := c.ByED2K(ctx, strings.Repeat("A", 32)); !errors.Is(err, ErrFileReply) {
		t.Errorf("unreadable record: %v", err)
	}
	// A state that cannot be stored refuses the request.
	st.fail = errors.New("disk full")
	if _, err := c.ByED2K(ctx, sampleED2K); err == nil || fake.Total() != 3 {
		t.Errorf("a request was sent without its state stored: %v (%d requests)", err, fake.Total())
	}
	// Disabled without a base URL.
	off := NewFiles(FilesConfig{}, &memState{})
	if _, err := off.ByED2K(ctx, sampleED2K); !errors.Is(err, ErrDisabled) || off.Enabled() {
		t.Errorf("disabled client: %v", err)
	}
}

func TestFilesSpacingAndBudget(t *testing.T) {
	fake, c, ck, _ := filesSetup(t, 3)
	ctx := context.Background()
	fake.Add(sampleED2K, testfakes.AniZipFileSample)
	for i := 0; i < 3; i++ {
		if _, err := c.ByED2K(ctx, sampleED2K); err != nil {
			t.Fatal(err)
		}
	}
	// One second between requests: the second and the third waited.
	if len(ck.Sleeps) != 2 || ck.Sleeps[0] != FilesInterval || ck.Sleeps[1] != FilesInterval {
		t.Errorf("waits %v", ck.Sleeps)
	}
	if _, err := c.ByED2K(ctx, sampleED2K); !errors.Is(err, ErrFilesBudget) || fake.Total() != 3 {
		t.Fatalf("over the budget: %v (%d requests)", err, fake.Total())
	}
	ck.Advance(14 * time.Hour) // the next UTC day
	if _, err := c.ByED2K(ctx, sampleED2K); err != nil || fake.Total() != 4 {
		t.Fatalf("next day: %v (%d requests)", err, fake.Total())
	}
}

func TestFilesBackoff(t *testing.T) {
	fake, c, ck, st := filesSetup(t, 0)
	ctx := context.Background()
	fake.Add(sampleED2K, testfakes.AniZipFileSample)
	var be *FilesBackoffError
	until := func() time.Duration {
		t.Helper()
		s, err := c.Status(ctx)
		if err != nil || s.BackoffUntil == nil {
			t.Fatalf("no back-off in the status: %+v, %v", s, err)
		}
		return s.BackoffUntil.Sub(ck.Now())
	}
	// 429 with Retry-After in seconds.
	fake.Set(http.StatusTooManyRequests, "600")
	if _, err := c.ByED2K(ctx, sampleED2K); !errors.As(err, &be) || be.Reason != "HTTP 429" || until() != 10*time.Minute {
		t.Fatalf("429: %v", err)
	}
	// Nothing is sent while it lasts, and nothing was retried.
	fake.Set(0, "")
	if _, err := c.ByED2K(ctx, sampleED2K); !errors.As(err, &be) || fake.Total() != 1 {
		t.Fatalf("during the back-off: %v (%d requests)", err, fake.Total())
	}
	// A second client over the same state (a restart) keeps it.
	again := NewFiles(FilesConfig{BaseURL: fake.URL, AllowPrivate: true}, st)
	again.HTTP.Now, again.HTTP.Sleep = ck.Now, ck.Sleep
	if _, err := again.ByED2K(ctx, sampleED2K); !errors.As(err, &be) || fake.Total() != 1 {
		t.Fatalf("after a restart: %v (%d requests)", err, fake.Total())
	}
	// 5xx without Retry-After: fifteen minutes, doubling with each failure
	// in a row (this is the second).
	ck.Advance(11 * time.Minute)
	fake.Set(http.StatusBadGateway, "")
	if _, err := c.ByED2K(ctx, sampleED2K); !errors.As(err, &be) || until() != 30*time.Minute {
		t.Fatalf("502: %v, back-off %v", err, until())
	}
	// A Retry-After far in the future is capped, a tiny one raised.
	ck.Advance(31 * time.Minute)
	fake.Set(http.StatusServiceUnavailable, "999999999")
	if _, err := c.ByED2K(ctx, sampleED2K); !errors.As(err, &be) || until() != 24*time.Hour {
		t.Fatalf("503 with a huge Retry-After: back-off %v", until())
	}
	ck.Advance(25 * time.Hour)
	fake.Set(http.StatusTooManyRequests, "0")
	if _, err := c.ByED2K(ctx, sampleED2K); !errors.As(err, &be) || until() != time.Minute {
		t.Fatalf("429 with Retry-After 0: back-off %v", until())
	}
	// A refusal is a reason to stop as well: the API may have closed.
	ck.Advance(2 * time.Minute)
	fake.Set(http.StatusForbidden, "")
	if _, err := c.ByED2K(ctx, sampleED2K); !errors.As(err, &be) || be.Reason != "HTTP 403" {
		t.Fatalf("403: %v", err)
	}
	// A success ends the doubling.
	ck.Advance(25 * time.Hour)
	fake.Set(0, "")
	if _, err := c.ByED2K(ctx, sampleED2K); err != nil {
		t.Fatal(err)
	}
	fake.Set(http.StatusInternalServerError, "")
	if _, err := c.ByED2K(ctx, sampleED2K); !errors.As(err, &be) || until() != 15*time.Minute {
		t.Fatalf("500 after a success: back-off %v", until())
	}
}

func TestFilesBodyCapAndUnreachable(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":1,"notes":"` + strings.Repeat("x", MaxFilesBody) + `"}`))
	}))
	defer big.Close()
	ck := testfakes.NewFakeClock()
	c := NewFiles(FilesConfig{BaseURL: big.URL, AllowPrivate: true}, &memState{})
	c.HTTP.Now, c.HTTP.Sleep = ck.Now, ck.Sleep
	var be *FilesBackoffError
	if _, err := c.ByED2K(context.Background(), sampleED2K); !errors.As(err, &be) {
		t.Errorf("a reply over the cap: %v", err)
	}
	// The address guard applies: a loopback host is refused without
	// AllowPrivate, and that is not a reason to back off.
	guarded := NewFiles(FilesConfig{BaseURL: big.URL}, &memState{})
	if _, err := guarded.ByED2K(context.Background(), sampleED2K); err == nil || errors.As(err, &be) {
		t.Errorf("loopback without AllowPrivate: %v", err)
	}
	down := httptest.NewServer(http.NotFoundHandler())
	url := down.URL
	down.Close()
	c = NewFiles(FilesConfig{BaseURL: url, AllowPrivate: true}, &memState{})
	c.HTTP.Now, c.HTTP.Sleep = ck.Now, ck.Sleep
	if _, err := c.ByED2K(context.Background(), sampleED2K); !errors.As(err, &be) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("unreachable: %v", err)
	}
}

// TestFilesCutOffReply: a 200 whose body breaks off is a failed request, not
// an answer about the file.
func TestFilesCutOffReply(t *testing.T) {
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte(`{"id":1,`))
	}))
	defer cut.Close()
	ck := testfakes.NewFakeClock()
	c := NewFiles(FilesConfig{BaseURL: cut.URL, AllowPrivate: true}, &memState{})
	c.HTTP.Now, c.HTTP.Sleep = ck.Now, ck.Sleep
	var be *FilesBackoffError
	if _, err := c.ByED2K(context.Background(), sampleED2K); !errors.As(err, &be) || be.Reason != "an incomplete answer" {
		t.Fatalf("a reply that broke off: %v", err)
	}
}
