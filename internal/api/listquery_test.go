package api

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/crowquillx/kura/internal/store/db"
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

// listFixture fills the database for the list routes: files in several
// storage roots, the same paths in different roots, every asset state,
// superseded identifications, files without a current one, a root without
// files, and reasons that are common, rare and gathered at the end of the
// path order.
func listFixture(t *testing.T, d *sql.DB, seed uint64, assets int) {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 7))
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for id, kind := range []string{"mount", "mount", "library", "mount", "reference"} {
		sentinel := ""
		if id == 1 {
			sentinel = "__all__"
		}
		mustExec(t, tx, `INSERT INTO storage_roots (id, name, kind, path, media_path, sentinel, created_at) VALUES (?1, ?2, ?3, '/' || ?2, '/' || ?2, ?4, ?5)`,
			id+1, fmt.Sprintf("root%d", id+1), kind, sentinel, rawTime)
	}
	states := []string{"available", "available", "available", "missing", "mount_unavailable", "retired"}
	statuses := []string{"auto", "auto", "auto", "review", "review", "confirmed", "rejected", "ignored"}
	reasons := []string{"", "", "", "ambiguous_episode", "positional_conflict", "Z", "é"}
	dirs := []string{"", "a/", "A/", "__all__/", "__all__/rel 1/", "__all__/rel%1/", "é/", "z/rel 1/"}
	ident := 0
	for i := range assets {
		// Two roots in turn hold the same path; root 4 has no file.
		root := []int{1, 2, 3}[i%3]
		rel := fmt.Sprintf("%sf%03d.mkv", dirs[(i/3)%len(dirs)], i/3)
		state, missing := states[rng.IntN(len(states))], any(nil)
		if state == "missing" {
			missing = rawTime
		}
		id := (i*7919)%assets + 1 // IDs do not follow the paths
		if assets%7919 == 0 {
			t.Fatal("choose another number of assets")
		}
		mustExec(t, tx, `INSERT INTO media_assets (id, storage_root_id, rel_path, size, state, missing_since, first_seen_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, root, rel, rng.IntN(5), state, missing, rawTime, rawTime)
		for n := rng.IntN(3); n >= 0; n-- {
			current := n == 0 && rng.IntN(10) > 0
			status, reason := statuses[rng.IntN(len(statuses))], reasons[rng.IntN(len(reasons))]
			if strings.HasPrefix(rel, "z/") {
				status, reason = "auto", "late"
			}
			tier := []string{"verified", "matched", "inferred"}[rng.IntN(3)]
			if status == "review" {
				tier = "weak"
			}
			ident++
			mustExec(t, tx, `INSERT INTO identifications (id, asset_id, status, tier, confidence, reason, current, created_at) VALUES (?, ?, ?, ?, 0.5, ?, ?, ?)`,
				(ident*7907)%104729+1, id, status, tier, reason, current, rawTime)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func scanIDs(t testing.TB, d *sql.DB, query string, args ...any) []int64 {
	t.Helper()
	rows, err := d.Query(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func itemIDs(r response) []int64 {
	ids := []int64{}
	for _, it := range items(r) {
		ids = append(ids, int64(it["id"].(float64)))
	}
	return ids
}

// TestAssetListTotals: the total of the asset list is what the count over
// all three tables gave, for every combination of filters.
func TestAssetListTotals(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.setupAndLogin()
	d := h.rawDB()
	listFixture(t, d, 3, 300)
	matched := 0
	for _, state := range []string{"", "available", "missing", "mount_unavailable", "retired"} {
		for _, status := range []string{"", "auto", "review", "confirmed", "rejected", "ignored"} {
			for _, root := range []string{"", "1", "3", "4", "99"} {
				for _, q := range []string{"", "f0", "rel%", "nothing"} {
					// The rule before: count over the joins of the page query.
					want := scanIDs(t, d, `SELECT a.id FROM media_assets a JOIN storage_roots r ON r.id = a.storage_root_id
						LEFT JOIN identifications i ON i.asset_id = a.id AND i.current = 1
						WHERE (?1 = '' OR a.state = ?1) AND (?2 = '' OR i.status = ?2) AND (?3 = '' OR a.storage_root_id = CAST(?3 AS INTEGER))
						AND (?4 = '' OR a.rel_path LIKE ?5 ESCAPE '\') ORDER BY a.id`, state, status, root, q, "%"+likeEscape(q)+"%")
					v := url.Values{"limit": {"500"}}
					for k, s := range map[string]string{"state": state, "status": status, "root_id": root, "q": q} {
						if s != "" {
							v.Set(k, s)
						}
					}
					r := h.want(h.do("GET", "/assets?"+v.Encode(), nil), 200)
					if r.Body["total"] != float64(len(want)) || !slices.Equal(itemIDs(r), want) {
						t.Errorf("/assets?%s: total %v and %d items, want %d", v.Encode(), r.Body["total"], len(items(r)), len(want))
					}
					if len(want) > 0 && len(want) < 300 {
						matched++
					}
				}
			}
		}
	}
	if matched < 100 {
		t.Errorf("only %d combinations matched some files", matched)
	}

	// Without a status filter the count reads one index of one table.
	for _, cond := range []string{"1=1", "1=1 AND a.state = 'available'", "1=1 AND a.storage_root_id = 1", `1=1 AND a.rel_path LIKE '%f0%' ESCAPE '\'`} {
		if plan := queryPlan(t, d, assetCount(false, true)+cond); strings.Contains(plan, "\n") || !strings.Contains(plan, "a USING COVERING INDEX") {
			t.Errorf("count of assets where %s:\n%s", cond, plan)
		}
	}
	if plan := queryPlan(t, d, assetCount(true, false)+"1=1 AND i.status = 'review'"); strings.Contains(plan, "\n") || !strings.Contains(plan, "SEARCH i USING COVERING INDEX") {
		t.Errorf("count of assets by status:\n%s", plan)
	}
	if plan := queryPlan(t, d, assetCount(true, true)+"1=1 AND i.status = 'review' AND a.state = 'available'"); strings.Contains(plan, "SCAN") {
		t.Errorf("count of assets by status and state:\n%s", plan)
	}
}

