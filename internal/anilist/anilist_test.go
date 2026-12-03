package anilist

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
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

// clock is a fake clock: Sleep advances it and records the wait.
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

func setup(t *testing.T) (*testfakes.AniList, *Client, *clock) {
	t.Helper()
	fake := testfakes.NewAniList()
	t.Cleanup(fake.Close)
	ck := &clock{now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	c := New(Config{Endpoint: fake.URL, AllowPrivate: true}, &memCache{m: map[int]Entry{}})
	c.HTTP.Now, c.HTTP.Sleep = ck.Now, ck.Sleep
	return fake, c, ck
}

var franchise = map[string]bool{"PREQUEL": true, "SEQUEL": true, "SIDE_STORY": true, "PARENT": true}

func TestMediaParseAndCache(t *testing.T) {
	fake, c, ck := setup(t)
	fake.Media[20] = testfakes.AniListMedia(20, "Naruto", "NARUTO", [3]int{2002, 10, 3}, "FINISHED",
		testfakes.AniListRel{Type: "SEQUEL", ID: 1735}, testfakes.AniListRel{Type: "ADAPTATION", ID: 30011, Manga: true}, testfakes.AniListRel{Type: "CHARACTER", ID: 999})
	fake.Media[97938] = testfakes.AniListNextAiring(testfakes.AniListMedia(97938, "Boruto", "BORUTO", [3]int{2017, 4, 0}, "RELEASING"),
		5, time.Date(2026, 12, 6, 14, 30, 0, 0, time.UTC))
	ctx := context.Background()
	got, err := c.Media(ctx, []int{20, 97938, 555, 20, 0}, false)
	if err != nil {
		t.Fatal(err)
	}
	m := got[20]
	if m == nil || m.Title.English != "Naruto" || m.Title.Romaji != "NARUTO" || m.StartDate.String() != "2002-10-03" || m.EndDate.String() != "" ||
		!m.Finished() || m.AverageScore != 79 || len(m.Genres) != 2 || m.Studios.Nodes[0].Name != "Fake Studio" || m.Format != "TV" {
		t.Errorf("media 20: %+v", m)
	}
	// Manga and relation types that are not included are not followed.
	if r := m.Related(franchise); !reflect.DeepEqual(r, []int{1735}) {
		t.Errorf("related: %v", r)
	}
	if got[97938].StartDate.String() != "2017-04" || got[97938].Finished() {
		t.Errorf("media 97938: %+v", got[97938])
	}
	// The next episode to air, and none for a finished anime.
	if n := got[97938].NextAiringEpisode; n == nil || n.Episode != 5 || !n.At().Equal(time.Date(2026, 12, 6, 14, 30, 0, 0, time.UTC)) {
		t.Errorf("next airing of 97938: %+v", n)
	}
	if n := m.NextAiringEpisode; n != nil || !n.At().IsZero() {
		t.Errorf("next airing of a finished anime: %+v", n)
	}
	if _, ok := got[555]; ok || len(got) != 2 {
		t.Errorf("an unknown ID was returned: %v", got)
	}
	// One request for the three distinct IDs.
	if fake.Requests() != 1 || !reflect.DeepEqual(fake.Batches[0], []int{20, 555, 97938}) {
		t.Errorf("batches: %v", fake.Batches)
	}
	// Everything is cached, the unknown ID included.
	if _, err := c.Media(ctx, []int{20, 97938, 555}, false); err != nil || fake.Requests() != 1 {
		t.Errorf("second call: %v, %d requests", err, fake.Requests())
	}
	// Forcing does nothing inside twelve hours.
	ck.advance(11 * time.Hour)
	if _, err := c.Media(ctx, []int{20}, true); err != nil || fake.Requests() != 1 {
		t.Errorf("forced inside 12 h: %d requests", fake.Requests())
	}
	// After a day the airing record is asked for again, the finished one
	// and the unknown one are not.
	ck.advance(14 * time.Hour)
	if _, err := c.Media(ctx, []int{20, 97938, 555}, false); err != nil || fake.Requests() != 2 || !reflect.DeepEqual(fake.Batches[1], []int{97938}) {
		t.Errorf("after a day: %v", fake.Batches)
	}
	// Forcing after twelve hours asks for the finished one too.
	if _, err := c.Media(ctx, []int{20}, true); err != nil || fake.Requests() != 3 {
		t.Errorf("forced after a day: %d requests", fake.Requests())
	}
	ck.advance(8 * 24 * time.Hour)
	if _, err := c.Media(ctx, []int{20}, false); err != nil || fake.Requests() != 4 {
		t.Errorf("after a week: %d requests", fake.Requests())
	}
}

func TestBatchesAndPerMinuteLimit(t *testing.T) {
	fake, c, ck := setup(t)
	var ids []int
	for i := 1; i <= 120; i++ {
		fake.Media[i] = testfakes.AniListMedia(i, "", "T", [3]int{2000, 1, 1}, "FINISHED")
		ids = append(ids, i)
	}
	if got, err := c.Media(context.Background(), ids, false); err != nil || len(got) != 120 {
		t.Fatalf("%d records, %v", len(got), err)
	}
	if fake.Requests() != 3 || len(fake.Batches[0]) != 50 || len(fake.Batches[2]) != 20 {
		t.Errorf("batches: %d", fake.Requests())
	}
	// 3 requests so far. 30 more single requests: never more than
	// PerMinute in any minute.
	start := ck.Now()
	for i := 0; i < 30; i++ {
		fake.Media[1000+i] = testfakes.AniListMedia(1000+i, "", "T", [3]int{2000, 1, 1}, "FINISHED")
		if _, err := c.Media(context.Background(), []int{1000 + i}, false); err != nil {
			t.Fatal(err)
		}
	}
	elapsed := ck.Now().Sub(start)
	if fake.Requests() != 33 {
		t.Fatalf("%d requests", fake.Requests())
	}
	// 33 requests at 20 a minute need more than a minute.
	if elapsed < time.Minute {
		t.Errorf("33 requests took %s on the fake clock; the per-minute limit did not hold", elapsed)
	}
	// And every pair of consecutive requests was spaced.
	for _, d := range ck.slept {
		if d < 0 {
			t.Errorf("negative wait %s", d)
		}
	}
}

func TestTooManyRequestsWaitsOnce(t *testing.T) {
	fake, c, ck := setup(t)
	fake.Media[1] = testfakes.AniListMedia(1, "A", "A", [3]int{2000, 1, 1}, "FINISHED")
	fake.TooMany = 1
	if got, err := c.Media(context.Background(), []int{1}, false); err != nil || got[1] == nil {
		t.Fatalf("after one 429: %v %v", got, err)
	}
	waited := false
	for _, d := range ck.slept {
		waited = waited || d == time.Second // Retry-After: 1
	}
	if !waited {
		t.Errorf("Retry-After was not honoured: %v", ck.slept)
	}
	// Two in a row: the request fails; nothing is hammered.
	fake.Media[2] = testfakes.AniListMedia(2, "B", "B", [3]int{2000, 1, 1}, "FINISHED")
	fake.TooMany = 5
	if _, err := c.Media(context.Background(), []int{2}, false); err == nil {
		t.Error("no error after repeated 429")
	}
	if fake.TooMany != 3 {
		t.Errorf("%d attempts were made, want 2", 5-fake.TooMany)
	}
}

func TestStaleCacheServesWhenAniListIsDown(t *testing.T) {
	fake, c, ck := setup(t)
	fake.Media[1] = testfakes.AniListMedia(1, "A", "A", [3]int{2000, 1, 1}, "RELEASING")
	if _, err := c.Media(context.Background(), []int{1}, false); err != nil {
		t.Fatal(err)
	}
	ck.advance(48 * time.Hour)
	fake.Broken = true
	got, err := c.Media(context.Background(), []int{1}, false)
	if err == nil || got[1] == nil || got[1].Title.English != "A" {
		t.Errorf("stale record not served: %v %v", got, err)
	}
	// A disabled client serves the cache and says so.
	off := New(Config{}, c.cache)
	off.HTTP.Now = ck.Now
	got, err = off.Media(context.Background(), []int{1, 2}, false)
	if !errors.Is(err, ErrDisabled) || got[1] == nil {
		t.Errorf("disabled: %v %v", got, err)
	}
}

func TestWalkThroughAbsentAndCycles(t *testing.T) {
	fake, c, _ := setup(t)
	rel := func(typ string, id int) testfakes.AniListRel { return testfakes.AniListRel{Type: typ, ID: id} }
	// 1 -> 2 -> 3 is a chain with back edges (a cycle of two each way),
	// 2 has a side story 4 and a character relation 9; 3 points at an ID
	// AniList does not have.
	fake.Media[1] = testfakes.AniListMedia(1, "One", "One", [3]int{2002, 1, 1}, "FINISHED", rel("SEQUEL", 2))
	fake.Media[2] = testfakes.AniListMedia(2, "Two", "Two", [3]int{2007, 1, 1}, "FINISHED", rel("PREQUEL", 1), rel("SEQUEL", 3), rel("SIDE_STORY", 4), rel("CHARACTER", 9))
	fake.Media[3] = testfakes.AniListMedia(3, "Three", "Three", [3]int{2017, 1, 1}, "RELEASING", rel("PREQUEL", 2), rel("SEQUEL", 77))
	fake.Media[4] = testfakes.AniListMedia(4, "Side", "Side", [3]int{2008, 1, 1}, "FINISHED", rel("PARENT", 2))
	fake.Media[9] = testfakes.AniListMedia(9, "Other", "Other", [3]int{2010, 1, 1}, "FINISHED")
	found, truncated, err := c.Walk(context.Background(), []int{1}, franchise, 0, false)
	if err != nil || truncated {
		t.Fatal(err, truncated)
	}
	var ids []int
	for id := range found {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	if !reflect.DeepEqual(ids, []int{1, 2, 3, 4}) {
		t.Errorf("walk found %v", ids)
	}
	// One request per level: {1}, {2}, {3,4}, {77}.
	if fake.Requests() != 4 {
		t.Errorf("%d requests: %v", fake.Requests(), fake.Batches)
	}
	// A narrower relation set stops earlier.
	fake2, c2, _ := setup(t)
	fake2.Media = fake.Media
	found, _, _ = c2.Walk(context.Background(), []int{4}, map[string]bool{"SEQUEL": true, "PREQUEL": true}, 0, false)
	if len(found) != 1 {
		t.Errorf("walk over sequels from a side story found %d", len(found))
	}
	// The bound holds.
	found, truncated, _ = c2.Walk(context.Background(), []int{1}, franchise, 2, false)
	if !truncated || len(found) != 2 {
		t.Errorf("bounded walk: %d records, truncated %v", len(found), truncated)
	}
}

func TestErrorsAreNotCachedAndBadRepliesFail(t *testing.T) {
	fake, c, _ := setup(t)
	fake.Broken = true
	if _, err := c.Media(context.Background(), []int{1}, false); err == nil {
		t.Fatal("no error from a broken service")
	}
	fake.Broken = false
	fake.Media[1] = testfakes.AniListMedia(1, "A", "A", [3]int{2000, 1, 1}, "FINISHED")
	if got, err := c.Media(context.Background(), []int{1}, false); err != nil || got[1] == nil {
		t.Errorf("the failure was cached: %v %v", got, err)
	}
	if _, err := Decode([]byte("not json")); err == nil {
		t.Error("Decode accepted garbage")
	}
	b, _ := json.Marshal(testfakes.AniListMedia(5, "", "Romaji Only", [3]int{0, 0, 0}, "NOT_YET_RELEASED"))
	if m, err := Decode(b); err != nil || m.Title.English != "" || m.StartDate.String() != "" {
		t.Errorf("null fields: %+v %v", m, err)
	}
}

func TestSearchCachesEveryRecord(t *testing.T) {
	fake, c, _ := setup(t)
	fake.Media[16498] = testfakes.AniListMedia(16498, "Attack on Titan", "Shingeki no Kyojin", [3]int{2013, 4, 7}, "FINISHED")
	fake.Media[20958] = testfakes.AniListMedia(20958, "Attack on Titan Season 2", "Shingeki no Kyojin 2", [3]int{2017, 4, 1}, "FINISHED")
	fake.Media[20] = testfakes.AniListMedia(20, "Naruto", "NARUTO", [3]int{2002, 10, 3}, "FINISHED")
	ctx := context.Background()

	got, err := c.Search(ctx, "  attack on titan ", 10)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	if !reflect.DeepEqual(ids, []int{16498, 20958}) {
		t.Fatalf("ids = %v", ids)
	}
	if !reflect.DeepEqual(fake.Searches, []string{"attack on titan"}) {
		t.Fatalf("searches = %q", fake.Searches)
	}
	// The records are in the cache: asking for them by ID sends nothing.
	if _, err := c.Media(ctx, []int{16498, 20958}, false); err != nil {
		t.Fatal(err)
	}
	if len(fake.Batches) != 0 {
		t.Fatalf("a cached search result was fetched again: %v", fake.Batches)
	}

	if got, err := c.Search(ctx, "   ", 10); err != nil || got != nil {
		t.Fatalf("an empty search = %v, %v", got, err)
	}
	if len(fake.Searches) != 1 {
		t.Fatalf("an empty search was sent")
	}
	off := New(Config{}, &memCache{m: map[int]Entry{}})
	if _, err := off.Search(ctx, "naruto", 5); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled client: %v", err)
	}
}
