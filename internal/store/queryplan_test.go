package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/store/db"
)

// recorder keeps the text of the last single-row query sent through it.
type recorder struct {
	db.DBTX
	query string
}

func (r *recorder) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	r.query = query
	return r.DBTX.QueryRowContext(ctx, query, args...)
}

func (r *recorder) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.query = query
	return r.DBTX.QueryContext(ctx, query, args...)
}

// TestListsOfSomeRowsSearch: the queries that take a JSON list of keys are
// what a page reads its metadata with. None may read a whole table.
func TestListsOfSomeRowsSearch(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	for name, list := range map[string]func(*db.Queries) error{
		"ListAniListMediaIn":       func(q *db.Queries) error { _, err := q.ListAniListMediaIn(ctx, "[1]"); return err },
		"ListAniZipCacheIn":        func(q *db.Queries) error { _, err := q.ListAniZipCacheIn(ctx, "[1]"); return err },
		"ListMetadataStateIn":      func(q *db.Queries) error { _, err := q.ListMetadataStateIn(ctx, "[1]"); return err },
		"ListTMDBSeriesIn":         func(q *db.Queries) error { _, err := q.ListTMDBSeriesIn(ctx, "[1]"); return err },
		"ListCachedImageURLsIn":    func(q *db.Queries) error { _, err := q.ListCachedImageURLsIn(ctx, "[1]"); return err },
		"ListAniDBAnimeIn":         func(q *db.Queries) error { _, err := q.ListAniDBAnimeIn(ctx, "[1]"); return err },
		"ListAniDBTitlesIn":        func(q *db.Queries) error { _, err := q.ListAniDBTitlesIn(ctx, "[1]"); return err },
		"ListAniDBEpisodesIn":      func(q *db.Queries) error { _, err := q.ListAniDBEpisodesIn(ctx, "[1]"); return err },
		"ListAniDBEpisodeTitlesIn": func(q *db.Queries) error { _, err := q.ListAniDBEpisodeTitlesIn(ctx, "[1]"); return err },
	} {
		rec := &recorder{DBTX: s.w}
		if err := list(db.New(rec)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		rows, err := s.w.QueryContext(ctx, "EXPLAIN QUERY PLAN "+rec.query, "[1]")
		if err != nil {
			t.Fatal(err)
		}
		searches := 0
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(detail, "SEARCH ") {
				searches++
			}
			if strings.HasPrefix(detail, "SCAN ") && !strings.HasPrefix(detail, "SCAN json_each") {
				t.Errorf("%s: %s", name, detail)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if searches == 0 {
			t.Errorf("%s searches nothing", name)
		}
	}
}

// TestLookupsUsePartialIndexes: SQLite uses a partial index only for a query
// that implies the index's condition. These lookups are repeated (one per
// search result, one per playback report), so none may read its whole table.
func TestLookupsUsePartialIndexes(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	for index, lookup := range map[string]func(*db.Queries) error{
		"acquisitions_live_hash": func(q *db.Queries) error {
			_, err := q.GetLiveAcquisitionByHash(ctx, "x")
			return err
		},
		"presentation_shows_synthetic_imdb": func(q *db.Queries) error {
			_, err := q.GetPresentationShowBySyntheticIMDb(ctx, "x")
			return err
		},
	} {
		rec := &recorder{DBTX: s.w}
		if err := lookup(db.New(rec)); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s: %v", index, err)
		}
		rows, err := s.w.QueryContext(ctx, "EXPLAIN QUERY PLAN "+rec.query, "x")
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if len(plan) != 1 || !strings.HasPrefix(plan[0], "SEARCH ") || !strings.Contains(plan[0], "USING INDEX "+index+" ") {
			t.Errorf("plan %q does not search %s", plan, index)
		}
	}
}

// TestLiveAcquisitionByHash compares the lookup with the rule applied to
// every row: the one acquisition with that hash whose state is not final.
// Acquisitions without a hash (usenet) are many and never found.
func TestLiveAcquisitionByHash(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	states := []string{"pending", "searching", "submitted", "processing", "available", "not_cached", "failed", "temporarily_unavailable",
		"mount_unavailable", "auth_failure", "permanently_removed", "replacement_pending", "retired"}
	final := map[string]bool{"failed": true, "retired": true, "permanently_removed": true}
	hashes := []string{"", "unknown"}
	add := func(hash, state string) {
		t.Helper()
		if _, err := s.w.ExecContext(ctx, `INSERT INTO acquisitions (anidb_aid, ownership, state, protocol, info_hash, title, created_at, updated_at)
			VALUES (1, 'managed', ?, 'torrent', ?, 't', '', '')`, state, hash); err != nil {
			t.Fatal(err)
		}
	}
	for i, state := range states {
		add("", state)
		// The hash alone, and after final acquisitions of the same release.
		alone, again := fmt.Sprintf("alone%d", i), fmt.Sprintf("again%d", i)
		add(alone, state)
		add(again, "failed")
		add(again, "retired")
		add(again, state)
		hashes = append(hashes, alone, again, strings.ToUpper(alone))
	}
	all, err := s.Q().ListAcquisitions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range hashes {
		var want int64
		for _, a := range all {
			if hash != "" && a.InfoHash == hash && !final[a.State] {
				want = a.ID
			}
		}
		got, err := s.Q().GetLiveAcquisitionByHash(ctx, hash)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		if got.ID != want || (want == 0) != errors.Is(err, sql.ErrNoRows) {
			t.Errorf("hash %q: acquisition %d (%v), want %d", hash, got.ID, err, want)
		}
	}
}
