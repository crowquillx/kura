package storetest_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/storetest"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

// TestCopyIsMigrated: a copy has the schema version of a database migrated
// from empty, nothing is left to apply, and copies do not share rows.
func TestCopyIsMigrated(t *testing.T) {
	ctx := context.Background()
	open := func(path string) *store.Store {
		t.Helper()
		st, err := store.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st
	}
	empty, a, b := open(filepath.Join(t.TempDir(), "kura.db")), open(storetest.Path(t)), open(storetest.Path(t))
	want, err := empty.SchemaVersion(ctx)
	if err != nil || want == 0 {
		t.Fatalf("schema version %d: %v", want, err)
	}
	if got, err := a.SchemaVersion(ctx); err != nil || got != want {
		t.Fatalf("copy is at schema version %d, want %d: %v", got, want, err)
	}
	if applied, err := a.Migrate(ctx); err != nil || len(applied) != 0 {
		t.Fatalf("migrations applied to a copy: %v: %v", applied, err)
	}
	if err := a.Emit(ctx, a.Q(), "test", map[string]int{"a": 1}); err != nil {
		t.Fatal(err)
	}
	count := func(st *store.Store) (n int) {
		t.Helper()
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(a) != 1 || count(b) != 0 {
		t.Fatalf("events: %d in the written copy, %d in the other; want 1 and 0", count(a), count(b))
	}
}
