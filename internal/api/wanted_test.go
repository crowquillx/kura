package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// defaultProfile creates a quality profile from the server's default and
// returns its ID.
func (h *harness) defaultProfile() float64 {
	h.t.Helper()
	def := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	return h.want(h.do("POST", "/quality-profiles", M{"name": "default", "document": def.Body["document"]}), 201).Body["id"].(float64)
}

// seedAirDates stores AniDB metadata of an anime with the given air dates,
// as a metadata refresh would.
func (h *harness) seedAirDates(aid int, dates map[domain.EpisodeRef]string) {
	h.t.Helper()
	h.seedAniDB(aid, "", "", dates)
}

// seedAniDB stores AniDB metadata of an anime with its start and end dates
// and the given episode air dates.
func (h *harness) seedAniDB(aid int, start, end string, dates map[domain.EpisodeRef]string) {
	h.t.Helper()
	now := h.rt.Store.Now()
	eid := int64(aid) * 100
	h.must(h.rt.Store.Tx(context.Background(), func(q *db.Queries) error {
		if err := q.UpsertAniDBAnime(context.Background(), db.UpsertAniDBAnimeParams{Aid: int64(aid), Type: "TV Series", StartDate: start, EndDate: end, Ratings: "{}", Tags: "[]", Source: "anidb-http",
			FetchedAt: now, ChangedAt: now}); err != nil {
			return err
		}
		for ref, date := range dates {
			eid++
			if err := q.InsertAniDBEpisode(context.Background(), db.InsertAniDBEpisodeParams{Eid: eid, Aid: int64(aid), Kind: string(ref.Kind), Number: int64(ref.Number),
				AirDate: date, Source: "anidb-http", FetchedAt: now}); err != nil {
				return err
			}
		}
		return nil
	}))
}

// TestWantedThroughTheAPI: one flat list across monitors, filtered by kind
// and paged, with a summary per monitor that says which anime the library
// holds.
func TestWantedThroughTheAPI(t *testing.T) {
	h, dec := syntheticHarness(t)
	prof := h.defaultProfile()
	h.want(h.do("POST", "/monitors", M{"aid": testfakes.AIDShiro, "mode": "missing", "profile_id": prof}), 201)
	nagai := h.want(h.do("POST", "/monitors", M{"aid": testfakes.AIDNagai, "mode": "missing", "profile_id": prof}), 201).Body["id"]
	ep1 := "[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD1234].mkv"
	dec.Torrent(hx('c'), ep1, true, testfakes.FakeFile{Name: ep1, Size: 700 << 20})
	id := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": testfakes.AIDShiro, "magnet": magnetFor('c', ep1)}), 201).Body["acquisition_id"]
	h.waitImported("the episode to be imported", id)
	h.seedAirDates(testfakes.AIDNagai, map[domain.EpisodeRef]string{{AID: testfakes.AIDNagai, Kind: domain.KindRegular, Number: 1}: "2019-04-05"})

	r := h.want(h.do("GET", "/wanted", nil), 200)
	counts := r.Body["counts"].(map[string]any)
	if r.Body["total"] != float64(33) || counts["missing"] != float64(33) || counts["upgrades"] != float64(0) || r.Body["kind"] != "all" || r.Body["page_size"] != float64(100) {
		t.Fatalf("wanted: total %v counts %v", r.Body["total"], counts)
	}
	mons := r.Body["monitors"].([]any)
	if len(mons) != 2 {
		t.Fatalf("monitors: %v", mons)
	}
	for _, m := range mons {
		m := m.(map[string]any)
		switch m["aid"] {
		case float64(testfakes.AIDShiro):
			if m["anime_id"] == nil || m["missing"] != float64(3) || m["episodes_in_library"] != float64(1) {
				t.Fatalf("Shiro: %v", m)
			}
		case float64(testfakes.AIDNagai):
			if m["anime_id"] != nil || m["missing"] != float64(30) || m["title"] == "" {
				t.Fatalf("Nagai: %v", m)
			}
		}
	}
	var dated map[string]any
	for _, it := range items(r) {
		if it["monitor_id"] == nagai && it["kind"] == "R" && it["number"] == float64(1) {
			dated = it
		}
	}
	if dated == nil || dated["air_date"] != "2019-04-05" || dated["reason"] != "missing" || dated["label"] != "1" {
		t.Fatalf("Nagai 1: %v", dated)
	}

	paged := h.want(h.do("GET", "/wanted?kind=missing&page=4&page_size=10", nil), 200)
	if len(items(paged)) != 3 || paged.Body["total"] != float64(33) || paged.Body["page"] != float64(4) {
		t.Fatalf("page 4: %d items, %s", len(items(paged)), paged.Raw)
	}
	if up := h.want(h.do("GET", "/wanted?kind=upgrades", nil), 200); up.Body["total"] != float64(0) || len(up.Body["monitors"].([]any)) != 2 {
		t.Fatalf("upgrades: %s", up.Raw)
	}
	for _, bad := range []string{"?kind=nope", "?page=0", "?page_size=501"} {
		if r := h.do("GET", "/wanted"+bad, nil); r.Status != 422 {
			t.Fatalf("%s: %d", bad, r.Status)
		}
	}
}

