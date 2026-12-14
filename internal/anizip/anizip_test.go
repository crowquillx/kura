package anizip

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/testfakes"
)

type memCache struct {
	mu sync.Mutex
	m  map[int]Entry
}

func (c *memCache) Get(_ context.Context, aid int) (Entry, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[aid]
	return e, ok, nil
}

func (c *memCache) Put(_ context.Context, e Entry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[e.AID] = e
	return nil
}

type clock struct {
	mu    sync.Mutex
	now   time.Time
	slept []time.Duration
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	c.slept = append(c.slept, d)
	return nil
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func setup(t *testing.T) (*testfakes.AniZip, *Client, *clock) {
	t.Helper()
	fake := testfakes.NewAniZip()
	t.Cleanup(fake.Close)
	ck := &clock{now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	c := New(Config{BaseURL: fake.URL + "/", AllowPrivate: true}, &memCache{m: map[int]Entry{}})
	c.HTTP.Now, c.HTTP.Sleep = ck.Now, ck.Sleep
	return fake, c, ck
}

func TestParse(t *testing.T) {
	body := `{
	  "titles": {"en": "Naruto", "x-jat": "Naruto", "ja": null, "zh": 5},
	  "episodes": {
	    "1":  {"anidbEid": 2636, "title": {"en": "Enter: Naruto Uzumaki!", "ja": "参上！うずまきナルト", "x-jat": null}, "airDate": "2002-10-03", "airdate": "2002-10-03",
	           "airDateUtc": "2002-10-03T19:30:00+09:00", "runtime": 23, "length": 25, "overview": " A boy. ", "summary": "ignored", "image": "https://artworks.thetvdb.com/banners/episodes/1.jpg", "rating": "7.9"},
	    "2":  {"anidbEid": "2637", "title": {"en": "My Name is Konohamaru!"}, "airDate": "2002-10-10T10:00:00Z", "airDateUtc": "2002-10-10", "runtime": "24", "summary": "From summary."},
	    "S1": {"title": {"x-jat": "Akaki Yotsuba"}, "airdate": "2003-05-24", "length": 17, "image": null},
	    "C1": {"title": "not a map", "airDate": 5, "runtime": null},
	    "bad": {"title": {"en": "skipped"}},
	    "3": "not an object"
	  },
	  "images": [{"coverType": "Banner", "url": "https://artworks.thetvdb.com/b.jpg"}, {"coverType": "Poster", "url": "https://artworks.thetvdb.com/p.jpg"},
	             {"coverType": "Fanart", "url": "https://artworks.thetvdb.com/f.jpg"}, {"coverType": "Clearlogo"}],
	  "mappings": {"anidb_id": 239, "anilist_id": 20, "type": "TV"}
	}`
	m, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if m.Titles["en"] != "Naruto" || len(m.Titles) != 2 || m.AniListID != 20 || m.Skipped != 2 || len(m.Episodes) != 4 {
		t.Errorf("mapping: titles %v, anilist %d, skipped %d, %d episodes", m.Titles, m.AniListID, m.Skipped, len(m.Episodes))
	}
	if m.Image("fanart") != "https://artworks.thetvdb.com/f.jpg" || m.Image("Poster") == "" || m.Image("Clearlogo") != "" || len(m.Images) != 3 {
		t.Errorf("images: %+v", m.Images)
	}
	by := map[string]Episode{}
	for _, e := range m.Episodes {
		by[e.Kind+":"+string(rune('0'+e.Number))] = e
	}
	if e := by["R:1"]; e.Titles["en"] != "Enter: Naruto Uzumaki!" || e.Titles["ja"] == "" || len(e.Titles) != 2 || e.AirDate != "2002-10-03" || e.Runtime != 23 ||
		e.Overview != "A boy." || e.AniDBEID != 2636 || e.Image == "" || e.AirTime != "2002-10-03T10:30:00Z" {
		t.Errorf("episode 1: %+v", e)
	}
	// A number written as a string, a timestamp for a date, the summary
	// when there is no overview.
	// An air time that is only a date is not an air time.
	if e := by["R:2"]; e.AniDBEID != 2637 || e.AirDate != "2002-10-10" || e.Runtime != 24 || e.Overview != "From summary." || e.AirTime != "" {
		t.Errorf("episode 2: %+v", e)
	}
	// The lower-case date and the length when the others are missing.
	if e := by["S:1"]; e.AirDate != "2003-05-24" || e.Runtime != 17 || e.Titles["x-jat"] != "Akaki Yotsuba" || e.Image != "" {
		t.Errorf("special 1: %+v", e)
	}
	// Fields of the wrong type are empty, not an error.
	if e := by["C:1"]; e.AirDate != "" || e.Runtime != 0 || len(e.Titles) != 0 {
		t.Errorf("credit 1: %+v", e)
	}
	if _, err := Parse([]byte(`[1,2]`)); err == nil {
		t.Error("an array was accepted")
	}
	if m, err := Parse([]byte(`{}`)); err != nil || len(m.Episodes) != 0 {
		t.Errorf("empty object: %+v %v", m, err)
	}
}

func TestParseLabel(t *testing.T) {
	for _, c := range []struct {
		in   string
		kind string
		n    int
		ok   bool
	}{{"1", "R", 1, true}, {"220", "R", 220, true}, {"S1", "S", 1, true}, {"c2", "C", 2, true}, {"T10", "T", 10, true}, {"P3", "P", 3, true}, {"O4", "O", 4, true},
		{"", "", 0, false}, {"0", "", 0, false}, {"X1", "", 0, false}, {"S", "", 0, false}, {"1a", "", 0, false}, {"-1", "", 0, false}, {"S1.5", "", 0, false}} {
		kind, n, ok := ParseLabel(c.in)
		if kind != c.kind || n != c.n || ok != c.ok {
			t.Errorf("ParseLabel(%q) = %q %d %v, want %q %d %v", c.in, kind, n, ok, c.kind, c.n, c.ok)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"episodes":{"1":{"title":{"en":"a"}}},"images":[{"url":"x"}]}`))
	f.Add([]byte(`{"episodes":[],"titles":"x","mappings":7}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = Parse(b) // must not panic
	})
}

func TestCacheAges(t *testing.T) {
	fake, c, ck := setup(t)
	ctx := context.Background()
	// 239 finished long ago; 500 has an episode airing now; 7 is unknown.
	fake.Replies[239] = testfakes.AniZipReply(239, 20, "Naruto", nil, testfakes.AniZipEpisode{Label: "1", Title: "One", AirDate: "2002-10-03"})
	fake.Replies[500] = testfakes.AniZipReply(500, 0, "Airing", nil, testfakes.AniZipEpisode{Label: "1", Title: "One", AirDate: "2026-11-28"})
	for _, aid := range []int{239, 500} {
		r, err := c.Get(ctx, aid, false)
		if err != nil || r.Cached || r.Mapping == nil {
			t.Fatalf("aid %d: %+v %v", aid, r, err)
		}
	}
	if _, err := c.Get(ctx, 7, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown anime: %v", err)
	}
	if fake.Total() != 3 {
		t.Fatalf("%d requests", fake.Total())
	}
	// Inside twelve hours nothing is asked again, forced or not.
	ck.advance(11 * time.Hour)
	for _, aid := range []int{239, 500, 7} {
		if r, err := c.Get(ctx, aid, true); (err != nil && !errors.Is(err, ErrNotFound)) || (err == nil && !r.Cached) {
			t.Errorf("aid %d inside 12 h: %+v %v", aid, r, err)
		}
	}
	if fake.Total() != 3 {
		t.Errorf("%d requests inside 12 h", fake.Total())
	}
	// After a day: the airing one only.
	ck.advance(14 * time.Hour)
	for _, aid := range []int{239, 500, 7} {
		_, _ = c.Get(ctx, aid, false)
	}
	if fake.Hits[239] != 1 || fake.Hits[500] != 2 || fake.Hits[7] != 1 {
		t.Errorf("after a day: %v", fake.Hits)
	}
	// Forced after twelve hours: the finished one too.
	if r, err := c.Get(ctx, 239, true); err != nil || r.Cached || fake.Hits[239] != 2 {
		t.Errorf("forced: %+v %v %v", r, err, fake.Hits)
	}
	// After a week: the finished one and the unknown one.
	ck.advance(8 * 24 * time.Hour)
	_, _ = c.Get(ctx, 239, false)
	_, _ = c.Get(ctx, 7, false)
	if fake.Hits[239] != 3 || fake.Hits[7] != 2 {
		t.Errorf("after a week: %v", fake.Hits)
	}
}

func TestSpacingFailuresAndOffSwitch(t *testing.T) {
	fake, c, ck := setup(t)
	ctx := context.Background()
	for aid := 1; aid <= 5; aid++ {
		fake.Replies[aid] = testfakes.AniZipReply(aid, 0, "T", nil)
	}
	start := ck.Now()
	for aid := 1; aid <= 5; aid++ {
		if _, err := c.Get(ctx, aid, false); err != nil {
			t.Fatal(err)
		}
	}
	// Five requests, one second apart: four seconds on the fake clock.
	if got := ck.Now().Sub(start); got != 4*time.Second {
		t.Errorf("five requests took %s, want 4s", got)
	}
	// The service is down: an older reply is served with the error, and a
	// failure is not cached.
	ck.advance(48 * time.Hour)
	fake.Broken = true
	fake.Replies[1] = testfakes.AniZipReply(1, 0, "T", nil, testfakes.AniZipEpisode{Label: "1", AirDate: "2026-11-29"})
	r, err := c.Get(ctx, 2, true)
	if err == nil || r.Mapping == nil || !r.Cached {
		t.Errorf("stale reply not served: %+v %v", r, err)
	}
	if _, err := c.Get(ctx, 99, false); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("a 502 was read as not found: %v", err)
	}
	fake.Broken = false
	if _, err := c.Get(ctx, 99, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("after recovery: %v", err)
	}
	// Disabled: the cache is served, nothing is sent.
	before := fake.Total()
	off := New(Config{}, c.cache)
	off.HTTP.Now = ck.Now
	ck.advance(30 * 24 * time.Hour)
	if r, err := off.Get(ctx, 3, false); !errors.Is(err, ErrDisabled) || r.Mapping == nil {
		t.Errorf("disabled with a cached reply: %+v %v", r, err)
	}
	if _, err := off.Get(ctx, 1234, false); !errors.Is(err, ErrDisabled) {
		t.Errorf("disabled without one: %v", err)
	}
	if fake.Total() != before {
		t.Error("a disabled client sent a request")
	}
	if _, err := c.Get(ctx, 0, false); err == nil {
		t.Error("AniDB ID 0 accepted")
	}
}

func TestBodyCap(t *testing.T) {
	fake, c, _ := setup(t)
	c.HTTP.MaxBody = 64
	fake.Replies[1] = testfakes.AniZipReply(1, 0, "A title long enough to pass the cap of sixty-four bytes easily", nil)
	if _, err := c.Get(context.Background(), 1, false); err == nil {
		t.Error("a reply over the cap was accepted")
	}
}
