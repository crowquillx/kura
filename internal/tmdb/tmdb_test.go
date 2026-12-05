package tmdb

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/testfakes"
)

type memCache struct {
	mu sync.Mutex
	m  map[int]Entry
}

func (c *memCache) Get(_ context.Context, id int) (Entry, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[id]
	return e, ok, nil
}

func (c *memCache) Put(_ context.Context, e Entry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[e.ID] = e
	return nil
}

type clock struct {
	mu  sync.Mutex
	now time.Time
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
	return nil
}

func (c *clock) advance(d time.Duration) { _ = c.Sleep(context.Background(), d) }

func setup(t *testing.T, key string) (*testfakes.TMDB, *Client, *clock, *memCache) {
	t.Helper()
	fake := testfakes.NewTMDB()
	t.Cleanup(fake.Close)
	ck := &clock{now: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)}
	cache := &memCache{m: map[int]Entry{}}
	c := New(Config{BaseURL: fake.URL + "/3/", Key: key, AllowPrivate: true}, cache)
	c.HTTP.Now, c.HTTP.Sleep = ck.Now, ck.Sleep
	return fake, c, ck, cache
}

func TestParse(t *testing.T) {
	body := `{"id": 61663, "name": "Fake Show", "poster_path": "/show.jpg", "seasons": [
	  {"season_number": 0, "name": "Specials", "poster_path": "/sp.jpg", "episode_count": 3, "air_date": "2014-01-01"},
	  {"season_number": "1", "name": "Season 1", "poster_path": "/s1.png", "episode_count": "24"},
	  {"season_number": 2, "poster_path": null},
	  {"season_number": 3, "poster_path": "https://evil.example/x.jpg"},
	  {"season_number": 4, "poster_path": "/../x.jpg"},
	  {"season_number": 5, "poster_path": "/logo.svg"},
	  {"name": "no number"},
	  {"season_number": 1, "poster_path": "/duplicate.jpg"},
	  "not an object"]}`
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != 61663 || s.Name != "Fake Show" || s.PosterPath != "/show.jpg" || len(s.Seasons) != 6 {
		t.Fatalf("series: %+v", s)
	}
	for n, want := range map[int]string{0: "/sp.jpg", 1: "/s1.png", 2: "", 3: "", 4: "", 5: ""} {
		if x, ok := s.Season(n); !ok || x.PosterPath != want {
			t.Errorf("season %d: %+v %v, want poster %q", n, x, ok, want)
		}
	}
	if x, _ := s.Season(1); x.EpisodeCount != 24 {
		t.Errorf("an episode count written as a string: %+v", x)
	}
	if _, ok := s.Season(9); ok {
		t.Error("a season that is not there")
	}
	for _, bad := range []string{`[]`, `{}`, `{"id": "x"}`, `not json`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%s) was accepted", bad)
		}
	}
}

func TestImageURL(t *testing.T) {
	c := New(Config{}, &memCache{})
	if got := c.ImageURL("/abc.jpg", PosterSize); got != "https://image.tmdb.org/t/p/w780/abc.jpg" {
		t.Errorf("ImageURL = %q", got)
	}
	for _, bad := range []string{"", "abc.jpg", "//evil.example/a.jpg", "/a/b.jpg", "/a.jpg?x=1", "/a.gif"} {
		if got := c.ImageURL(bad, PosterSize); got != "" {
			t.Errorf("ImageURL(%q) = %q", bad, got)
		}
	}
}

func TestGetCachesAndAuthenticates(t *testing.T) {
	for _, key := range []string{testfakes.TMDBToken, testfakes.TMDBKey} {
		fake, c, ck, _ := setup(t, key)
		fake.Series[500] = testfakes.TMDBSeriesRecord(500, "Fake", "/p.jpg", testfakes.TMDBSeason{Number: 0, Poster: "/s0.jpg"}, testfakes.TMDBSeason{Number: 1, Poster: "/s1.jpg"})
		ctx := context.Background()
		r, err := c.Get(ctx, 500, false)
		if err != nil || r.Cached || r.Series.ID != 500 || len(r.Series.Seasons) != 2 {
			t.Fatalf("first get: %+v, %v", r, err)
		}
		want := "bearer"
		if !strings.Contains(key, ".") {
			want = "api_key"
		}
		if len(fake.Auth) != 1 || fake.Auth[0] != want {
			t.Errorf("auth with %q: %v", key[:4], fake.Auth)
		}
		// Within the month the cache answers, forced or not inside twelve
		// hours; a forced get after that asks again.
		ck.advance(time.Hour)
		if r, err := c.Get(ctx, 500, true); err != nil || !r.Cached {
			t.Errorf("forced get inside twelve hours: %+v %v", r, err)
		}
		ck.advance(13 * time.Hour)
		if r, err := c.Get(ctx, 500, false); err != nil || !r.Cached {
			t.Errorf("get inside the month: %+v %v", r, err)
		}
		if r, err := c.Get(ctx, 500, true); err != nil || r.Cached {
			t.Errorf("forced get after twelve hours: %+v %v", r, err)
		}
		ck.advance(31 * 24 * time.Hour)
		fake.Broken = true
		r, err = c.Get(ctx, 500, false)
		if err == nil || r.Series == nil || !r.Cached {
			t.Errorf("TMDB down: the old reply with the error, got %+v %v", r, err)
		}
		if fake.Total() != 4 {
			t.Errorf("requests: %d, want 4 (two gets, a 503 and its retry)", fake.Total())
		}
	}
}

func TestGetNotFoundUnauthorizedDisabled(t *testing.T) {
	fake, c, ck, cache := setup(t, testfakes.TMDBToken)
	ctx := context.Background()
	if _, err := c.Get(ctx, 9, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown series: %v", err)
	}
	ck.advance(24 * time.Hour)
	if _, err := c.Get(ctx, 9, false); !errors.Is(err, ErrNotFound) || fake.Hits[9] != 1 {
		t.Errorf("a not-found answer was not remembered: %v, %d requests", err, fake.Hits[9])
	}

	bad := New(Config{BaseURL: fake.URL + "/3", Key: "wrong", AllowPrivate: true}, cache)
	bad.HTTP.Now, bad.HTTP.Sleep = ck.Now, ck.Sleep
	if _, err := bad.Get(ctx, 10, false); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("a refused key: %v", err)
	}
	if _, ok, _ := cache.Get(ctx, 10); ok {
		t.Error("a refused key's answer was cached")
	}
	// The key never appears in an error.
	fake.Close()
	if _, err := bad.Get(ctx, 11, false); err == nil || strings.Contains(err.Error(), "wrong") || strings.Contains(err.Error(), "api_key") {
		t.Errorf("error of an unreachable TMDB: %v", err)
	}

	for _, cfg := range []Config{{BaseURL: "https://api.example"}, {Key: testfakes.TMDBToken}} {
		if c := New(cfg, cache); c.Enabled() {
			t.Errorf("enabled with %+v", cfg)
		} else if _, err := c.Get(ctx, 12, false); !errors.Is(err, ErrDisabled) {
			t.Errorf("disabled client: %v", err)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"id":1,"seasons":[{"season_number":0,"poster_path":"/a.jpg"}]}`))
	f.Add([]byte(`{"id":"2","seasons":[null,1,"x",{}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := Parse(b)
		if err != nil {
			return
		}
		for _, x := range s.Seasons {
			if x.PosterPath != "" && cleanPath(x.PosterPath) != x.PosterPath {
				t.Fatalf("an unclean path was kept: %q", x.PosterPath)
			}
		}
	})
}
