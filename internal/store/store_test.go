package store

import (
	"context"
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
	now := s.Now()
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
	_ = now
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
	id, err := j.Begin(link)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := j.Pending()
	if err != nil || len(pending) != 1 || pending[0].ID != id || pending[0].Target != link.Target || pending[0].Content != nil {
		t.Fatalf("pending = %+v, err %v", pending, err)
	}
	if len(owned().Links) != 0 {
		t.Fatal("manifest changed before Commit")
	}
	if err := j.Commit(id); err != nil {
		t.Fatal(err)
	}
	if got := owned().Links[link.RelPath]; got != (publish.OwnedLink{Key: "ep:1:1", Target: "/mnt/x/a.mkv"}) {
		t.Fatalf("manifest after commit: %+v", got)
	}
	if err := j.Commit(id); err == nil {
		t.Error("committing twice was accepted")
	}

	// Fail must not touch the manifest.
	id2, _ := j.Begin(publish.Op{Kind: publish.OpRemoveLink, Root: "/lib", RelPath: link.RelPath, Target: link.Target})
	if err := j.Fail(id2, errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	if len(owned().Links) != 1 {
		t.Error("Fail changed the manifest")
	}

	// A Commit whose manifest update fails must leave the op pending and the
	// manifest untouched: both live in one transaction.
	id3, _ := j.Begin(publish.Op{Kind: "no_such_kind", Root: "/lib", RelPath: "x"})
	if err := j.Commit(id3); err == nil {
		t.Fatal("commit of an unknown op kind was accepted")
	}
	if pending, _ := j.Pending(); len(pending) != 1 || pending[0].ID != id3 {
		t.Errorf("op must still be pending after a failed commit: %+v", pending)
	}
	if err := j.Fail(id3, nil); err != nil {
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
		id, err := j.Begin(op)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Commit(id); err != nil {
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

	id, created, err := s.Enqueue(ctx, "import", "import:root:tanime", map[string]string{"root": "tanime"})
	if err != nil || !created {
		t.Fatalf("enqueue: %v %v", created, err)
	}
	// Same dedupe key while the job is not finished: no second job.
	if id2, created, err := s.Enqueue(ctx, "import", "import:root:tanime", nil); err != nil || created || id2 != id {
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
	job, _ := s.Q().GetJob(ctx, id)
	if job.State != "running" || job.LeaseOwner != "worker-b" || job.Result != "{}" {
		t.Fatalf("job after stale writes: %+v", job)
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
	// A finished job frees the dedupe key.
	id3, created, err := s.Enqueue(ctx, "import", "import:root:tanime", nil)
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