// TestIdentificationCounts: the counts by status and tier are those of a
// plain GROUP BY, in its order, and the files are not sorted to get them.
func TestIdentificationCounts(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	d := h.rawDB()
	got, err := h.rt.Store.R().CountIdentificationsByStatusTier(h.ctx)
	h.must(err)
	if len(got) != 0 {
		t.Fatalf("counts of an empty library: %v", got)
	}
	listFixture(t, d, 5, 300)
	got, err = h.rt.Store.R().CountIdentificationsByStatusTier(h.ctx)
	h.must(err)
	rows, err := d.Query(`SELECT status, tier, COUNT(*) FROM identifications WHERE current = 1 GROUP BY status, tier ORDER BY status, tier`)
	h.must(err)
	defer rows.Close()
	want := []db.CountIdentificationsByStatusTierRow{}
	for rows.Next() {
		var r db.CountIdentificationsByStatusTierRow
		h.must(rows.Scan(&r.Status, &r.Tier, &r.N))
		want = append(want, r)
	}
	h.must(rows.Err())
	if len(want) < 8 || !slices.Equal(got, want) {
		t.Errorf("counts: %v\nwant %v", got, want)
	}
	inner, _, _ := strings.Cut(queryPlan(t, d, namedQuery(t, "core.sql", "CountIdentificationsByStatusTier")), "SCAN (subquery")
	if !strings.Contains(inner, "USING COVERING INDEX identifications_status") || strings.Contains(inner, "TEMP B-TREE") {
		t.Errorf("CountIdentificationsByStatusTier sorts the files:\n%s", inner)
	}
}

