package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// MergedMeta is what the requests read before they were scoped: every
// stored record decoded and merged. It is the oracle of these tests.
func (a *App) MergedMeta(ctx context.Context) (map[int]*library.Meta, error) {
	base, err := library.LoadMeta(ctx, a.Store)
	if err != nil {
		return nil, err
	}
	ext, err := a.loadExternal(ctx)
	if err != nil {
		return nil, err
	}
	return a.mergeAll(ctx, base, ext, a.dataOrNil(ctx))
}

const scopeTime = "2026-12-20T00:00:00.000Z"

// scopeRig writes stored metadata directly, always with the same fetch
// time: a reader that trusts the time sees none of the rewrites.
type scopeRig struct {
	*metaRig
	rnd  *rand.Rand
	aids []int
	db   *sql.DB
}

func newScopeRig(t *testing.T, seed uint64) *scopeRig {
	m := newMetaRig(t, library.ModeFranchise)
	s := &scopeRig{metaRig: m, rnd: rand.New(rand.NewPCG(seed, 1)), aids: []int{testfakes.AIDShiro, testfakes.AIDShiroZoku, testfakes.AIDNagai}}
	for i := range 30 {
		s.aids = append(s.aids, 900001+i)
	}
	var err error
	s.db, err = sql.Open("sqlite", "file:"+m.a.Store.Path()+"?_pragma=busy_timeout(10000)")
	m.must(err)
	t.Cleanup(func() { s.db.Close() })
	m.must(m.a.SetSettingText(m.ctx, "tmdb.api_key", testfakes.TMDBToken))
	return s
}

func (s *scopeRig) exec(q string, args ...any) {
	s.t.Helper()
	_, err := s.db.ExecContext(s.ctx, q, args...)
	s.must(err)
}

func (s *scopeRig) pick(v ...string) string { return v[s.rnd.IntN(len(v))] }

func (s *scopeRig) aid() int { return s.aids[s.rnd.IntN(len(s.aids))] }

// media is the AniList ID that stands for an anime; the first three are
// the ones the datasets link.
func (s *scopeRig) media(aid int) int {
	switch aid {
	case testfakes.AIDShiro:
		return alShiro
	case testfakes.AIDShiroZoku:
		return alZoku
	}
	return aid + 100000
}

