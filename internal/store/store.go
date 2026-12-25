// Package store is Kura's SQLite database: migrations, the sqlc-generated
// queries (package db), the publisher's journal and owned manifest, the job
// queue and the event log.
//
// The database runs in WAL mode with foreign keys on. All writes go through
// one connection; reads use a separate pool.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/crowquillx/kura/internal/store/db"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// TimeLayout is the timestamp format used in every column: RFC 3339, UTC,
// fixed millisecond width, so text comparison orders by time.
const TimeLayout = "2006-01-02T15:04:05.000Z"

// FormatTime renders t for storage.
func FormatTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

// ParseTime reads a stored timestamp.
func ParseTime(s string) (time.Time, error) { return time.Parse(time.RFC3339Nano, s) }

// Store is an open database.
type Store struct {
	w, r, k *sql.DB
	q       *db.Queries // prepared on the writer
	rq      *db.Queries
	kq      *db.Queries
	path    string
	// walLimit is the size of the write-ahead log at which trimWAL acts.
	walLimit int64
	walNext  atomic.Int64 // when trimWAL may try again, Unix ms
	// Clock returns the current time; tests replace it.
	Clock func() time.Time
}

func dsn(path string, readOnly bool) string {
	v := url.Values{}
	v.Add("_pragma", "busy_timeout(10000)")
	v.Add("_pragma", "journal_mode(WAL)")
	v.Add("_pragma", "foreign_keys(1)")
	v.Add("_pragma", "synchronous(NORMAL)")
	if readOnly {
		v.Add("_pragma", "query_only(1)")
	} else {
		v.Add("_txlock", "immediate")
	}
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?" + v.Encode()
}

// Open opens (creating if needed) the database at path and applies pending
// migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	s := &Store{w: w, path: path, walLimit: 64 << 20, Clock: time.Now}
	if err := w.PingContext(ctx); err != nil {
		w.Close()
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	if _, err := s.Migrate(ctx); err != nil {
		w.Close()
		return nil, err
	}
	if s.q, err = db.Prepare(ctx, w); err != nil {
		w.Close()
		return nil, fmt.Errorf("store: prepare: %w", err)
	}
	r, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	s.r, s.rq = r, db.New(r)
	k, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		r.Close()
		w.Close()
		return nil, err
	}
	k.SetMaxOpenConns(2)
	s.k, s.kq = k, db.New(k)
	return s, nil
}

// Close closes both connection pools.
func (s *Store) Close() error {
	var errs []error
	if s.q != nil {
		errs = append(errs, s.q.Close())
	}
	if s.r != nil {
		errs = append(errs, s.r.Close())
	}
	if s.k != nil {
		errs = append(errs, s.k.Close())
	}
	errs = append(errs, s.w.Close())
	return errors.Join(errs...)
}

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// Now returns the store's clock as a stored timestamp.
func (s *Store) Now() string { return FormatTime(s.Clock()) }

// Q returns the queries bound to the single writer connection (autocommit).
func (s *Store) Q() *db.Queries { return s.q }

// R returns the queries bound to the read pool. A read does not wait for a
// write transaction, and does not see one that has not committed. It sees
// every write that was committed before it started, so a caller that writes
// and then reads finds its own write. A read that decides what to write
// belongs on Q or inside Tx.
func (s *Store) R() *db.Queries { return s.rq }

// Keyed returns the queries bound to a second, small read pool that is kept
// for lookups of a row or two by key: the session or API key of a request,
// a user, a setting. Slow list queries fill the pool of R; they cannot
// make these wait. Never run a list or a report on it.
func (s *Store) Keyed() *db.Queries { return s.kq }

// Ping reads from the database without waiting for a write transaction or
// for the queries of the read pool.
func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.k.QueryRowContext(ctx, `SELECT 1`).Scan(&one)
}

// ReadDB returns the read pool for hand-written list queries whose filters
// and ordering are chosen per request. It cannot write.
func (s *Store) ReadDB() *sql.DB { return s.r }

