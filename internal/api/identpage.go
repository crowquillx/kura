package api

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// identPager finds the identifications of one page of GET /identifications
// in the list's order: reason, path, ID. It serves the filters that read
// identifications alone (status, reason, tier).
//
// Sorting every match costs as much for one page as for all of them, and
// most files of a library share one reason. Within a reason the order is
// that of the paths, which the index on (storage_root_id, rel_path) has for
// each storage root. So a page of a common reason is read along that index,
// and a page of a rare one, for which most files read would be in vain, is
// sorted. Both give the same rows.
//
// tx is one read transaction: the pager asks several questions, and the
// answers have to be about the same state.
type identPager struct {
	tx *sql.Tx
	// cond is a condition on identifications i that includes i.current = 1.
	cond string
	args []any
}

// identGroup is a reason and how many matches have it.
type identGroup struct {
	reason string
	n      int
}

const identGroupsSQL = `SELECT reason, SUM(n) FROM (SELECT i.status, i.reason, COUNT(*) AS n FROM identifications i WHERE %cond GROUP BY i.status, i.reason)
	GROUP BY reason ORDER BY reason`

// groups returns the reasons of all matches in the list's order, and the
// number of matches. It reads the index identifications_status alone.
func (l identPager) groups(ctx context.Context) ([]identGroup, int, error) {
	rows, err := l.tx.QueryContext(ctx, strings.Replace(identGroupsSQL, "%cond", l.cond, 1), l.args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []identGroup
	total := 0
	for rows.Next() {
		var g identGroup
		if err := rows.Scan(&g.reason, &g.n); err != nil {
			return nil, 0, err
		}
		out, total = append(out, g), total+g.n
	}
	return out, total, rows.Err()
}

// page returns the IDs of at most limit matches: those after the cursor, or
// those after the first skip matches when after is nil.
func (l identPager) page(ctx context.Context, groups []identGroup, after *identCursor, skip, limit int) ([]int64, error) {
	// The highest ID stands for the number of files. It only decides which
	// way a page is read, never what is on it.
	var files int
	if err := l.tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM media_assets`).Scan(&files); err != nil {
		return nil, err
	}
	var roots []int64
	ids := []int64{}
	for _, g := range groups {
		if len(ids) == limit {
			break
		}
		var from *identCursor
		if after != nil {
			if g.reason < after.Reason {
				continue
			}
			if g.reason == after.Reason {
				from = after
			}
		}
		if skip >= g.n {
			skip -= g.n
			continue
		}
		want := min(limit-len(ids), g.n-skip)
		var (
			got  []int64
			done bool
			err  error
		)
		// The walk reads two rows a file, as the sort does a match. It may
		// read half as many files as the sort has matches, so that a guess
		// that proves wrong costs half a sort more and not the library.
		if budget := g.n / 2; (skip+want)*files/g.n <= budget {
			if roots == nil {
				if roots, err = queryIDs(ctx, l.tx, identRootsSQL); err != nil {
					return nil, err
				}
			}
			if len(roots) <= maxWalkRoots {
				if got, done, err = l.walk(ctx, roots, g.reason, from, skip, want, budget); err != nil {
					return nil, err
				}
			}
		}
		if !done {
			if got, err = l.sorted(ctx, g.reason, from, skip, want); err != nil {
				return nil, err
			}
		}
		ids, skip = append(ids, got...), 0
	}
	return ids, nil
}

// maxWalkRoots is how many storage roots a walk merges. SQLite refuses a
// compound query of more than 500 parts.
const maxWalkRoots = 50

// identRootsSQL: the storage roots that hold files.
const identRootsSQL = `SELECT r.id FROM storage_roots r WHERE EXISTS (SELECT 1 FROM media_assets a WHERE a.storage_root_id = r.id) ORDER BY r.id`

// walk reads the matches of one reason along the paths of every root, and at
// most about budget files. done is false when those did not hold the page.
func (l identPager) walk(ctx context.Context, roots []int64, reason string, from *identCursor, skip, want, budget int) (ids []int64, done bool, err error) {
	// The path that ends the walk. The same path can be in several roots, so
	// the walk stops before a path and not after a number of files: every
	// match it did not read then comes after every one it did.
	var end *string
	query, args := walkEndSQL(roots, from)
	var path string
	switch err := l.tx.QueryRowContext(ctx, query, append(args, budget)...).Scan(&path); {
	case err == nil:
		end = &path
	case !errors.Is(err, sql.ErrNoRows): // no row: fewer files are left than the budget
		return nil, false, err
	}
	query, args = l.walkSQL(roots, reason, from, end)
	if ids, err = queryIDs(ctx, l.tx, query, append(args, want, skip)...); err != nil {
		return nil, false, err
	}
	return ids, end == nil || len(ids) == want, nil
}

func walkEndSQL(roots []int64, from *identCursor) (string, []any) {
	var arms []string
	var args []any
	for _, root := range roots {
		arm := `SELECT a.rel_path AS rel_path FROM media_assets a WHERE a.storage_root_id = ?`
		args = append(args, root)
		if from != nil {
			arm += ` AND a.rel_path >= ?`
			args = append(args, from.RelPath)
		}
		arms = append(arms, arm)
	}
	return strings.Join(arms, " UNION ALL ") + ` ORDER BY rel_path LIMIT 1 OFFSET ?`, args
}

func (l identPager) walkSQL(roots []int64, reason string, from *identCursor, end *string) (string, []any) {
	var arms []string
	var args []any
	for _, root := range roots {
		// CROSS JOIN keeps the files outside, in the order of their index.
		arm := `SELECT i.id AS id, a.rel_path AS rel_path FROM media_assets a CROSS JOIN identifications i ON i.asset_id = a.id
			WHERE a.storage_root_id = ? AND ` + l.cond + ` AND i.reason = ?`
		args = append(append(append(args, root), l.args...), reason)
		if from != nil {
			arm += ` AND a.rel_path >= ? AND (a.rel_path, i.id) > (?, ?)`
			args = append(args, from.RelPath, from.RelPath, from.ID)
		}
		if end != nil {
			arm += ` AND a.rel_path < ?`
			args = append(args, *end)
		}
		arms = append(arms, arm)
	}
	// SQLite merges the parts of a compound query that is ordered itself. It
	// would sort one that stands in a FROM, so the path is a result column.
	return strings.Join(arms, " UNION ALL ") + ` ORDER BY rel_path, id LIMIT ? OFFSET ?`, args
}

// sorted reads every match of one reason and sorts it.
func (l identPager) sorted(ctx context.Context, reason string, from *identCursor, skip, want int) ([]int64, error) {
	query := `SELECT i.id FROM identifications i CROSS JOIN media_assets a ON a.id = i.asset_id WHERE ` + l.cond + ` AND i.reason = ?`
	args := append(append([]any(nil), l.args...), reason)
	if from != nil {
		query += ` AND (a.rel_path, i.id) > (?, ?)`
		args = append(args, from.RelPath, from.ID)
	}
	return queryIDs(ctx, l.tx, query+` ORDER BY a.rel_path, i.id LIMIT ? OFFSET ?`, append(args, want, skip)...)
}

// queryIDs reads the first column of a query. The walk's has the path too.
func queryIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var id int64
	dst := []any{&id}
	for range cols[1:] {
		dst = append(dst, new(sql.RawBytes))
	}
	ids := []int64{}
	for rows.Next() {
		if err := rows.Scan(dst...); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
