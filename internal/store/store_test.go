package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "kura.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrationsFromEmptyAndIdempotent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "kura.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	files, err := migrationFiles()
	if err != nil || len(files) < 2 {
		t.Fatalf("migration files: %v %v", files, err)
	}
	if v, _ := s.SchemaVersion(ctx); v != len(files) {
		t.Fatalf("schema version %d, want %d", v, len(files))
	}
	schema := func(s *Store) string {
		rows, err := s.w.QueryContext(ctx, `SELECT type || ' ' || name || ' ' || COALESCE(sql, '') FROM sqlite_master ORDER BY type, name`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var sb strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			sb.WriteString(line + "\n")
		}
		return sb.String()
	}
	before := schema(s)
	for _, table := range append([]string{"jobs", "io_counters", "storage_roots", "schema_migrations"}, StateTables...) {
		if !strings.Contains(before, "table "+table+" ") {
			t.Errorf("table %s is missing", table)
		}
	}
	applied, err := s.Migrate(ctx)
	if err != nil || len(applied) != 0 {
		t.Fatalf("second Migrate applied %v, err %v", applied, err)
	}
	for _, pragma := range []struct{ name, want string }{{"journal_mode", "wal"}, {"foreign_keys", "1"}} {
		var got string
		if err := s.w.QueryRowContext(ctx, "PRAGMA "+pragma.name).Scan(&got); err != nil || got != pragma.want {
			t.Errorf("PRAGMA %s = %q (%v), want %q", pragma.name, got, err, pragma.want)
		}
	}
	s.Close()
	// Reopening applies nothing and leaves the schema as it was.
	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if after := schema(s2); after != before {
		t.Error("schema changed on reopen")
	}
	var n int
	if err := s2.w.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n != len(files) {
		t.Errorf("schema_migrations has %d rows, want %d", n, len(files))
	}
}