// Tx runs fn in one write transaction. It commits when fn returns nil and
// rolls back otherwise.
func (s *Store) Tx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(s.q.WithTx(tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.trimWAL(ctx)
	return nil
}

// trimWAL empties the write-ahead log once it is past its limit. SQLite
// starts the log again by itself only at a moment when no read uses it, and
// list reads that overlap without a gap leave no such moment: the log then
// grows with every write. Here the writer is kept, so that nothing is added,
// until the reads under way have ended; the ones that start meanwhile soon
// read from the main file alone, which does not hold this up. It takes at
// most a second and is tried at most every ten, so that writes go on; past
// four times the limit it may take ten seconds.
func (s *Store) trimWAL(ctx context.Context) {
	st, err := os.Stat(s.path + "-wal")
	if err != nil || st.Size() < s.walLimit {
		return
	}
	start := time.Now()
	now, next := start.UnixMilli(), s.walNext.Load()
	if now < next || !s.walNext.CompareAndSwap(next, now+10_000) {
		return
	}
	// The transaction is committed: nothing here is its error, and a caller
	// that has gone away does not stop it.
	ctx = context.WithoutCancel(ctx)
	c, err := s.w.Conn(ctx)
	if err != nil {
		return
	}
	defer c.Close()
	most := time.Second
	if st.Size() >= 4*s.walLimit {
		most = 10 * time.Second
	}
	// Many short attempts: one that waits long can keep waiting for a place
	// in the log that new reads take over from each other.
	if _, err := c.ExecContext(ctx, `PRAGMA busy_timeout = 50`); err != nil {
		return
	}
	defer func() { _, _ = c.ExecContext(ctx, `PRAGMA busy_timeout = 10000`) }()
	for busy := 1; busy != 0 && time.Since(start) < most; {
		var frames, moved int
		if err := c.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &moved); err != nil {
			return
		}
	}
}

// Migration is one applied or pending schema step.
type Migration struct {
	Version int
	Name    string
}

func migrationFiles() ([]Migration, error) {
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return nil, err
	}
	var out []Migration
	for _, e := range entries {
		name := e.Name()
		num, _, ok := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || !strings.HasSuffix(name, ".sql") {
			return nil, fmt.Errorf("store: migration %q is not named NNNN_name.sql", name)
		}
		out = append(out, Migration{Version: v, Name: name})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i, m := range out {
		if m.Version != i+1 {
			return nil, fmt.Errorf("store: migrations are not numbered 1..N without gaps (found %d at position %d)", m.Version, i+1)
		}
	}
	return out, nil
}

// migrationFKOff is the first line of a migration that must run with
// foreign-key enforcement off.
const migrationFKOff = "-- kura:foreign_keys=off\n"

// Migrate applies every migration that is not yet recorded in
// schema_migrations, each in its own transaction, and returns the ones it
// applied. Running it again applies nothing.
func (s *Store) Migrate(ctx context.Context) ([]Migration, error) {
	if _, err := s.w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		return nil, fmt.Errorf("store: schema_migrations: %w", err)
	}
	files, err := migrationFiles()
	if err != nil {
		return nil, err
	}
	var current int
	if err := s.w.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return nil, err
	}
	if current > len(files) {
		return nil, fmt.Errorf("store: database is at schema version %d, this build knows only %d", current, len(files))
	}
	var applied []Migration
	for _, m := range files[current:] {
		body, err := migrationFS.ReadFile("migrations/" + m.Name) //kura:allow-content-io reads a migration embedded in the binary
		if err != nil {
			return applied, err
		}
		// A migration that rebuilds a table other tables reference asks, on
		// its first line, for foreign-key enforcement to be off while it
		// runs. The pragma has no effect inside a transaction, so it is set
		// on the single writer connection before one starts; the migration
		// is then checked as a whole before it commits.
		fkOff := strings.HasPrefix(string(body), migrationFKOff)
		if fkOff {
			if _, err := s.w.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
				return applied, fmt.Errorf("store: migration %s: %w", m.Name, err)
			}
		}
		restoreFK := func() error {
			if !fkOff {
				return nil
			}
			_, err := s.w.ExecContext(ctx, `PRAGMA foreign_keys = ON`)
			return err
		}
		tx, err := s.w.BeginTx(ctx, nil)
		if err != nil {
			_ = restoreFK()
			return applied, err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			_ = tx.Rollback()
			_ = restoreFK()
			return applied, fmt.Errorf("store: migration %s: %w", m.Name, err)
		}
		if fkOff {
			var table string
			err := tx.QueryRowContext(ctx, `SELECT "table" FROM pragma_foreign_key_check LIMIT 1`).Scan(&table)
			if err == nil {
				err = fmt.Errorf("rows of table %s refer to rows that no longer exist", table)
			} else if errors.Is(err, sql.ErrNoRows) {
				err = nil
			}
			if err != nil {
				_ = tx.Rollback()
				_ = restoreFK()
				return applied, fmt.Errorf("store: migration %s: %w", m.Name, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.Version, m.Name, s.Now()); err != nil {
			_ = tx.Rollback()
			_ = restoreFK()
			return applied, err
		}
		if err := tx.Commit(); err != nil {
			_ = restoreFK()
			return applied, err
		}
		if err := restoreFK(); err != nil {
			return applied, fmt.Errorf("store: migration %s: %w", m.Name, err)
		}
		applied = append(applied, m)
	}
	return applied, nil
}

