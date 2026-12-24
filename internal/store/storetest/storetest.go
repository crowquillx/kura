// Package storetest gives tests a database that is already migrated.
//
// Applying every migration costs a test far more than what it tests: SQLite
// is modernc.org/sqlite, Go code, and the race detector instruments all of
// it. One database per test binary is migrated and the others are copies of
// its file, on which store.Open finds nothing left to apply.
//
// Tests about migrations, or about a data directory's first start, open an
// empty directory with store.Open instead.
package storetest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/crowquillx/kura/internal/store"
)

const fileName = "kura.db"

// template is the content of a freshly migrated, closed database.
var template = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "kura-storetest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, fileName)
	st, err := store.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	// Closing the last connection moves the write-ahead log into the file.
	if err := st.Close(); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path + "-wal"); err == nil && info.Size() > 0 {
		return nil, fmt.Errorf("storetest: %d bytes are left in the write-ahead log", info.Size())
	}
	return os.ReadFile(path) //kura:allow-content-io reads the database this function just wrote
})

// Dir returns a new temporary data directory that holds a migrated kura.db.
func Dir(t testing.TB) string {
	t.Helper()
	body, err := template()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fileName), body, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Path returns the database file in a new Dir.
func Path(t testing.TB) string {
	t.Helper()
	return filepath.Join(Dir(t), fileName)
}
