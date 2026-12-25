package api

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// rawDB opens the harness's database a second time, to put rows into it
// that an import would take long to produce, and to ask it for query plans.
func (h *harness) rawDB() *sql.DB {
	h.t.Helper()
	d, err := sql.Open("sqlite", "file:"+filepath.Join(h.dir, "kura.db")+"?_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)")
	h.must(err)
	h.t.Cleanup(func() { d.Close() })
	return d
}

func mustExec(t testing.TB, d interface {
	Exec(string, ...any) (sql.Result, error)
}, query string, args ...any) {
	t.Helper()
	if _, err := d.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// queryPlan returns the steps of EXPLAIN QUERY PLAN, one a line.
func queryPlan(t testing.TB, d *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := d.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(steps, "\n")
}

var sliceParam = regexp.MustCompile(`sqlc\.slice\('\w+'\)`)

// namedQuery is the text of a query under internal/store/queries.
func namedQuery(t testing.TB, file, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "store", "queries", file))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "-- name: "+name+" ")
	if !ok {
		t.Fatalf("no query %s in %s", name, file)
	}
	_, body, _ := strings.Cut(rest, "\n")
	body, _, _ = strings.Cut(body, ";")
	return sliceParam.ReplaceAllString(body, "?")
}

const rawTime = "2026-12-01T00:00:00.000Z"

// TestOwnershipConflictAssetCounts: the files of each conflict are the ones
// a count over the whole library gives, on every page: files that are
// retired or shared between episodes, an anime without files, one without
// an AniDB ID, and equal titles included.
func TestOwnershipConflictAssetCounts(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.setupAndLogin()
	d := h.rawDB()
	if r := h.want(h.do("GET", "/ownership/conflicts", nil), 200); r.Body["total"] != float64(0) || len(items(r)) != 0 {
		t.Fatalf("no conflicts: %s", r.Raw)
	}
	mustExec(t, d, `INSERT INTO storage_roots (id, name, kind, path, media_path, created_at) VALUES (1, 'm', 'mount', '/m', '/m', ?1), (2, 'ref', 'reference', '/r', '/r', ?1)`, rawTime)
	rng := rand.New(rand.NewPCG(1, 2))
	states := []string{"available", "available", "missing", "mount_unavailable", "retired"}
	const animeCount = 40
	asset, episode := 0, 0
	for id := 1; id <= animeCount; id++ {
		var aid any = 1000 + id
		if id == 7 {
			aid = nil
		}
		mustExec(t, d, `INSERT INTO anime (id, anidb_aid, provisional, main_title, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, aid, aid == nil, fmt.Sprintf("Title %d", rng.IntN(12)), rawTime, rawTime)
		for n := 1; n <= id%5; n++ {
			episode++
			mustExec(t, d, `INSERT INTO episodes (id, anime_id, kind, number) VALUES (?, ?, 'R', ?)`, episode, id, n)
			for range rng.IntN(4) {
				asset++
				state, missing := states[rng.IntN(len(states))], any(nil)
				if state == "missing" {
					missing = rawTime
				}
				mustExec(t, d, `INSERT INTO media_assets (id, storage_root_id, rel_path, state, missing_since, first_seen_at, last_seen_at) VALUES (?, 1, ?, ?, ?, ?, ?)`,
					asset, fmt.Sprintf("f%d", asset), state, missing, rawTime, rawTime)
				mustExec(t, d, `INSERT INTO identifications (id, asset_id, status, tier, confidence, created_at) VALUES (?, ?, 'auto', 'matched', 1, ?)`, asset, asset, rawTime)
				mustExec(t, d, `INSERT INTO asset_episodes (asset_id, episode_id, identification_id) VALUES (?, ?, ?)`, asset, episode, asset)
				if n > 1 { // one file that holds two episodes counts once
					mustExec(t, d, `INSERT INTO asset_episodes (asset_id, episode_id, identification_id) VALUES (?, ?, ?)`, asset, episode-1, asset)
				}
			}
		}
		if id%3 != 0 {
			mustExec(t, d, `INSERT INTO ownership_conflicts (anime_id, anidb_aid, storage_root_id, show_folder, via_aid, relation, detected_at) VALUES (?, ?, 2, 's', 1, ?, ?)`,
				id, 1000+id, []string{"same", "franchise"}[id%2], rawTime)
		}
	}
	lib, err := h.rt.Store.R().ListLibraryAnime(h.ctx)
	h.must(err)
	want := map[float64]float64{}
	for _, a := range lib {
		want[float64(a.ID)] = float64(a.Assets)
	}
	for _, query := range []string{"", "relation=same&", "relation=franchise&"} {
		all := items(h.want(h.do("GET", "/ownership/conflicts?"+query+"limit=500", nil), 200))
		counted := 0
		for _, limit := range []int{1, 4, 500} {
			var paged []map[string]any
			for offset := 0; ; offset += limit {
				page := items(h.want(h.do("GET", fmt.Sprintf("/ownership/conflicts?%slimit=%d&offset=%d", query, limit, offset), nil), 200))
				if len(page) == 0 {
					break
				}
				paged = append(paged, page...)
			}
			if len(paged) != len(all) || len(all) == 0 {
				t.Fatalf("%q by %d: %d items, want %d", query, limit, len(paged), len(all))
			}
			for i, it := range paged {
				if it["anime_id"] != all[i]["anime_id"] {
					t.Errorf("%q by %d: item %d is anime %v, want %v", query, limit, i, it["anime_id"], all[i]["anime_id"])
				}
				if id := it["anime_id"].(float64); it["assets"] != want[id] {
					t.Errorf("%q by %d: anime %v has %v files, want %v", query, limit, id, it["assets"], want[id])
				} else if want[id] > 0 {
					counted++
				}
			}
		}
		if counted == 0 {
			t.Errorf("%q: no conflict has a file", query)
		}
	}

	// The count looks up the anime it is given and reads nothing else.
	if plan := queryPlan(t, d, namedQuery(t, "ownership.sql", "CountLibraryAssets"), 1); strings.Contains(plan, "SCAN") || !strings.Contains(plan, "SEARCH a USING") {
		t.Errorf("CountLibraryAssets:\n%s", plan)
	}
}