// TestWantedReportsAFailedRead: only a missing dataset is "no_datasets"; a
// library that cannot be read is a server error.
func TestWantedReportsAFailedRead(t *testing.T) {
	h, _ := syntheticHarness(t)
	id := h.want(h.do("POST", "/monitors", M{"aid": testfakes.AIDShiro, "mode": "missing", "profile_id": h.defaultProfile()}), 201).Body["id"]
	mustExec(t, h.rawDB(), `ALTER TABLE asset_episodes RENAME TO asset_episodes_gone`)
	for _, path := range []string{fmt.Sprintf("/monitors/%v/wanted", id), "/wanted"} {
		if r := h.do("GET", path, nil); r.Status != 500 || r.errCode() != "internal" {
			t.Errorf("%s: %d %s", path, r.Status, r.Raw)
		}
	}
}

// TestDatasetsLoadError: datasets that cannot be read are an internal error,
// not a missing dataset.
func TestDatasetsLoadError(t *testing.T) {
	h, key, _ := radarrHarness(t)
	raw, err := sql.Open("sqlite", h.rt.Store.Path())
	h.must(err)
	defer raw.Close()
	expect := func(what string, status, compatStatus int, code string) {
		t.Helper()
		for _, c := range []struct {
			path   string
			status int
			do     func() response
		}{
			{"/monitors", status, func() response { return h.do("POST", "/monitors", M{"aid": testfakes.AIDShiro}) }},
			{"/search", status, func() response { return h.do("POST", "/search", M{"aid": testfakes.AIDShiro}) }},
			{"/api/v3/series", compatStatus, func() response { return h.sonarr("GET", "/api/v3/series", key, nil) }},
			{"/radarr/api/v3/movie", compatStatus, func() response { return h.sonarr("GET", "/radarr/api/v3/movie", key, nil) }},
		} {
			if r := c.do(); r.Status != c.status || r.errCode() != code {
				t.Errorf("%s, %s: %d %s", c.path, what, r.Status, r.Raw)
			}
		}
	}
	_, err = raw.Exec(`PRAGMA busy_timeout = 10000; UPDATE dataset_imports SET status = 'superseded'`)
	h.must(err)
	if err := h.rt.Reload(h.ctx); !errors.Is(err, datasets.ErrNoActive) {
		t.Fatal(err)
	}
	expect("no dataset", 409, 503, "no_datasets")
	_, err = raw.Exec(`ALTER TABLE dataset_imports RENAME TO dataset_imports_away`)
	h.must(err)
	if err := h.rt.Reload(h.ctx); err == nil {
		t.Fatal("the datasets loaded without their table")
	}
	expect("a failed load", 500, 500, "internal")
}