// step changes one stored thing.
func (s *scopeRig) step() string {
	aid := s.aid()
	id := s.media(aid)
	switch s.rnd.IntN(17) {
	case 0, 1, 2, 3:
		body := testfakes.AniListMedia(id, s.pick("", "English A", "English B"), fmt.Sprintf("Romaji %d", s.rnd.IntN(10)),
			[3]int{2000 + s.rnd.IntN(20), s.rnd.IntN(12), 1}, s.pick("FINISHED", "RELEASING", "NOT_YET_RELEASED", ""),
			testfakes.AniListRel{Type: s.pick("SEQUEL", "PREQUEL", "CHARACTER", "side_story"), ID: s.media(s.aid())},
			testfakes.AniListRel{Type: "SEQUEL", ID: s.media(s.aid()), Manga: s.rnd.IntN(2) == 0})
		body["description"] = s.pick("", "Plain.", "One<br>two <i>three</i>\n(Source: X)")
		raw, _ := json.Marshal(body)
		s.exec(`INSERT OR REPLACE INTO anilist_media VALUES (?, ?, 0, ?)`, id, scopeTime, string(raw))
		return "AniList record"
	case 4, 5, 6:
		raw, _ := json.Marshal(testfakes.AniZipReply(aid, id, s.pick("Zip A", "Zip B"), map[string]string{"Poster": s.pick("https://x.example/a.jpg", "https://x.example/b.jpg")},
			testfakes.AniZipEpisode{Label: "1", Title: s.pick("One", "Two"), AirDate: "2020-01-05", Overview: s.pick("It <i>holds</i>.", "x"), Image: s.pick("", "https://x.example/1.jpg")},
			testfakes.AniZipEpisode{Label: "S1", Title: "Special", AirDate: "2020-03-01"}))
		s.exec(`INSERT OR REPLACE INTO anizip_cache VALUES (?, ?, 0, 1, ?)`, aid, scopeTime, string(raw))
		return "ani.zip reply"
	case 7:
		s.exec(`INSERT OR REPLACE INTO metadata_state (aid, anilist_ids, refreshed_at, next_at, changed_at) VALUES (?, ?, ?, ?, ?)`,
			aid, s.pick("[]", fmt.Sprintf("[%d]", id), fmt.Sprintf("[%d, %d]", s.media(s.aid()), id), `{"not": "a list"}`), scopeTime, scopeTime, scopeTime)
		return "metadata state"
	case 8:
		s.exec(`UPDATE anilist_media SET body = ? WHERE id = ?`, s.pick(`[]`, `{}`, `{"id": "x"}`, `{"title": 3}`), id)
		return "unreadable AniList record"
	case 9:
		s.exec(`UPDATE anizip_cache SET body = ? WHERE aid = ?`, s.pick(`[1]`, `{}`, `{"images": 3}`), aid)
		return "unreadable ani.zip reply"
	case 10:
		s.exec(`UPDATE `+s.pick("anilist_media SET not_found = 1 - not_found WHERE id = ?2", "anizip_cache SET not_found = 1 - not_found WHERE aid = ?1")+` AND ?1 > 0 AND ?2 > 0`, aid, id)
		return "not found"
	case 11:
		s.exec(`DELETE FROM anilist_media WHERE id = ?`, id)
		return "AniList record deleted"
	case 12:
		s.exec(s.pick(`DELETE FROM anizip_cache WHERE aid = ?`, `DELETE FROM metadata_state WHERE aid = ?`, `DELETE FROM anidb_anime WHERE aid = ?`), aid)
		return "row deleted"
	case 13:
		s.exec(`INSERT OR REPLACE INTO anidb_anime (aid, start_date, description, tags, fetched_at, changed_at) VALUES (?, ?, 'A [i]story[/i].', '[{"name":"t","weight":1}]', ?, ?)`,
			aid, s.pick("", "2011-01-01"), scopeTime, scopeTime)
		s.exec(`INSERT OR REPLACE INTO anidb_titles VALUES (?, 'en', 'official', ?)`, aid, s.pick("AniDB A", "AniDB B"))
		s.exec(`INSERT OR REPLACE INTO anidb_episodes (eid, aid, kind, number, air_date, summary, fetched_at) VALUES (?, ?, 'R', 1, '2011-01-02', 'S', ?)`, aid*10, aid, scopeTime)
		s.exec(`INSERT OR REPLACE INTO anidb_episode_titles VALUES (?, 'en', ?)`, aid*10, s.pick("Ep A", "Ep B"))
		s.exec(`INSERT OR IGNORE INTO anidb_relations VALUES (?, ?, 'sequel', '')`, aid, s.aid())
		return "AniDB record"
	case 14:
		s.exec(`INSERT OR REPLACE INTO tmdb_series VALUES (990101, ?, ?, ?)`, scopeTime, s.rnd.IntN(2),
			fmt.Sprintf(`{"id": 990101, "seasons": [{"season_number": 0, "poster_path": "/s%d.jpg"}, {"season_number": 1, "poster_path": "/one.jpg"}]}`, s.rnd.IntN(3)))
		return "TMDB series"
	case 15:
		set := [][2]string{{SettingSourceOrder, "anidb,anizip,anilist"}, {SettingSourceOrder, "anizip,anilist,anidb"}, {SettingSourceOrder, "anilist,anizip,anidb"},
			{library.SettingTitleOrder, "ja,en"}, {library.SettingTitleOrder, "en,x-jat"}, {SettingAniZipEnabled, "false"}, {SettingAniZipEnabled, "true"},
			{SettingAniListEnabled, "false"}, {SettingAniListEnabled, "true"}, {SettingFranchiseRelations, "PREQUEL,SEQUEL"}, {SettingFranchiseRelations, "CHARACTER"}}[s.rnd.IntN(11)]
		s.must(s.a.SetSettingText(s.ctx, set[0], set[1]))
		return set[0] + " = " + set[1]
	}
	s.exec(`INSERT OR REPLACE INTO metadata_images (url, aid, kind, state, ext, created_at, updated_at) VALUES (?, ?, 'poster', ?, 'jpg', ?, ?)`,
		s.pick("https://x.example/a.jpg", "https://x.example/b.jpg", "https://x.example/1.jpg"), aid, s.pick("ok", "failed", "pending"), scopeTime, scopeTime)
	return "image"
}

