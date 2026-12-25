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
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/quality"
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
		{"AniDB's end date is only a month, and past",
			func(t *testing.T, a *App) {
				if err := a.Store.Q().UpsertAniDBAnime(ctx, db.UpsertAniDBAnimeParams{Aid: aid, Type: "TV Series", EpisodeCount: 1, StartDate: "2002-10-03", EndDate: "2007-02",
					Ratings: "{}", Tags: "[]", Source: "http", FetchedAt: a.Store.Now(), ChangedAt: a.Store.Now()}); err != nil {
					t.Fatal(err)
				}
			},
			[]string{}, true},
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

// TestEpisodeRuntimes: AniDB's length, ani.zip's (24 in the fake) where AniDB
// has none, and nothing for an episode neither knows.
func TestEpisodeRuntimes(t *testing.T) {
	ctx := context.Background()
	const aid = 900001
	a := open(t)
	putAniZip(t, a, aid, false, testfakes.AniZipEpisode{Label: "1"}, testfakes.AniZipEpisode{Label: "2"})
	q, now := a.Store.Q(), a.Store.Now()
	if err := q.UpsertAniDBAnime(ctx, db.UpsertAniDBAnimeParams{Aid: aid, Type: "TV Series", Ratings: "{}", Tags: "[]", Source: "http", FetchedAt: now, ChangedAt: now}); err != nil {
		t.Fatal(err)
	}
	for n, length := range map[int64]int64{1: 50, 2: 0, 3: 0} {
		if err := q.InsertAniDBEpisode(ctx, db.InsertAniDBEpisodeParams{Eid: n, Aid: aid, Kind: "R", Number: n, LengthMinutes: length, Source: "http", FetchedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	ref := func(n int) domain.EpisodeRef { return domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n} }
	if got, want := a.EpisodeRuntimes(ctx, aid), (map[domain.EpisodeRef]int{ref(1): 50, ref(2): 24}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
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

// TestAiringRefreshCadence: an airing anime is refreshed daily, or two
// hours after its next episode airs when that is sooner, and then only its
// own records are asked for again; a monitored anime the library does not
// hold is refreshed too; a finished one waits a month.
func TestAiringRefreshCadence(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	ctx := m.ctx
	now := m.clock.Now()
	m.al.Media[alZoku] = testfakes.AniListNextAiring(m.al.Media[alZoku], 2, now.Add(15*time.Hour))
	m.acquire(zoku1, shiroSize+2, "")
	// Nagai Tabi is monitored and not in the library.
	doc, _ := json.Marshal(quality.Default())
	q := m.a.Store.Q()
	profile, err := q.InsertQualityProfile(ctx, db.InsertQualityProfileParams{Name: "default", SchemaVersion: quality.SchemaVersion, Document: string(doc),
		CreatedAt: m.a.Store.Now(), UpdatedAt: m.a.Store.Now()})
	m.must(err)
	_, err = q.InsertMonitor(ctx, db.InsertMonitorParams{AnidbAid: testfakes.AIDNagai, Mode: monitor.ModeAll, ProfileID: profile, Episodes: "[]", Baseline: "{}",
		Enabled: 1, CreatedAt: m.a.Store.Now(), UpdatedAt: m.a.Store.Now()})
	m.must(err)

	res := m.refreshAll()
	got := map[int]bool{}
	for _, r := range res.Refreshed {
		got[r.AID] = true
	}
	if !got[testfakes.AIDShiroZoku] || !got[testfakes.AIDNagai] || len(got) != 2 {
		t.Fatalf("refreshed %v", got)
	}
	next := func(aid int) time.Duration {
		st, err := q.GetMetadataState(ctx, int64(aid))
		m.must(err)
		at, _ := time.Parse(time.RFC3339Nano, st.NextAt)
		return at.Sub(m.clock.Now())
	}
	if d := next(testfakes.AIDShiroZoku); d != 17*time.Hour {
		t.Errorf("Zoku is due again in %v, want two hours after its next episode (17 h)", d)
	}
	if d := next(testfakes.AIDNagai); d != finishedRefreshAge {
		t.Errorf("Nagai Tabi is due again in %v", d)
	}
	// Two hours after the episode aired: one request to AniList for Zoku's
	// own record, not the whole franchise, and one to ani.zip.
	m.al.Media[alZoku] = testfakes.AniListNextAiring(m.al.Media[alZoku], 3, now.Add(15*time.Hour+7*24*time.Hour))
	al, az := m.al.Requests(), m.az.Total()
	m.clock.Advance(17 * time.Hour)
	res = m.refreshAll()
	if len(res.Refreshed) != 1 || res.Refreshed[0].AID != testfakes.AIDShiroZoku {
		t.Fatalf("refreshed after the episode aired: %+v", res.Refreshed)
	}
	if m.al.Requests()-al != 1 || m.az.Total()-az != 1 {
		t.Errorf("requests after the episode aired: AniList %d, ani.zip %d", m.al.Requests()-al, m.az.Total()-az)
	}
	// The next episode is a week away: a day it is.
	if d := next(testfakes.AIDShiroZoku); d != airingRefreshAge {
		t.Errorf("Zoku is due again in %v, want a day", d)
	}
	if s := m.a.AiringSchedule(ctx, testfakes.AIDShiroZoku); len(s.Episodes) == 0 || s.Finished {
		t.Errorf("schedule of Zoku: %+v", s)
	}
}

func TestAiringRefreshAt(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) monitor.Schedule {
		return monitor.Schedule{Episodes: []monitor.Airing{{Kind: "R", Number: 1, At: now.Add(-7 * 24 * time.Hour)}, {Kind: "R", Number: 2, At: now.Add(d)}}}
	}
	cases := []struct {
		name string
		s    monitor.Schedule
		want time.Duration
	}{
		{"nothing known: a day", monitor.Schedule{}, 24 * time.Hour},
		{"next episode in a week: a day", at(7 * 24 * time.Hour), 24 * time.Hour},
		{"next episode in 15 h: two hours after it", at(15 * time.Hour), 17 * time.Hour},
		{"next episode in an hour: not before twelve hours", at(time.Hour), 12 * time.Hour},
		{"a day-only date counts from the end of the day", monitor.Schedule{Episodes: []monitor.Airing{{Kind: "R", Number: 2, At: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC), Day: true}}}, 14 * time.Hour},
	}
	for _, c := range cases {
		if got := airingRefreshAt(now, c.s).Sub(now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
