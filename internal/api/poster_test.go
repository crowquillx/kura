package api

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/crowquillx/kura/internal/artwork"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestAnimeLookupsReadOneRow covers the routes that need only an anime's row:
// they answer unknown, provisional and retired anime as animeByID did, and
// they still answer when the tables animeByID adds up cannot be read. That
// is the guard: a poster that reads the library's files or the review queue
// again fails here, whatever the machine's speed.
func TestAnimeLookupsReadOneRow(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	held := int64(items(h.want(h.do("GET", "/anime", nil), 200))[0]["id"].(float64))

	raw, err := sql.Open("sqlite", h.rt.Store.Path())
	h.must(err)
	t.Cleanup(func() { raw.Close() })
	raw.SetMaxOpenConns(1)
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := raw.ExecContext(h.ctx, q, args...)
		h.must(err)
		id, _ := res.LastInsertId()
		return id
	}
	exec(`PRAGMA busy_timeout = 10000`)
	const at = "2026-12-01T00:00:00.000Z"
	provisional := exec(`INSERT INTO anime (provisional, main_title, created_at, updated_at) VALUES (1, 'Unknown Show', ?1, ?1)`, at)
	bare := exec(`INSERT INTO anime (anidb_aid, main_title, created_at, updated_at) VALUES (999901, 'No Files', ?1, ?1)`, at)

	// The held anime has a poster in the image cache.
	var aid int64
	h.must(raw.QueryRowContext(h.ctx, `SELECT anidb_aid FROM anime WHERE id = ?`, held).Scan(&aid))
	const poster = "https://images.example/poster.jpg"
	exec(`INSERT INTO anizip_cache (aid, fetched_at, body) VALUES (?, ?, ?)
		ON CONFLICT (aid) DO UPDATE SET body = excluded.body`, aid, at, `{"images":[{"coverType":"Poster","url":"`+poster+`"}],"episodes":{}}`)
	exec(`INSERT INTO metadata_images (url, aid, kind, state, ext, size, created_at, updated_at) VALUES (?1, ?2, 'poster', 'ok', 'jpg', ?3, ?4, ?4)`,
		poster, aid, len(testfakes.TinyJPEG), at)
	dir := filepath.Join(h.dir, "images")
	h.must(os.MkdirAll(dir, 0o755))
	h.must(os.WriteFile(artwork.New(artwork.Config{Dir: dir}).Path(poster, "jpg"), testfakes.TinyJPEG, 0o600))

	ids := []int64{held, provisional, bare, 999999}
	// check compares the routes with the old rule, given as the status and
	// code animeByID leads to.
	type answer struct {
		status int
		code   string
	}
	old := map[int64]answer{}
	oldRule := func(id int64) answer {
		a, err := h.srv.animeByID(h.ctx, id)
		var e *Error
		switch {
		case errors.As(err, &e):
			return answer{e.Status, e.Code}
		case err != nil:
			t.Fatal(err)
		case !a.row.AnidbAid.Valid:
			return answer{409, "provisional_anime"}
		}
		return answer{status: 200}
	}
	check := func(when string) {
		t.Helper()
		for _, id := range ids {
			want := old[id]
			if r := h.do("GET", fmt.Sprintf("/anime/%d/related", id), nil); r.Status != want.status || r.errCode() != want.code {
				t.Errorf("%s: related of anime %d: %d %q, want %v", when, id, r.Status, r.errCode(), want)
			}
			if id != held && want.status == 200 {
				want = answer{404, "not_found"} // known, but no poster
			}
			if r := h.do("GET", fmt.Sprintf("/anime/%d/poster", id), nil); r.Status != want.status || r.errCode() != want.code {
				t.Errorf("%s: poster of anime %d: %d %q, want %v", when, id, r.Status, r.errCode(), want)
			}
			// The history also answers for a provisional anime.
			want = old[id]
			if want.status == 409 {
				want = answer{status: 200}
			}
			if r := h.do("GET", fmt.Sprintf("/anime/%d/history", id), nil); r.Status != want.status || r.errCode() != want.code {
				t.Errorf("%s: history of anime %d: %d %q, want %v", when, id, r.Status, r.errCode(), want)
			}
		}
	}
	for _, id := range ids {
		old[id] = oldRule(id)
	}
	if old[held].status != 200 || old[provisional].status != 409 || old[bare].status != 200 || old[999999].status != 404 {
		t.Fatalf("the old rule: %v", old)
	}
	check("as imported")

	exec(`UPDATE media_assets SET state = 'retired'`)
	for _, id := range ids {
		if got := oldRule(id); got != old[id] {
			t.Fatalf("anime %d with its files retired: %v, was %v", id, got, old[id])
		}
	}
	check("files retired")

	exec(`ALTER TABLE asset_episodes RENAME TO asset_episodes_away`)
	exec(`ALTER TABLE identification_evidence RENAME TO identification_evidence_away`)
	if _, err := h.srv.animeByID(h.ctx, held); err == nil {
		t.Fatal("animeByID no longer reads the tables this test takes away: the guard proves nothing")
	}
	check("without the aggregate tables")
}