// check compares every scoped reader with the whole-library rule.
func (s *scopeRig) check(after string) {
	s.t.Helper()
	all, err := s.a.MergedMeta(s.ctx)
	s.must(err)
	ask := []int{s.aid()}
	if s.rnd.IntN(3) == 0 {
		for range s.rnd.IntN(len(s.aids)) {
			ask = append(ask, s.aid())
		}
		ask = append(ask, 7) // nothing stored
	}
	got, err := s.a.MergedMetaOf(s.ctx, ask)
	s.must(err)
	want := map[int]*library.Meta{}
	for _, aid := range ask {
		if m := all[aid]; m != nil {
			want[aid] = m
		}
	}
	if !reflect.DeepEqual(got, want) {
		s.t.Fatalf("after %s: MergedMetaOf(%v)\n got %+v\nwant %+v", after, ask, got, want)
	}

	shows, err := s.a.MergedShows(s.ctx)
	s.must(err)
	for aid := range shows {
		if all[aid] == nil {
			s.t.Fatalf("after %s: MergedShows has %d, which has no metadata", after, aid)
		}
	}
	for aid, m := range all {
		g := shows[aid]
		if g == nil {
			g = &library.Meta{} // only ani.zip or TMDB describes it
		}
		if g.Status != m.Status || g.StartDate != m.StartDate || g.EndDate != m.EndDate || g.Plot != m.Plot || !reflect.DeepEqual(g.Genres, m.Genres) || !reflect.DeepEqual(g.Studios, m.Studios) {
			s.t.Fatalf("after %s: MergedShows of %d\n got %+v\nwant %+v", after, aid, g, m)
		}
	}

	ext, err := s.a.loadExternal(s.ctx)
	s.must(err)
	rel, err := s.a.loadRelations(s.ctx)
	s.must(err)
	if wantRel := ext.relations(); !reflect.DeepEqual(rel, wantRel) {
		s.t.Fatalf("after %s: relations\n got %+v\nwant %+v", after, rel, wantRel)
	}

	ok := map[string]bool{}
	rows, err := s.a.Store.Q().ListMetadataImages(s.ctx)
	s.must(err)
	for _, r := range rows {
		ok[r.Url] = r.State == "ok"
	}
	cached, err := s.a.CachedPosters(s.ctx, got)
	s.must(err)
	for aid, m := range want {
		if g, w := FirstCachedPoster(m, cached), FirstCachedPoster(m, ok); g != w {
			s.t.Fatalf("after %s: cached poster of %d is %q, want %q", after, aid, g, w)
		}
	}
	for _, aid := range ask {
		stills := map[library.EpisodeKey]bool{}
		if m := all[aid]; m != nil {
			for k, e := range m.Episodes {
				if ok[e.ThumbURL] {
					stills[k] = true
				}
			}
		}
		if g := s.a.StillsOf(s.ctx, aid); !reflect.DeepEqual(g, stills) {
			s.t.Fatalf("after %s: stills of %d are %v, want %v", after, aid, g, stills)
		}
	}
}