// identListBefore is the rule the identification list is held to: one
// query that joins, filters, sorts and cuts.
func identListBefore(t testing.TB, d *sql.DB, cond string, args []any, after *identCursor, skip, limit int) []int64 {
	t.Helper()
	query := `SELECT i.id FROM identifications i JOIN media_assets a ON a.id = i.asset_id JOIN storage_roots r ON r.id = a.storage_root_id WHERE ` + cond
	args = append([]any(nil), args...)
	if after != nil {
		query, skip = query+` AND (i.reason, a.rel_path, i.id) > (?, ?, ?)`, 0
		args = append(args, after.Reason, after.RelPath, after.ID)
	}
	return scanIDs(t, d, query+` ORDER BY i.reason, a.rel_path, i.id LIMIT ? OFFSET ?`, append(args, limit, skip)...)
}

func identCursorAt(t testing.TB, d *sql.DB, id int64) *identCursor {
	t.Helper()
	c := identCursor{ID: id}
	if err := d.QueryRow(`SELECT i.reason, a.rel_path FROM identifications i JOIN media_assets a ON a.id = i.asset_id WHERE i.id = ?`, id).Scan(&c.Reason, &c.RelPath); err != nil {
		t.Fatal(err)
	}
	return &c
}

func encodeCursor(c *identCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// TestIdentificationListPages: total, items, order and next_cursor of GET
// /identifications are those of the one-query rule, for every combination
// of filters, by offset and by cursor.
func TestIdentificationListPages(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	h.setupAndLogin()
	d := h.rawDB()
	check := func(name string, v url.Values, cond string, args []any, after *identCursor, skip, limit int) *identCursor {
		t.Helper()
		v = maps.Clone(v)
		v.Set("limit", fmt.Sprint(limit))
		if skip > 0 {
			v.Set("offset", fmt.Sprint(skip))
		}
		if after != nil {
			v.Set("cursor", encodeCursor(after))
		}
		want := identListBefore(t, d, cond, args, after, skip, limit+1)
		var next *identCursor
		var wantNext any
		if len(want) > limit {
			want = want[:limit]
			next = identCursorAt(t, d, want[limit-1])
			wantNext = encodeCursor(next)
		}
		total := len(identListBefore(t, d, cond, args, nil, 0, -1))
		r := h.want(h.do("GET", "/identifications?"+v.Encode(), nil), 200)
		if got := itemIDs(r); !slices.Equal(got, want) || r.Body["total"] != float64(total) || r.Body["next_cursor"] != wantNext {
			t.Errorf("%s: /identifications?%s:\n got %v total %v next %v\nwant %v total %d next %v", name, v.Encode(), got, r.Body["total"], r.Body["next_cursor"], want, total, wantNext)
		}
		return next
	}
	check("empty library", url.Values{}, "i.current = 1", nil, nil, 0, 5)
	check("empty library, by offset", url.Values{}, "i.current = 1", nil, nil, 7, 5)
	listFixture(t, d, 11, 360)

	nonEmpty := 0
	for _, status := range []string{"", "auto", "review", "confirmed", "rejected", "ignored"} {
		for _, reason := range []string{"", "ambiguous_episode", "late", "none"} {
			for _, tier := range []string{"", "matched", "weak"} {
				for _, root := range []string{"", "1", "4"} {
					for _, folder := range []string{"", "rel 1"} {
						if root != "" && folder != "" && status != "" {
							continue // the two keep the query they had
						}
						v, cond, args := url.Values{}, "i.current = 1", []any(nil)
						for _, f := range []struct{ key, cond, value string }{{"status", "i.status = ?", status}, {"reason", "i.reason = ?", reason}, {"tier", "i.tier = ?", tier},
							{"root_id", "a.storage_root_id = CAST(? AS INTEGER)", root},
							{"release_folder", `r.kind = 'mount' AND (rtrim(a.rel_path, replace(a.rel_path, '/', '')) LIKE '%' || ? || '/')`, folder}} {
							if f.value != "" {
								v.Set(f.key, f.value)
								cond, args = cond+" AND "+f.cond, append(args, f.value)
							}
						}
						n := len(identListBefore(t, d, cond, args, nil, 0, -1))
						if n > 0 {
							nonEmpty++
						}
						for _, skip := range []int{0, 1, n / 2, n - 3, n - 1, n, n + 1, 10_000_000} {
							if skip >= 0 {
								check("offset", v, cond, args, nil, skip, 3)
							}
						}
						// By cursor from the start to the end.
						limit := n/6 + 1
						for after, pages := check("first", v, cond, args, nil, 0, limit), 0; after != nil && pages < 20; pages++ {
							after = check("cursor", v, cond, args, after, 0, limit)
						}
					}
				}
			}
		}
	}
	if nonEmpty < 40 {
		t.Errorf("only %d combinations matched anything", nonEmpty)
	}
	// A cursor names a place, not a row: between two reasons, at a path no
	// file has, after the last item, and together with an offset.
	for _, c := range []*identCursor{{"", "", 1}, {"", "a/f1", 1}, {"b", "x", 5}, {"ambiguous_episode", "~", 1}, {"late", "z/rel 1/f007.mkv", 1}, {"é", "zz", 9}, {"zz", "", 1}} {
		check("place", url.Values{}, "i.current = 1", nil, c, 0, 5)
		check("place and offset", url.Values{"status": {"auto"}}, "i.current = 1 AND i.status = 'auto'", nil, c, 4, 5)
	}

	// Rows that change between two pages: the page after the cursor is what
	// the rule gives for the library as it is then.
	rng := rand.New(rand.NewPCG(4, 4))
	auto, cond := url.Values{"status": {"auto"}}, "i.current = 1 AND i.status = 'auto'"
	after := check("changing", auto, cond, nil, nil, 0, 9)
	for pages := 0; after != nil && pages < 40; pages++ {
		mustExec(t, d, `UPDATE identifications SET status = 'confirmed' WHERE id = ?`, after.ID) // the row of the cursor leaves
		for range 3 {
			mustExec(t, d, `UPDATE identifications SET status = 'auto', tier = 'matched', reason = ? WHERE current = 1 AND asset_id = ?`, []string{"", "late"}[rng.IntN(2)], 1+rng.IntN(360))
			mustExec(t, d, `UPDATE media_assets SET state = 'retired', missing_since = NULL WHERE id = ?`, 1+rng.IntN(360))
			mustExec(t, d, `UPDATE media_assets SET rel_path = 'b/' || rel_path WHERE id = ?`, 1+rng.IntN(360))
		}
		after = check("changing", auto, cond, nil, after, 0, 9)
	}
}

// TestIdentPagerWays: a page read along the paths and a page that was
// sorted are the same page, and a walk never answers with one it is not
// sure of. This is where the two ways are compared directly: which one a
// request takes depends on how many files share its reason.
func TestIdentPagerWays(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	d := h.rawDB()
	listFixture(t, d, 23, 360)
	tx, err := h.rt.Store.ReadDB().BeginTx(h.ctx, &sql.TxOptions{ReadOnly: true})
	h.must(err)
	defer func() { _ = tx.Rollback() }()
	roots, err := queryIDs(h.ctx, tx, identRootsSQL)
	h.must(err)
	if !slices.Equal(roots, []int64{1, 2, 3}) {
		t.Fatalf("roots that hold files: %v", roots)
	}
	walked, unsure := 0, 0
	for _, status := range []string{"", "auto", "review"} {
		l := identPager{tx: tx, cond: "i.current = 1"}
		if status != "" {
			l.cond, l.args = l.cond+" AND i.status = ?", []any{status}
		}
		for _, reason := range []string{"", "late", "Z", "none"} {
			cond, args := l.cond+" AND i.reason = ?", append(slices.Clone(l.args), reason)
			all := identListBefore(t, d, cond, args, nil, 0, -1)
			var cursors []*identCursor
			for i := 0; i < len(all); i += 5 {
				cursors = append(cursors, identCursorAt(t, d, all[i]))
			}
			for _, from := range append(cursors, nil) {
				for _, skip := range []int{0, 1, len(all) / 2, len(all)} {
					if from != nil && skip > 0 {
						continue
					}
					for _, want := range []int{1, 7, 500} {
						rule := identListBefore(t, d, cond, args, from, skip, want)
						got, err := l.sorted(h.ctx, reason, from, skip, want)
						h.must(err)
						if !slices.Equal(got, rule) {
							t.Fatalf("sorted %q %q %v skip %d want %d: %v, want %v", status, reason, from, skip, want, got, rule)
						}
						for _, budget := range []int{0, 1, 2, 3, 20, 100, 1000} {
							got, done, err := l.walk(h.ctx, roots, reason, from, skip, want, budget)
							h.must(err)
							switch {
							case done && !slices.Equal(got, rule):
								t.Fatalf("walk %q %q %v skip %d want %d budget %d: %v, want %v", status, reason, from, skip, want, budget, got, rule)
							case done:
								walked++
							case budget == 1000:
								t.Fatalf("a walk of every file is not done")
							default:
								unsure++
							}
						}
					}
				}
			}
		}
	}
	if walked < 500 || unsure < 500 {
		t.Errorf("%d walks done, %d not: the test does not cover both", walked, unsure)
	}
}

// TestIdentPagerPlans: the queries of the pager use the indexes they were
// written for. A walk that sorts, or that reads identifications by status,
// costs more than the query it replaced.
func TestIdentPagerPlans(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	d := h.rawDB()
	listFixture(t, d, 29, 300)
	from, end := &identCursor{Reason: "", RelPath: "a", ID: 1}, "z"
	for _, status := range []string{"", "auto"} {
		l := identPager{cond: "i.current = 1"}
		if status != "" {
			l.cond, l.args = l.cond+" AND i.status = ?", []any{status}
		}
		groups := queryPlan(t, d, strings.Replace(identGroupsSQL, "%cond", l.cond, 1), l.args...)
		if inner, _, _ := strings.Cut(groups, "SCAN (subquery"); !strings.Contains(inner, "USING COVERING INDEX identifications_status") || strings.Contains(inner, "TEMP B-TREE") ||
			strings.Contains(groups, "media_assets") {
			t.Errorf("reasons with status %q:\n%s", status, groups)
		}
		for _, roots := range [][]int64{{1}, {1, 2, 3}} {
			for _, c := range []*identCursor{nil, from} {
				query, args := walkEndSQL(roots, c)
				if plan := queryPlan(t, d, query, append(args, 10)...); strings.Contains(plan, "TEMP B-TREE") || strings.Count(plan, "SEARCH a USING COVERING INDEX") != len(roots) {
					t.Errorf("end of the walk over %v from %v:\n%s", roots, c, plan)
				}
				for _, e := range []*string{nil, &end} {
					query, args := l.walkSQL(roots, "", c, e)
					if plan := queryPlan(t, d, query, append(args, 10, 0)...); strings.Contains(plan, "TEMP B-TREE") || strings.Contains(plan, "SCAN") ||
						strings.Count(plan, "SEARCH a USING COVERING INDEX sqlite_autoindex_media_assets_1") != len(roots) ||
						strings.Count(plan, "SEARCH i USING INDEX identifications_current (asset_id=?)") != len(roots) {
						t.Errorf("walk over %v with status %q from %v to %v:\n%s", roots, status, c, e, plan)
					}
				}
			}
		}
	}
}