// SchemaVersion returns the highest applied migration.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.w.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

// Emit appends one event inside the caller's transaction (or on the writer
// when q is s.Q()).
func (s *Store) Emit(ctx context.Context, q *db.Queries, kind string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return q.InsertEvent(ctx, db.InsertEventParams{Ts: s.Now(), Kind: kind, Payload: string(b)})
}

// Setting reads a JSON setting into dst. found is false, and dst untouched,
// when the key is not set. It does not wait for a running write
// transaction. A caller that changes the value and stores it again uses
// SettingForUpdate.
func (s *Store) Setting(ctx context.Context, key string, dst any) (found bool, err error) {
	return readSetting(ctx, s.kq, key, dst)
}

// SettingForUpdate is Setting on the writer connection, for a value that is
// read, changed and stored again: it waits for the writes under way, so the
// value it returns is not one that a queued write is about to replace. It
// deadlocks inside Tx, like every use of Q there.
func (s *Store) SettingForUpdate(ctx context.Context, key string, dst any) (found bool, err error) {
	return readSetting(ctx, s.q, key, dst)
}

func readSetting(ctx context.Context, q *db.Queries, key string, dst any) (found bool, err error) {
	v, err := q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(v), dst)
}

// SetSetting stores a JSON setting.
func (s *Store) SetSetting(ctx context.Context, key string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.q.UpsertSetting(ctx, db.UpsertSettingParams{Key: key, Value: string(b), UpdatedAt: s.Now()})
}

// NullString converts "" to NULL.
func NullString(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }

// NullInt converts 0 to NULL.
func NullInt(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: v != 0} }

// Bool converts a Go bool to the stored 0/1.
func Bool(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

// Vacuum checkpoints the WAL so the main file holds everything; used before
// measuring the database size.
func (s *Store) Checkpoint(ctx context.Context) error {
	_, err := s.w.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// Dump returns a deterministic text rendering of the named tables, for tests
// and for proving that a run changed nothing.
func (s *Store) Dump(ctx context.Context, tables ...string) (string, error) {
	var sb strings.Builder
	for _, t := range tables {
		if strings.ContainsAny(t, "\"'; ") {
			return "", fmt.Errorf("store: bad table name %q", t)
		}
		rows, err := s.w.QueryContext(ctx, `SELECT * FROM "`+t+`" ORDER BY 1, 2`)
		if err != nil {
			return "", err
		}
		cols, _ := rows.Columns()
		fmt.Fprintf(&sb, "== %s (%s)\n", t, strings.Join(cols, ","))
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return "", err
			}
			for i, v := range vals {
				if i > 0 {
					sb.WriteByte('|')
				}
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				fmt.Fprintf(&sb, "%v", v)
			}
			sb.WriteByte('\n')
		}
		if err := rows.Close(); err != nil {
			return "", err
		}
	}
	return sb.String(), nil
}

// StateTables are the tables that hold Kura's knowledge of the library. A
// repeated run over an unchanged tree must leave every one of them, and
// events, byte-for-byte the same. jobs, io_counters and
// storage_roots.last_scan_at record the runs themselves and are not listed;
// neither are anidb_state and anidb_http_cache, which record requests.
var StateTables = []string{
	"anime", "anime_titles", "anime_links", "episodes", "media_assets", "asset_sources", "asset_source_findings",
	"identifications", "identification_evidence", "asset_episodes", "match_rules",
	"mapping_overrides", "dataset_imports", "presentations", "published_links",
	"published_files", "published_dirs", "publish_journal", "settings", "events",
	"anidb_anime", "anidb_titles", "anidb_relations", "anidb_episodes", "anidb_episode_titles", "anidb_file_lookups", "franchise_overrides",
	"reference_entries", "ownership_conflicts",
}

// LatestVersion is the highest schema version this build knows.
func LatestVersion() (int, error) {
	files, err := migrationFiles()
	return len(files), err
}

// SnapshotInto writes a consistent copy of the whole database to a new file
// at path with VACUUM INTO. It runs online: readers go on, writers wait for
// it. The file must not exist.
func (s *Store) SnapshotInto(ctx context.Context, path string) error {
	if _, err := s.w.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("store: snapshot: %w", err)
	}
	return nil
}