// Whatever is stored, and whatever changes about it (a record rewritten in
// the same millisecond, deleted or made unreadable, a source switched off,
// another order), the scoped readers say at once what a reading of the
// whole library says.
func TestScopedMetadataIsTheWholeLibrarys(t *testing.T) {
	for seed := range uint64(4) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			s := newScopeRig(t, seed)
			s.check("nothing")
			for range 80 {
				s.step()
			}
			for range 80 {
				s.check(s.step())
			}
		})
	}
}

// An anime Kura has an ani.zip reply of but no metadata state, as after a
// refresh that was cut short, still airs by what AniList says.
func TestMergedShowsWithoutAMetadataState(t *testing.T) {
	s := newScopeRig(t, 8)
	raw, _ := json.Marshal(testfakes.AniListMedia(alShiro, "", "T", [3]int{2020, 1, 1}, "RELEASING"))
	s.exec(`INSERT INTO anilist_media VALUES (?, ?, 0, ?)`, alShiro, scopeTime, string(raw))
	s.check("the AniList record alone")
	s.exec(`INSERT INTO anizip_cache VALUES (?, ?, 0, 1, '{}')`, testfakes.AIDShiro, scopeTime)
	s.check("the reply")
	shows, err := s.a.MergedShows(s.ctx)
	s.must(err)
	if m := shows[testfakes.AIDShiro]; m == nil || m.Status != "Continuing" {
		t.Errorf("the anime: %+v", m)
	}
}

// The relations are kept between calls. A body of the same length with the
// same fetch time is seen, an unchanged library is not decoded again, and
// a record that is gone is let go.
func TestRelationsFollowTheStoredRecords(t *testing.T) {
	s := newScopeRig(t, 9)
	put := func(id, other int) {
		raw, _ := json.Marshal(testfakes.AniListMedia(id, "", "T", [3]int{2020, 1, 1}, "FINISHED", testfakes.AniListRel{Type: "SEQUEL", ID: other}))
		s.must(s.a.Store.Q().UpsertAniListMedia(s.ctx, db.UpsertAniListMediaParams{ID: int64(id), FetchedAt: scopeTime, Body: string(raw)}))
	}
	ties := func() map[int][]anilist.Tie {
		t.Helper()
		rel, err := s.a.loadRelations(s.ctx)
		s.must(err)
		return rel.ties
	}
	put(11, 12)
	put(21, 22)
	if got := ties(); got[11][0].ID != 12 || got[21][0].ID != 22 {
		t.Fatalf("ties: %v", got)
	}
	kept := s.a.ties.Load()
	ties()
	if s.a.ties.Load() != kept {
		t.Error("an unchanged library was indexed again")
	}
	put(11, 13)
	if got := ties(); got[11][0].ID != 13 || got[21][0].ID != 22 {
		t.Errorf("after a rewrite with the same time and length: %v", got)
	}
	if kept.ties[11][0].ID != 12 {
		t.Error("the index another request may hold was changed")
	}
	s.exec(`DELETE FROM anilist_media WHERE id = 11`)
	if got, idx := ties(), s.a.ties.Load(); len(got) != 1 || len(idx.rows) != 1 {
		t.Errorf("after a deletion: %v, %d rows kept", got, len(idx.rows))
	}
}

// The queries behind one anime's page find their rows by key.
func TestScopedMetadataQueriesDoNotScan(t *testing.T) {
	s := newScopeRig(t, 10)
	for table, key := range map[string]string{"anilist_media": "id", "anizip_cache": "aid", "metadata_state": "aid", "tmdb_series": "id", "metadata_images": "url",
		"anidb_anime": "aid", "anidb_titles": "aid", "anidb_episodes": "aid"} {
		rows, err := s.db.QueryContext(s.ctx, `EXPLAIN QUERY PLAN SELECT * FROM `+table+` WHERE `+key+` IN (SELECT value FROM json_each(CAST(? AS TEXT)))`, "[1]")
		s.must(err)
		for rows.Next() {
			var id, parent, x int
			var detail string
			s.must(rows.Scan(&id, &parent, &x, &detail))
			if strings.HasPrefix(detail, "SCAN "+table) {
				t.Errorf("%s: %s", table, detail)
			}
		}
		s.must(rows.Err())
		rows.Close()
	}
}

