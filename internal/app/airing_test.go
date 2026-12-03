package app

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// airClock is a fixed time for the air-date tests: 16 December 2026.
var airClock = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func putAniZip(t *testing.T, a *App, aid int, finished bool, eps ...testfakes.AniZipEpisode) {
	t.Helper()
	body := testfakes.AniZipReply(aid, 0, "Synthetic", nil, eps...)
	if err := (anizipCache{a.Store}).Put(context.Background(), anizip.Entry{AID: aid, FetchedAt: a.Store.Clock(), Finished: finished, Body: []byte(body)}); err != nil {
		t.Fatal(err)
	}
}

func putAniList(t *testing.T, a *App, aid int, media ...map[string]any) {
	t.Helper()
	ctx := context.Background()
	var ids []int
	for _, m := range media {
		body, _ := json.Marshal(m)
		id := m["id"].(int)
		ids = append(ids, id)
		if err := (anilistCache{a.Store}).Put(ctx, anilist.Entry{ID: id, FetchedAt: a.Store.Clock(), Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(ids)
	now := a.Store.Now()
	if err := a.Store.Q().UpsertMetadataState(ctx, db.UpsertMetadataStateParams{Aid: int64(aid), AnilistIds: string(raw), LinkSource: "animap",
		RefreshedAt: now, NextAt: now, ChangedAt: now}); err != nil {
		t.Fatal(err)
	}
}

func airings(s monitor.Schedule) []string {
	out := []string{}
	for _, e := range s.Episodes {
		v := fmt.Sprintf("%s%d", e.Kind, e.Number)
		switch {
		case e.Day:
			v += " day " + e.At.Format("01-02")
		case !e.At.IsZero():
			v += " at " + e.At.Format("01-02T15:04")
		case e.Aired:
			v += " aired"
		}
		out = append(out, v)
	}
	return out
}

// TestAiringSchedule: what the stored metadata says about air dates, merged
// in the source order, with exact times where they agree with the date.
func TestAiringSchedule(t *testing.T) {
	ctx := context.Background()
	const aid = 900001
	cases := []struct {
		name     string
		setup    func(t *testing.T, a *App)
		want     []string
		finished bool
	}{
		{"nothing stored", func(*testing.T, *App) {}, []string{}, false},
		{"ani.zip: exact time where it agrees with the date, else the day",
			func(t *testing.T, a *App) {
				putAniZip(t, a, aid, true,
					testfakes.AniZipEpisode{Label: "1", AirDate: "2026-12-01", AirTime: "2026-12-01T15:30:00Z"},
					testfakes.AniZipEpisode{Label: "2", AirDate: "2026-12-08"},
					testfakes.AniZipEpisode{Label: "3", AirDate: "2026-12-15", AirTime: "2026-12-30T15:30:00Z"},
					testfakes.AniZipEpisode{Label: "4", AirTime: "2026-12-22T15:30:00Z"},
					testfakes.AniZipEpisode{Label: "S1", AirDate: "2026-12"},
					testfakes.AniZipEpisode{Label: "C1", AirDate: "2026-12-01"})
			},
			[]string{"R1 at 12-01T15:30", "R2 day 12-08", "R3 day 12-15", "R4 at 12-22T15:30", "S1"}, true},
		{"AniList's next episode: its time, and every earlier one aired",
			func(t *testing.T, a *App) {
				putAniZip(t, a, aid, false, testfakes.AniZipEpisode{Label: "1", AirDate: "2026-12-01"})
				putAniList(t, a, aid, testfakes.AniListNextAiring(testfakes.AniListMedia(990001, "Synthetic", "Synthetic", [3]int{2026, 12, 1}, "RELEASING"),
					4, time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)))
			},
			[]string{"R1 day 12-01", "R2 aired", "R3 aired", "R4 at 12-22T15:00"}, false},
		{"tied to two AniList entries: their numbering is not AniDB's",
			func(t *testing.T, a *App) {
				putAniList(t, a, aid,
					testfakes.AniListNextAiring(testfakes.AniListMedia(990001, "A", "A", [3]int{2026, 10, 1}, "FINISHED"), 4, time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)),
					testfakes.AniListMedia(990002, "B", "B", [3]int{2026, 12, 1}, "RELEASING"))
			},
			[]string{}, true},
		{"AniDB read first: its date, and ani.zip's time does not fit it",
			func(t *testing.T, a *App) {
				q, now := a.Store.Q(), a.Store.Now()
				if err := q.UpsertAniDBAnime(ctx, db.UpsertAniDBAnimeParams{Aid: aid, Type: "TV Series", EpisodeCount: 1, StartDate: "2026-12-05", EndDate: "2026-12-05",
					Ratings: "{}", Tags: "[]", Source: "http", FetchedAt: now, ChangedAt: now}); err != nil {
					t.Fatal(err)
				}
				if err := q.InsertAniDBEpisode(ctx, db.InsertAniDBEpisodeParams{Eid: 1, Aid: aid, Kind: "R", Number: 1, AirDate: "2026-12-05", Source: "http", FetchedAt: now}); err != nil {
					t.Fatal(err)
				}
				putAniZip(t, a, aid, false, testfakes.AniZipEpisode{Label: "1", AirDate: "2026-12-01", AirTime: "2026-12-01T15:00:00Z"})
				raw, _ := json.Marshal([]string{MetaSourceAniDB, MetaSourceAniZip, MetaSourceAniList})
				if invalid, err := a.SetSettings(ctx, map[string]json.RawMessage{SettingSourceOrder: raw}); err != nil || len(invalid) > 0 {
					t.Fatal(invalid, err)
				}
			},
			// No AniList record: AniDB's end date, which has passed, says
			// the anime has finished.
			[]string{"R1 day 12-05"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := open(t)
			a.Store.Clock = func() time.Time { return airClock }
			c.setup(t, a)
			s := a.AiringSchedule(ctx, aid)
			if got := airings(s); !reflect.DeepEqual(got, c.want) || s.Finished != c.finished {
				t.Errorf("got %v finished %v\nwant %v finished %v", got, s.Finished, c.want, c.finished)
			}
		})
	}
}

// TestWantedFollowsAirDates: the engine's wanted set reads the stored air
// dates and the clock, with the delay of monitor.air_delay_hours; an RSS
// sync's does not wait for the delay.
func TestWantedFollowsAirDates(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	clock := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	r.a.Store.Clock = func() time.Time { return clock }
	// The datasets plan four episodes. Episodes 1 and 2 aired, 3 aired an
	// hour ago, 4 is undated and 5, which the datasets do not know yet,
	// airs next week.
	putAniZip(t, r.a, testfakes.AIDShiro, false,
		testfakes.AniZipEpisode{Label: "1", AirDate: "2026-12-01", AirTime: "2026-12-01T15:00:00Z"},
		testfakes.AniZipEpisode{Label: "2", AirDate: "2026-12-08", AirTime: "2026-12-08T15:00:00Z"},
		testfakes.AniZipEpisode{Label: "3", AirDate: "2026-12-15", AirTime: "2026-12-15T15:00:00Z"},
		testfakes.AniZipEpisode{Label: "5", AirDate: "2026-12-29", AirTime: "2026-12-29T15:00:00Z"})
	m, err := r.a.Store.Q().GetMonitor(ctx, r.monitor)
	r.must(err)
	numbersOf := func(ws []monitor.Want) []int {
		out := []int{}
		for _, w := range ws {
			if w.Ref.Kind == domain.KindRegular {
				out = append(out, w.Ref.Number)
			}
		}
		return out
	}
	wants, _, _, err := r.engine().WantedOf(ctx, m)
	r.must(err)
	if got := numbersOf(wants); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("wanted an hour after episode 3 aired, delay 3 h: %v", got)
	}
	// RSS takes an episode as soon as it aired.
	w, err := r.engine().WantedForFeed(ctx, m)
	r.must(err)
	if got := numbersOf(w); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("wanted by an RSS sync: %v", got)
	}
	// A zero delay, and later the next week: 5 is wanted; 4, which no
	// source dates, has aired because 5 has.
	raw, _ := json.Marshal(0)
	if invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{SettingAirDelay: raw}); err != nil || len(invalid) > 0 {
		t.Fatal(invalid, err)
	}
	wants, _, _, err = r.engine().WantedOf(ctx, m)
	r.must(err)
	if got := numbersOf(wants); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("wanted with no delay: %v", got)
	}
	clock = time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	wants, _, _, err = r.engine().WantedOf(ctx, m)
	r.must(err)
	if got := numbersOf(wants); !reflect.DeepEqual(got, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("wanted after episode 5 aired: %v", got)
	}
}
