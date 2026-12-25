package backup

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func archive(t *testing.T) (*bytes.Buffer, Manifest) {
	t.Helper()
	src := t.TempDir()
	write(t, filepath.Join(src, "db"), "database bytes")
	write(t, filepath.Join(src, "datasets", "animap", "abc"), "dataset one")
	write(t, filepath.Join(src, "datasets", "anime-lists", "def"), "dataset two")
	if err := os.Symlink("/elsewhere", filepath.Join(src, "datasets", "link")); err != nil {
		t.Fatal(err)
	}
	tree, err := Tree(filepath.Join(src, "datasets"), "datasets")
	if err != nil || len(tree) != 2 {
		t.Fatalf("tree: %v %v", tree, err)
	}
	if none, err := Tree(filepath.Join(src, "missing"), "images"); err != nil || len(none) != 0 {
		t.Fatalf("a missing directory: %v %v", none, err)
	}
	var buf bytes.Buffer
	m, err := Write(&buf, Manifest{CreatedAt: "2026-12-01T00:00:00.000Z", KuraVersion: "test", SchemaVersion: 11}, append([]Source{{Path: DatabaseName, From: filepath.Join(src, "db")}}, tree...))
	if err != nil {
		t.Fatal(err)
	}
	return &buf, m
}

func TestWriteAndExtract(t *testing.T) {
	buf, m := archive(t)
	if len(m.Files) != 3 || m.Format != Format || m.Files[0].Path != DatabaseName || len(m.Files[0].SHA256) != 64 {
		t.Fatalf("manifest: %+v", m)
	}
	dir := filepath.Join(t.TempDir(), "stage")
	got, err := Extract(bytes.NewReader(buf.Bytes()), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != 11 || got.KuraVersion != "test" || len(got.Files) != 3 {
		t.Errorf("manifest read back: %+v", got)
	}
	for name, want := range map[string]string{DatabaseName: "database bytes", "datasets/animap/abc": "dataset one", "datasets/anime-lists/def": "dataset two"} {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || string(b) != want {
			t.Errorf("%s: %q %v", name, b, err)
		}
	}
	if info, _ := os.Lstat(filepath.Join(dir, DatabaseName)); info.Mode().Perm() != 0o600 {
		t.Errorf("database mode %v", info.Mode())
	}
	// Two archives of the same state are byte-identical.
	if again, _ := archive(t); !bytes.Equal(again.Bytes(), buf.Bytes()) {
		t.Error("the archive is not deterministic")
	}
}

// rebuild writes a tar from entries and, when m is not nil, a manifest.
func rebuild(t *testing.T, entries []tar.Header, bodies []string, m *Manifest) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i, h := range entries {
		h.Size = int64(len(bodies[i]))
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(bodies[i])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if m != nil {
		body, _ := json.Marshal(m)
		if err := tw.WriteHeader(&tar.Header{Name: ManifestName, Size: int64(len(body)), Typeflag: tar.TypeReg, Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		tw.Write(body)
	}
	tw.Close()
	return &buf
}

func TestExtractRefuses(t *testing.T) {
	good, _ := archive(t)
	sum := sha256.Sum256([]byte("db"))
	db := File{Path: DatabaseName, Size: 2, SHA256: hex.EncodeToString(sum[:])}
	cases := []struct {
		name string
		in   *bytes.Buffer
	}{
		{"truncated: no manifest", bytes.NewBuffer(good.Bytes()[:1024])},
		{"not a tar", bytes.NewBufferString(strings.Repeat("not a tar archive ", 100))},
		{"a path that climbs out", rebuild(t, []tar.Header{{Name: "../evil"}}, []string{"x"}, &Manifest{Format: Format})},
		{"an absolute path", rebuild(t, []tar.Header{{Name: "/etc/passwd"}}, []string{"x"}, &Manifest{Format: Format})},
		{"a name outside what a backup holds", rebuild(t, []tar.Header{{Name: "published/show/link.mkv"}}, []string{"x"}, &Manifest{Format: Format})},
		{"a symlink entry", rebuild(t, []tar.Header{{Name: "datasets/x", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}}, []string{""}, &Manifest{Format: Format})},
		{"a file the manifest does not list", rebuild(t, []tar.Header{{Name: DatabaseName}, {Name: "datasets/extra"}}, []string{"db", "x"}, &Manifest{Format: Format, Files: []File{db}})},
		{"a file the manifest lists and the archive lacks", rebuild(t, []tar.Header{{Name: DatabaseName}}, []string{"db"},
			&Manifest{Format: Format, Files: []File{db, {Path: "datasets/gone", Size: 1, SHA256: strings.Repeat("0", 64)}}})},
		{"a checksum that does not match", rebuild(t, []tar.Header{{Name: DatabaseName}}, []string{"dx"}, &Manifest{Format: Format, Files: []File{db}})},
		{"no database", rebuild(t, []tar.Header{{Name: "datasets/a"}}, []string{"db"}, &Manifest{Format: Format, Files: []File{{Path: "datasets/a", Size: 2, SHA256: db.SHA256}}})},
		{"another format", rebuild(t, []tar.Header{{Name: DatabaseName}}, []string{"db"}, &Manifest{Format: 99, Files: []File{db}})},
		{"the same entry twice", rebuild(t, []tar.Header{{Name: DatabaseName}, {Name: DatabaseName}}, []string{"db", "db"}, &Manifest{Format: Format, Files: []File{db}})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Extract(c.in, filepath.Join(t.TempDir(), "stage")); !errors.Is(err, ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
		})
	}
	// One flipped byte in a file body is caught by the checksum.
	raw := append([]byte(nil), good.Bytes()...)
	i := bytes.Index(raw, []byte("dataset one"))
	raw[i] ^= 0x01
	if _, err := Extract(bytes.NewReader(raw), filepath.Join(t.TempDir(), "stage")); !errors.Is(err, ErrInvalid) {
		t.Errorf("a flipped byte: %v", err)
	}
	// The control: the valid minimal archive is accepted.
	if _, err := Extract(rebuild(t, []tar.Header{{Name: DatabaseName}}, []string{"db"}, &Manifest{Format: Format, Files: []File{db}}), filepath.Join(t.TempDir(), "stage")); err != nil {
		t.Errorf("the minimal archive: %v", err)
	}
	for _, p := range []string{"datasets/a/../b", "datasets//a", "datasets/./a", "", "datasets", "images\\x"} {
		if CheckPath(p) == nil {
			t.Errorf("CheckPath(%q) accepted", p)
		}
	}
}

// TestLargeManifest: an archive of so many files that its manifest passes
// 16 MiB is restored. Long names stand in for the number of files.
func TestLargeManifest(t *testing.T) {
	from := filepath.Join(t.TempDir(), "f")
	write(t, from, "x")
	long := "images/" + strings.Repeat(strings.Repeat("d", 250)+"/", 12)
	sources := []Source{{Path: DatabaseName, From: from}}
	for i := range 6000 {
		sources = append(sources, Source{Path: fmt.Sprintf("%s%d.jpg", long, i), From: from})
	}
	var buf bytes.Buffer
	if _, err := Write(&buf, Manifest{}, sources); err != nil {
		t.Fatal(err)
	}
	m, err := Extract(&buf, filepath.Join(t.TempDir(), "stage"))
	if err != nil || len(m.Files) != len(sources) {
		t.Fatalf("%d files, %v", len(m.Files), err)
	}
}