// Reading one anime's metadata costs the same whatever else is stored.
func TestScopedMetadataCostDoesNotGrow(t *testing.T) {
	s := newScopeRig(t, 11)
	fill := func(from, n int) {
		for i := from; i < from+n; i++ {
			raw, _ := json.Marshal(testfakes.AniZipReply(i, i, "Z", nil, testfakes.AniZipEpisode{Label: "1", Title: "One", Overview: "<i>x</i>"}))
			s.exec(`INSERT INTO anizip_cache VALUES (?, ?, 0, 1, ?)`, i, scopeTime, string(raw))
			raw, _ = json.Marshal(testfakes.AniListMedia(i, "E", "R", [3]int{2020, 1, 1}, "FINISHED"))
			s.exec(`INSERT INTO anilist_media VALUES (?, ?, 0, ?)`, i, scopeTime, string(raw))
			s.exec(`INSERT INTO metadata_state (aid, anilist_ids, refreshed_at, next_at, changed_at) VALUES (?, ?, ?, ?, ?)`, i, fmt.Sprintf("[%d]", i), scopeTime, scopeTime, scopeTime)
		}
	}
	cost := func() float64 {
		return testing.AllocsPerRun(20, func() {
			got, err := s.a.MergedMetaOf(s.ctx, []int{1000001})
			if err != nil || got[1000001] == nil {
				t.Fatal(got, err)
			}
			s.a.StillsOf(s.ctx, 1000001)
		})
	}
	fill(1000001, 5)
	few := cost()
	fill(1000100, 200)
	if many := cost(); many > few*1.2 {
		t.Errorf("one anime of 205 takes %.0f allocations, one of 5 takes %.0f", many, few)
	}
}

// Pages load while a refresh rewrites what they read. Run with -race: the
// kept relations are shared and must never be written to.
func TestMetadataReadWhileRefreshing(t *testing.T) {
	s := newScopeRig(t, 12)
	s.acquire(shiro1, shiroSize+1, "")
	s.acquire(zoku1, shiroSize+2, "")
	s.refreshAll()
	ctx, cancel := context.WithCancel(s.ctx)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for ctx.Err() == nil {
				for _, aid := range []int{testfakes.AIDShiro, testfakes.AIDShiroZoku} {
					merged, err := s.a.MergedMetaOf(s.ctx, []int{aid})
					if err != nil || merged[aid] == nil || merged[aid].Title == "" {
						t.Errorf("metadata of %d while refreshing: %+v %v", aid, merged[aid], err)
						return
					}
					if _, err := s.a.imagesOf(s.ctx, aid); err != nil {
						t.Error(err)
					}
					f, err := s.a.FranchiseOf(s.ctx, aid)
					if err != nil || f.ID != testfakes.AIDShiro {
						t.Errorf("franchise of %d while refreshing: %+v %v", aid, f, err)
						return
					}
				}
			}
		})
	}
	for i := range 15 {
		s.clock.Advance(13 * time.Hour)
		s.az.Replies[testfakes.AIDShiro] = testfakes.AniZipReply(testfakes.AIDShiro, alShiro, fmt.Sprintf("Zip %d", i), nil,
			testfakes.AniZipEpisode{Label: "1", Title: fmt.Sprintf("Episode %d", i)})
		_, err := s.a.RefreshMetadata(s.ctx, testfakes.AIDShiro, true)
		s.must(err)
		im, err := s.a.MergedMetaOf(s.ctx, []int{testfakes.AIDShiro})
		s.must(err)
		if got := im[testfakes.AIDShiro].Episodes[library.EpisodeKey{Kind: "R", Number: 1}].Title; got != fmt.Sprintf("Episode %d", i) {
			t.Errorf("after refresh %d the episode is %q", i, got)
		}
	}
	cancel()
	wg.Wait()
	s.check("the refreshes")
}