func TestConstraints(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	// The identification below refers to asset 1; without it the foreign key,
	// not the CHECK, would refuse the row.
	for _, stmt := range []string{
		`INSERT INTO storage_roots (id, name, kind, path, media_path, created_at) VALUES (1, 'ok', 'library', '/ok', '/ok', 'a')`,
		`INSERT INTO media_assets (id, storage_root_id, rel_path, state, first_seen_at, last_seen_at) VALUES (1, 1, 'x', 'available', 'a', 'a')`,
	} {
		if _, err := s.w.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	bad := []struct{ name, sql string }{
		{"foreign key", `INSERT INTO media_assets (storage_root_id, rel_path, state, first_seen_at, last_seen_at) VALUES (99, 'x', 'available', 'a', 'a')`},
		{"storage root kind", `INSERT INTO storage_roots (name, kind, path, media_path, created_at) VALUES ('r', 'elsewhere', '/a', '/a', 'a')`},
		{"content_verified is always 0", `INSERT INTO identifications (asset_id, status, tier, confidence, content_verified, created_at) VALUES (1, 'auto', 'inferred', 1, 1, 'a')`},
		{"anime needs an aid unless provisional", `INSERT INTO anime (main_title, created_at, updated_at) VALUES ('x', 'a', 'a')`},
		{"json settings", `INSERT INTO settings (key, value, updated_at) VALUES ('k', '{not json', 'a')`},
	}
	for _, b := range bad {
		if _, err := s.w.ExecContext(ctx, b.sql); err == nil {
			t.Errorf("%s: insert was accepted", b.name)
		}
	}
	if err := s.Emit(ctx, s.Q(), "test", map[string]int{"a": 1}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`UPDATE events SET kind = 'x'`, `DELETE FROM events`} {
		if _, err := s.w.ExecContext(ctx, stmt); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: err = %v, want append-only refusal", stmt, err)
		}
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	var v float64
	if found, err := s.Setting(ctx, "identify.auto_threshold", &v); err != nil || found {
		t.Fatalf("unset setting: found=%v err=%v", found, err)
	}
	if err := s.SetSetting(ctx, "identify.auto_threshold", 0.8); err != nil {
		t.Fatal(err)
	}
	if found, err := s.Setting(ctx, "identify.auto_threshold", &v); err != nil || !found || v != 0.8 {
		t.Fatalf("got %v found=%v err=%v", v, found, err)
	}
}

func presentation(t *testing.T, s *Store, root string) int64 {
	t.Helper()
	id, err := s.Q().InsertPresentation(context.Background(), db.InsertPresentationParams{Name: "p", RootPath: root, Mode: "anidb", NamingOptions: "{}", CreatedAt: s.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestJournalTransactionality(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	pres := presentation(t, s, "/lib")
	j := s.Journal(ctx, pres)
	owned := func() publish.Owned {
		o, err := s.Owned(ctx, pres)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	link := publish.Op{Kind: publish.OpCreateLink, Root: "/lib", RelPath: "Show/Season 01/a.mkv", Key: "ep:1:1", Target: "/mnt/x/a.mkv", Content: []byte("dropped")}
	begin := func(op publish.Op) publish.Op {
		t.Helper()
		ids, err := j.Begin([]publish.Op{op})
		if err != nil || len(ids) != 1 {
			t.Fatalf("begin %s: %v %v", op, ids, err)
		}
		op.ID = ids[0]
		return op
	}
	link = begin(link)
	id := link.ID
	pending, err := j.Pending()
	if err != nil || len(pending) != 1 || pending[0].ID != id || pending[0].Target != link.Target || pending[0].Content != nil {
		t.Fatalf("pending = %+v, err %v", pending, err)
	}
	if len(owned().Links) != 0 {
		t.Fatal("manifest changed before Commit")
	}
	if err := j.Commit([]publish.Op{link}); err != nil {
		t.Fatal(err)
	}
	if got := owned().Links[link.RelPath]; got != (publish.OwnedLink{Key: "ep:1:1", Target: "/mnt/x/a.mkv"}) {
		t.Fatalf("manifest after commit: %+v", got)
	}
	if err := j.Commit([]publish.Op{link}); err == nil {
		t.Error("committing twice was accepted")
	}

	// Fail must not touch the manifest.
	id2 := begin(publish.Op{Kind: publish.OpRemoveLink, Root: "/lib", RelPath: link.RelPath, Target: link.Target}).ID
	if err := j.Fail(id2, errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	if len(owned().Links) != 1 {
		t.Error("Fail changed the manifest")
	}

	// A Commit whose manifest update fails must leave the op pending and the
	// manifest untouched: both live in one transaction.
	bad := begin(publish.Op{Kind: "no_such_kind", Root: "/lib", RelPath: "x"})
	id3 := bad.ID
	if err := j.Commit([]publish.Op{bad}); err == nil {
		t.Fatal("commit of an unknown op kind was accepted")
	}
	if pending, _ := j.Pending(); len(pending) != 1 || pending[0].ID != id3 {
		t.Errorf("op must still be pending after a failed commit: %+v", pending)
	}

	// A batch is one transaction: a good op committed together with the bad
	// one is not recorded, and both stay pending.
	good := begin(publish.Op{Kind: publish.OpCreateLink, Root: "/lib", RelPath: "Show/Season 01/z.mkv", Key: "ep:1:9", Target: "/mnt/x/z.mkv"})
	if err := j.Commit([]publish.Op{good, bad}); err == nil {
		t.Fatal("a batch holding an unknown op kind was accepted")
	}
	if pending, _ := j.Pending(); len(pending) != 2 {
		t.Errorf("both ops must still be pending after a failed batch: %+v", pending)
	}
	if _, ok := owned().Links[good.RelPath]; ok {
		t.Error("a failed batch changed the manifest")
	}
	// Discard is all or none too: an ID that is not pending refuses the
	// whole batch.
	if err := j.Discard([]int64{good.ID, id2}); err == nil {
		t.Fatal("discard of a finished op was accepted")
	}
	if pending, _ := j.Pending(); len(pending) != 2 {
		t.Errorf("a refused discard removed ops: %+v", pending)
	}
	if err := j.Discard([]int64{good.ID}); err != nil {
		t.Fatal(err)
	}
	if err := j.Fail(id3, nil); err != nil {
		t.Fatal(err)
	}
	if pending, _ := j.Pending(); len(pending) != 0 {
		t.Errorf("pending after discard and fail: %+v", pending)
	}
	if len(owned().Links) != 1 {
		t.Error("Discard changed the manifest")
	}

	// What already happened on disk is still recorded after the publish's
	// context is cancelled.
	cctx, cancel := context.WithCancel(ctx)
	cj := s.Journal(cctx, pres)
	ids, err := cj.Begin([]publish.Op{{Kind: publish.OpCreateLink, Root: "/lib", RelPath: "Show/Season 01/y.mkv", Key: "ep:1:8", Target: "/mnt/x/y.mkv"}, {Kind: publish.OpCreateLink, Root: "/lib", RelPath: "Show/Season 01/w.mkv", Key: "ep:1:7", Target: "/mnt/x/w.mkv"}})
	if err != nil || len(ids) != 2 {
		t.Fatalf("begin batch: %v %v", ids, err)
	}
	cancel()
	if err := cj.Commit([]publish.Op{{ID: ids[0], Kind: publish.OpCreateLink, Root: "/lib", RelPath: "Show/Season 01/y.mkv", Key: "ep:1:8", Target: "/mnt/x/y.mkv"}}); err != nil {
		t.Fatalf("commit after cancel: %v", err)
	}
	if err := cj.Discard(ids[1:]); err != nil {
		t.Fatalf("discard after cancel: %v", err)
	}
	if _, ok := owned().Links["Show/Season 01/y.mkv"]; !ok {
		t.Error("commit after cancel was not recorded")
	}
	// An empty batch is a no-op.
	if err := j.Commit(nil); err != nil {
		t.Fatal(err)
	}

	// Every op kind is mirrored like publish.Owned.Record.
	ref := owned()
	for _, op := range []publish.Op{
		{Kind: publish.OpMkdir, RelPath: "Show"},
		{Kind: publish.OpMkdir, RelPath: "Show/Season 01"},
		{Kind: publish.OpWriteFile, RelPath: "Show/tvshow.nfo", Key: "nfo:1", Sum: "abc", Size: 12},
		{Kind: publish.OpRetargetLink, RelPath: link.RelPath, Key: "ep:1:1", Target: "/mnt/x/better.mkv", OldTarget: link.Target},
		{Kind: publish.OpMoveLink, RelPath: "Show/Season 01/b.mkv", OldRelPath: link.RelPath, Key: "ep:1:1", Target: "/mnt/x/better.mkv"},
		{Kind: publish.OpCreateLink, RelPath: "Show/Season 01/c.mkv", Key: "ep:1:2", Target: "/mnt/x/c.mkv"},
		{Kind: publish.OpRemoveLink, RelPath: "Show/Season 01/c.mkv", Target: "/mnt/x/c.mkv"},
		{Kind: publish.OpRemoveFile, RelPath: "Show/tvshow.nfo", Size: 12},
		{Kind: publish.OpWriteFile, RelPath: "Show/tvshow.nfo", Key: "nfo:1", Sum: "def", Size: 13},
		{Kind: publish.OpRmdirEmpty, RelPath: "Show/Season 01"},
	} {
		op.Root = "/lib"
		op = begin(op)
		if err := j.Commit([]publish.Op{op}); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		ref.Record(op)
		if got := owned(); !reflect.DeepEqual(got, ref) {
			t.Fatalf("after %s the SQL manifest differs from Owned.Record:\n got %+v\nwant %+v", op, got, ref)
		}
	}
}

// TestJournalWithPublisher drives the real publisher through the SQL journal
// and checks that a second plan against the stored manifest is empty.
func TestJournalWithPublisher(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	root := t.TempDir()
	pres := presentation(t, s, root)
	pub, err := publish.New(publish.Config{Root: root, AllowedTargets: []string{"/mnt/remote"}})
	if err != nil {
		t.Fatal(err)
	}
	desired := publish.Desired{
		Links: []publish.Link{{RelPath: "Show [anidb-1]/Season 01/Show - S01E01.mkv", Target: "/mnt/remote/a.mkv", Key: "ep:1:1"}},
		Files: []publish.Sidecar{{RelPath: "Show [anidb-1]/tvshow.nfo", Content: []byte("<tvshow/>"), Key: "nfo:1"}},
	}
	apply := func(d publish.Desired) publish.Plan {
		owned, err := s.Owned(ctx, pres)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := pub.Plan(ctx, d, owned)
		if err != nil {
			t.Fatal(err)
		}
		if res, err := pub.Apply(ctx, plan, s.Journal(ctx, pres), publish.Options{}); err != nil || res.Counts.Failed != 0 {
			t.Fatalf("apply: %+v %v", res.Counts, err)
		}
		return plan
	}
	if plan := apply(desired); len(plan.Ops) != 4 {
		t.Fatalf("first plan: %v", plan.Ops)
	}
	if got, err := os.Readlink(filepath.Join(root, desired.Links[0].RelPath)); err != nil || got != "/mnt/remote/a.mkv" {
		t.Fatalf("link: %q %v", got, err)
	}
	if plan := apply(desired); !plan.Empty() {
		t.Fatalf("second plan is not empty: %v", plan.Ops)
	}
	desired.Links[0].Target = "/mnt/remote/better.mkv"
	plan := apply(desired)
	if len(plan.Ops) != 1 || plan.Ops[0].Kind != publish.OpRetargetLink {
		t.Fatalf("upgrade plan: %v", plan.Ops)
	}
	if pending, _ := s.Journal(ctx, pres).Pending(); len(pending) != 0 {
		t.Errorf("pending ops left: %v", pending)
	}
}

func TestJobLeasingAndFencing(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.Clock = func() time.Time { return now }

	id, created, err := s.Enqueue(ctx, "import", "import:root:reference", map[string]string{"root": "reference"})
	if err != nil || !created {
		t.Fatalf("enqueue: %v %v", created, err)
	}
	// Same dedupe key while the job is not finished: no second job.
	if id2, created, err := s.Enqueue(ctx, "import", "import:root:reference", nil); err != nil || created || id2 != id {
		t.Fatalf("dedupe: id %d created %v err %v", id2, created, err)
	}
	if l, err := s.LeaseJob(ctx, "other-kind", "w0", time.Minute); err != nil || l != nil {
		t.Fatalf("lease of another kind: %+v %v", l, err)
	}
	a, err := s.LeaseJob(ctx, "import", "worker-a", time.Minute)
	if err != nil || a == nil || a.JobID != id || a.Epoch != 1 || a.Attempt != 1 {
		t.Fatalf("lease a: %+v %v", a, err)
	}
	// While the lease is live nobody else gets the job.
	if l, _ := s.LeaseJob(ctx, "import", "worker-b", time.Minute); l != nil {
		t.Fatalf("live lease was handed out again: %+v", l)
	}
	if err := s.Heartbeat(ctx, a, time.Minute); err != nil {
		t.Fatal(err)
	}
	// Worker a stalls; its lease expires; worker b takes over.
	now = now.Add(5 * time.Minute)
	b, err := s.LeaseJob(ctx, "import", "worker-b", time.Minute)
	if err != nil || b == nil || b.JobID != id || b.Epoch != 2 || b.Attempt != 2 {
		t.Fatalf("lease b: %+v %v", b, err)
	}
	// The stale worker wakes up. Everything it tries is rejected.
	if err := s.CompleteJob(ctx, a, "done by a"); !errors.Is(err, ErrStaleLease) {
		t.Fatalf("stale completion: %v", err)
	}
	if err := s.Heartbeat(ctx, a, time.Minute); !errors.Is(err, ErrStaleLease) {
		t.Fatalf("stale heartbeat: %v", err)
	}
	if err := s.FailJob(ctx, a, errors.New("late"), 0); !errors.Is(err, ErrStaleLease) {
		t.Fatalf("stale failure: %v", err)
	}
	if err := s.SaveJobPayload(ctx, a, map[string]string{"root": "written by a"}); !errors.Is(err, ErrStaleLease) {
		t.Fatalf("stale payload: %v", err)
	}
	job, _ := s.Q().GetJob(ctx, id)
	if job.State != "running" || job.LeaseOwner != "worker-b" || job.Result != "{}" || job.Payload != `{"root":"reference"}` {
		t.Fatalf("job after stale writes: %+v", job)
	}
	// The worker that holds the job records its progress in the payload.
	if err := s.SaveJobPayload(ctx, b, map[string]string{"root": "reference", "done": "half"}); err != nil {
		t.Fatal(err)
	}
	if job, _ = s.Q().GetJob(ctx, id); job.Payload != `{"done":"half","root":"reference"}` || b.Payload != job.Payload {
		t.Fatalf("payload after a save: %q, lease %q", job.Payload, b.Payload)
	}
	if err := s.CompleteJob(ctx, b, map[string]int{"assets": 3}); err != nil {
		t.Fatal(err)
	}
	job, _ = s.Q().GetJob(ctx, id)
	if job.State != "succeeded" || !job.FinishedAt.Valid || job.Result != `{"assets":3}` {
		t.Fatalf("job after completion: %+v", job)
	}
	if err := s.CompleteJob(ctx, b, nil); !errors.Is(err, ErrStaleLease) {
		t.Errorf("completing twice: %v", err)
	}
	if err := s.SaveJobPayload(ctx, b, struct{}{}); !errors.Is(err, ErrStaleLease) {
		t.Errorf("a payload saved after completion: %v", err)
	}
	// A finished job frees the dedupe key.
	id3, created, err := s.Enqueue(ctx, "import", "import:root:reference", nil)
	if err != nil || !created || id3 == id {
		t.Fatalf("enqueue after completion: %d %v %v", id3, created, err)
	}

	// Failure: retried after a delay, then failed for good.
	c, _ := s.LeaseJob(ctx, "import", "w", time.Minute)
	if err := s.FailJob(ctx, c, errors.New("mount down"), 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.LeaseJob(ctx, "import", "w", time.Minute); l != nil {
		t.Fatal("job leased before run_after")
	}
	for attempt := 2; attempt <= 3; attempt++ {
		now = now.Add(11 * time.Minute)
		c, _ = s.LeaseJob(ctx, "import", "w", time.Minute)
		if c == nil || c.Attempt != int64(attempt) {
			t.Fatalf("attempt %d: %+v", attempt, c)
		}
		if err := s.FailJob(ctx, c, errors.New("mount down"), 10*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	job, _ = s.Q().GetJob(ctx, id3)
	if job.State != "failed" || job.LastError != "mount down" || job.Attempts != 3 {
		t.Fatalf("job after exhausting attempts: %+v", job)
	}
}

func TestDumpIsStable(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.SetSetting(ctx, "a", 1); err != nil {
		t.Fatal(err)
	}
	a, err := s.Dump(ctx, StateTables...)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.Dump(ctx, StateTables...)
	if a != b || !strings.Contains(a, "== settings") {
		t.Error("dump is not stable")
	}
}

// TestDumpReportsReadError: a read that fails after the first row is an
// error, not a shorter dump.
func TestDumpReportsReadError(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for _, q := range []string{
		`CREATE TABLE broken_rows (id INTEGER PRIMARY KEY, n INTEGER)`,
		`INSERT INTO broken_rows VALUES (1, 1), (2, -9223372036854775808)`,
		`CREATE VIEW broken AS SELECT id, abs(n) AS n FROM broken_rows`, // abs overflows on the second row
	} {
		if _, err := s.w.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := s.Dump(ctx, "broken"); err == nil {
		t.Errorf("a dump cut short gave no error: %q", d)
	}
}

// TestEventRetention: the event log refuses every change except a prune
// through the retention mark, and the mark only rises.
func TestEventRetention(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s.Clock = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if err := s.Emit(ctx, s.Q(), "old", map[string]int{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(48 * time.Hour)
	for i := 0; i < 3; i++ {
		if err := s.Emit(ctx, s.Q(), "new", map[string]int{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int64 {
		n, err := s.Q().CountEvents(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, stmt := range []string{`DELETE FROM events`, `DELETE FROM events WHERE id = 1`, `UPDATE events SET kind = 'x' WHERE id = 1`, `DELETE FROM events_retention`} {
		if _, err := s.w.ExecContext(ctx, stmt); err == nil {
			t.Errorf("%q was allowed", stmt)
		}
	}
	if count() != 6 {
		t.Fatalf("a refused statement removed events: %d left", count())
	}
	// Events older than a day go, except those a stream still needs: with
	// the floor at ID 3, only IDs 1 and 2 are deleted.
	deleted, mark, err := s.PruneEvents(ctx, now.Add(-24*time.Hour), 3)
	if err != nil || deleted != 2 || mark != 3 {
		t.Fatalf("prune with a floor: deleted %d, mark %d, %v", deleted, mark, err)
	}
	// Without the floor the third old event goes too; the new ones stay.
	deleted, mark, err = s.PruneEvents(ctx, now.Add(-24*time.Hour), 0)
	if err != nil || deleted != 1 || mark != 4 || count() != 3 {
		t.Fatalf("prune: deleted %d, mark %d, %d left, %v", deleted, mark, count(), err)
	}
	// Nothing more to do: the mark stays.
	if deleted, mark, err = s.PruneEvents(ctx, now.Add(-24*time.Hour), 0); err != nil || deleted != 0 || mark != 4 {
		t.Fatalf("second prune: deleted %d, mark %d, %v", deleted, mark, err)
	}
	// A retained event is still protected, and the mark cannot go back.
	if _, err := s.w.ExecContext(ctx, `DELETE FROM events WHERE id = 4`); err == nil {
		t.Error("a retained event was deleted")
	}
	if _, err := s.w.ExecContext(ctx, `UPDATE events_retention SET prune_before_id = 1`); err == nil {
		t.Error("the retention mark was lowered")
	}
	// IDs are never reused: the next event continues after the newest.
	if err := s.Emit(ctx, s.Q(), "after", nil); err != nil {
		t.Fatal(err)
	}
	if id, _ := s.Q().MaxEventID(ctx); id != 7 {
		t.Errorf("next event ID %d, want 7", id)
	}
}

func TestPruneJobs(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	s.Clock = func() time.Time { return now }
	finish := func(kind, key string) int64 {
		t.Helper()
		id, created, err := s.Enqueue(ctx, kind, key, struct{}{})
		if err != nil || !created {
			t.Fatalf("enqueue %s: %v %v", key, created, err)
		}
		l, err := s.LeaseJobByID(ctx, id, "w", time.Minute)
		if err != nil || l == nil {
			t.Fatalf("lease %s: %v", key, err)
		}
		if err := s.CompleteJob(ctx, l, struct{}{}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	rootID, err := s.Q().InsertStorageRoot(ctx, db.InsertStorageRootParams{Name: "lib", Kind: "library", Path: "/library", MediaPath: "/library", CreatedAt: s.Now()})
	if err != nil {
		t.Fatal(err)
	}
	oldScan := finish("scan_root", "scan_root:1")
	if err := s.Q().InsertIOCounters(ctx, db.InsertIOCountersParams{StorageRootID: rootID, JobID: NullInt(oldScan), TakenAt: s.Now(), ReaddirCalls: 7}); err != nil {
		t.Fatal(err)
	}
	oldOnce := finish("identify_rerun", "identify_rerun:folder:abc")
	lastUpdate := finish("datasets_update", "datasets_update")
	now = now.Add(40 * 24 * time.Hour)
	newScan := finish("scan_root", "scan_root:1")
	queued, _, err := s.Enqueue(ctx, "publish", "publish:1", struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.PruneJobs(ctx, now.Add(-30*24*time.Hour), []string{"scan_root:1", "datasets_update"})
	if err != nil || n != 2 {
		t.Fatalf("pruned %d jobs, want 2 (%v)", n, err)
	}
	for id, want := range map[int64]bool{oldScan: false, oldOnce: false, lastUpdate: true, newScan: true, queued: true} {
		_, err := s.Q().GetJob(ctx, id)
		if (err == nil) != want {
			t.Errorf("job %d: kept=%v, want %v", id, err == nil, want)
		}
	}
	// The counters of a deleted job keep their numbers.
	io, err := s.Q().SumIOCounters(ctx)
	if err != nil || len(io) != 1 || io[0].ReaddirCalls != 7 || io[0].Snapshots != 1 {
		t.Errorf("io counters after the prune: %+v %v", io, err)
	}
}

// TestFoldIOCounters: the old rows of a root that no job refers to become
// one row with the same totals; a row whose job still exists, a young row
// and the single old row of another root stay; a second fold writes nothing.
func TestFoldIOCounters(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	s.Clock = func() time.Time { return now }
	root := func(name string) int64 {
		t.Helper()
		id, err := s.Q().InsertStorageRoot(ctx, db.InsertStorageRootParams{Name: name, Kind: "library", Path: "/" + name, MediaPath: "/" + name, CreatedAt: s.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := root("a"), root("b")
	jobID, _, err := s.Enqueue(ctx, "scan_root", "scan_root:1", struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	add := func(rootID int64, job sql.NullInt64, readdir, timeouts int64) {
		t.Helper()
		if err := s.Q().InsertIOCounters(ctx, db.InsertIOCountersParams{StorageRootID: rootID, JobID: job, TakenAt: s.Now(),
			ReaddirCalls: readdir, StatCalls: 2 * readdir, Timeouts: timeouts, LatencyNs: 1000 * readdir}); err != nil {
			t.Fatal(err)
		}
	}
	for i := int64(1); i <= 5; i++ { // old, no job: folded
		add(a, sql.NullInt64{}, i, 1)
	}
	add(a, NullInt(jobID), 100, 0) // old, its job is still there: kept
	add(b, sql.NullInt64{}, 9, 0)  // old, alone in its root: kept
	now = now.Add(40 * 24 * time.Hour)
	add(a, sql.NullInt64{}, 1000, 0) // young: kept
	cutoff := now.Add(-30 * 24 * time.Hour)

	totals := func() []db.SumIOCountersRow {
		t.Helper()
		rows, err := s.Q().SumIOCounters(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	count := func() (n int) {
		t.Helper()
		if err := s.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM io_counters`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := totals()
	if before[0].Snapshots != 7 || before[0].ReaddirCalls != 1115 || before[0].Timeouts != 5 || before[1].Snapshots != 1 || count() != 8 {
		t.Fatalf("before the fold: %+v, %d rows", before, count())
	}
	removed, err := s.FoldIOCounters(ctx, cutoff)
	if err != nil || removed != 4 {
		t.Fatalf("fold removed %d rows, want 4 (%v)", removed, err)
	}
	if after := totals(); !reflect.DeepEqual(after, before) {
		t.Errorf("the totals moved:\n before %+v\n after  %+v", before, after)
	}
	if n := count(); n != 4 {
		t.Errorf("%d rows after the fold, want 4", n)
	}
	// The folded row stands for five scans and carries the newest of their
	// times, so the next fold can take it again.
	var snapshots int64
	var takenAt string
	if err := s.ReadDB().QueryRowContext(ctx, `SELECT snapshots, taken_at FROM io_counters WHERE storage_root_id = ? AND job_id IS NULL ORDER BY snapshots DESC LIMIT 1`, a).
		Scan(&snapshots, &takenAt); err != nil || snapshots != 5 || takenAt != FormatTime(now.Add(-40*24*time.Hour)) {
		t.Errorf("folded row: snapshots %d, taken_at %s (%v)", snapshots, takenAt, err)
	}
	if removed, err = s.FoldIOCounters(ctx, cutoff); err != nil || removed != 0 || count() != 4 {
		t.Errorf("second fold removed %d rows, %d rows left (%v)", removed, count(), err)
	}
	// A later fold takes the folded row together with what has aged since.
	now = now.Add(40 * 24 * time.Hour)
	if removed, err = s.FoldIOCounters(ctx, now.Add(-30*24*time.Hour)); err != nil || removed != 1 {
		t.Errorf("later fold removed %d rows, want 1 (%v)", removed, err)
	}
	if after := totals(); !reflect.DeepEqual(after, before) {
		t.Errorf("the totals moved in the later fold:\n before %+v\n after  %+v", before, after)
	}
}

// TestEnqueueMerge: one queued job per key collects what later calls add;
// a running job cannot be added to, so the next call opens a second slot.
func TestEnqueueMerge(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s.Clock = func() time.Time { return now }
	add := func(dir string) MergeResult {
		t.Helper()
		res, err := s.EnqueueMerge(ctx, "notify", "notify:1", 5*time.Second, 30*time.Second, 5, func(existing []byte) (any, error) {
			var dirs []string
			if existing != nil {
				if err := json.Unmarshal(existing, &dirs); err != nil {
					return nil, err
				}
			}
			return append(dirs, dir), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	first := add("/a")
	if !first.Created || first.Merged {
		t.Fatalf("first: %+v", first)
	}
	// Not runnable inside the debounce window.
	if l, _ := s.LeaseJob(ctx, "notify", "w", time.Minute); l != nil {
		t.Fatal("the job ran inside its debounce window")
	}
	now = now.Add(3 * time.Second)
	second := add("/b")
	if second.Created || !second.Merged || second.JobID != first.JobID {
		t.Fatalf("second: %+v", second)
	}
	j, _ := s.Q().GetJob(ctx, first.JobID)
	if j.Payload != `["/a","/b"]` || j.RunAfter != FormatTime(now.Add(5*time.Second)) || j.MaxAttempts != 5 {
		t.Fatalf("merged job: %+v", j)
	}
	// The debounce is pushed out, but never beyond the maximum wait.
	now = now.Add(26 * time.Second)
	add("/c")
	if j, _ = s.Q().GetJob(ctx, first.JobID); j.RunAfter != FormatTime(time.Date(2026, 11, 30, 12, 0, 30, 0, time.UTC)) {
		t.Fatalf("run_after %s is beyond created_at + max wait", j.RunAfter)
	}
	now = now.Add(2 * time.Second)
	l, err := s.LeaseJob(ctx, "notify", "w", time.Minute)
	if err != nil || l == nil || l.Payload != `["/a","/b","/c"]` {
		t.Fatalf("lease: %+v %v", l, err)
	}
	// Running: its payload is taken. A new report opens a second job.
	third := add("/d")
	if !third.Created || third.JobID == first.JobID {
		t.Fatalf("report while running: %+v", third)
	}
	if j, _ = s.Q().GetJob(ctx, third.JobID); j.DedupeKey != "notify:1:2" || j.Payload != `["/d"]` {
		t.Fatalf("second slot: %+v", j)
	}
	if n, err := s.RunQueuedNow(ctx, "notify"); err != nil || n != 1 {
		t.Fatalf("RunQueuedNow: %d %v", n, err)
	}
	if l2, _ := s.LeaseJob(ctx, "notify", "w", time.Minute); l2 == nil || l2.JobID != third.JobID {
		t.Fatalf("the second job did not become runnable: %+v", l2)
	}
}

// TestEnqueueFollowRunning: a request for a job that reads its state when it
// starts is merged into a queued job, and queued as one follow-up while the
// job runs, because the running job may already have read the state the
// request is about. Without the option it is merged into the running job.
func TestEnqueueFollowRunning(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	follow := EnqueueOptions{FollowRunning: true}
	first, created, err := s.EnqueueWith(ctx, "publish", "publish:1", nil, follow)
	if err != nil || !created {
		t.Fatalf("first: %v %v", created, err)
	}
	if id, created, _ := s.EnqueueWith(ctx, "publish", "publish:1", nil, follow); created || id != first {
		t.Fatalf("a queued job takes the request: %d %v", id, created)
	}
	if l, err := s.LeaseJob(ctx, "publish", "w", time.Minute); err != nil || l == nil || l.JobID != first {
		t.Fatalf("lease: %+v %v", l, err)
	}
	if id, created, _ := s.EnqueueWith(ctx, "publish", "publish:1", nil, EnqueueOptions{}); created || id != first {
		t.Fatalf("without the option the running job takes it: %d %v", id, created)
	}
	next, created, err := s.EnqueueWith(ctx, "publish", "publish:1", nil, follow)
	if err != nil || !created || next == first {
		t.Fatalf("a request while the job runs queues a follow-up: %d %v %v", next, created, err)
	}
	if j, _ := s.Q().GetJob(ctx, next); j.DedupeKey != "publish:1"+FollowUpSuffix || j.State != "queued" {
		t.Fatalf("follow-up: %+v", j)
	}
	if id, created, _ := s.EnqueueWith(ctx, "publish", "publish:1", nil, follow); created || id != next {
		t.Fatalf("one follow-up collects every later request: %d %v", id, created)
	}
}
