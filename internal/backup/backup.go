// Package backup writes and restores an archive of Kura's own state: the
// database, the raw dataset files, optionally the image cache and the
// secret key. It reads and writes files under Kura's data directory only,
// never anything on a library root or a mount; each such call carries the
// source-lint directive with its reason.
//
// The archive is a tar stream. Its last entry is manifest.json, which lists
// every other entry with its size and SHA-256: a writer can stream a file
// and learn its checksum in the same pass, and a reader accepts nothing
// until the manifest has confirmed every byte it extracted.
package backup

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Format is the version of the archive layout.
const Format = 1

// ManifestName is the name of the last entry of an archive.
const ManifestName = "manifest.json"

// Names of entries, and the directories entries may live in.
const (
	DatabaseName = "kura.db"
	KeyName      = "secret.key"
)

// allowedDirs are the directories of the data directory an archive may
// hold files of.
var allowedDirs = []string{"datasets", "images", "anidb/images"}

// File is one entry of an archive.
type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest describes an archive.
type Manifest struct {
	Format        int    `json:"format"`
	CreatedAt     string `json:"created_at"`
	KuraVersion   string `json:"kura_version"`
	SchemaVersion int    `json:"schema_version"`
	WithImages    bool   `json:"with_images"`
	// WithKey says that the archive holds secret.key. Without it the
	// secrets in the database are ciphertext nobody but the holder of the
	// key file can read.
	WithKey bool   `json:"with_key"`
	Files   []File `json:"files"`
}

// Source is one file to put into an archive: Path is the name inside the
// archive, From the file on disk.
type Source struct {
	Path string
	From string
}

// ErrInvalid reports an archive that cannot be restored: damaged, tampered
// with, or not a Kura backup.
var ErrInvalid = errors.New("backup: the archive is not valid")

// maxFile bounds one entry (64 GiB): a tar header claiming more is refused
// before anything is written.
const maxFile = 64 << 30

// maxManifest bounds the manifest, which is read into memory: about 200
// bytes for each file of the archive.
const maxManifest = 512 << 20

// CheckPath reports whether p is a name an archive may contain: the
// database, the key, the manifest, or a clean relative path under one of
// the allowed directories.
func CheckPath(p string) error {
	if p == DatabaseName || p == KeyName || p == ManifestName {
		return nil
	}
	if p == "" || path.IsAbs(p) || path.Clean(p) != p || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return fmt.Errorf("%w: entry name %q", ErrInvalid, p)
	}
	for _, c := range strings.Split(p, "/") {
		if c == ".." || c == "." || c == "" {
			return fmt.Errorf("%w: entry name %q", ErrInvalid, p)
		}
	}
	for _, d := range allowedDirs {
		if strings.HasPrefix(p, d+"/") {
			return nil
		}
	}
	return fmt.Errorf("%w: entry %q is outside what a backup holds", ErrInvalid, p)
}

// Tree lists the regular files under dir as sources named prefix/<relative
// path>, sorted. A directory that does not exist yields nothing. Links and
// other special files are skipped: a backup holds Kura's own files only.
func Tree(dir, prefix string) ([]Source, error) {
	var out []Source
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == dir {
				return filepath.SkipAll
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, Source{Path: path.Join(prefix, filepath.ToSlash(rel)), From: p})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, err
}

// Write streams an archive of the sources to w and returns the manifest it
// ended with. m supplies the descriptive fields; Files is filled here.
func Write(w io.Writer, m Manifest, sources []Source) (Manifest, error) {
	m.Format = Format
	m.Files = nil
	tw := tar.NewWriter(w)
	seen := map[string]bool{}
	mod := time.Unix(0, 0)
	if t, err := time.Parse(time.RFC3339Nano, m.CreatedAt); err == nil {
		mod = t
	}
	for _, src := range sources {
		if err := CheckPath(src.Path); err != nil || src.Path == ManifestName {
			return m, fmt.Errorf("backup: source %q cannot be archived", src.Path)
		}
		if seen[src.Path] {
			return m, fmt.Errorf("backup: source %q is listed twice", src.Path)
		}
		seen[src.Path] = true
		f, err := os.Open(src.From) //kura:allow-content-io reads one of Kura's own files in its data directory (database snapshot, dataset, cached image, key) to archive it; never media
		if err != nil {
			return m, err
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			if err == nil {
				err = fmt.Errorf("backup: %s is not a regular file", src.From)
			}
			return m, err
		}
		mode := int64(0o644)
		if src.Path == DatabaseName || src.Path == KeyName {
			mode = 0o600
		}
		if err := tw.WriteHeader(&tar.Header{Name: src.Path, Mode: mode, Size: info.Size(), ModTime: mod, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			f.Close()
			return m, err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(tw, h), io.LimitReader(f, info.Size()))
		f.Close()
		if err != nil {
			return m, fmt.Errorf("backup: %s: %w", src.Path, err)
		}
		if n != info.Size() {
			return m, fmt.Errorf("backup: %s changed while it was read", src.Path)
		}
		m.Files = append(m.Files, File{Path: src.Path, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
	}
	body, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return m, err
	}
	if len(body) > maxManifest {
		return m, fmt.Errorf("backup: %d files are too many for one archive", len(m.Files))
	}
	if err := tw.WriteHeader(&tar.Header{Name: ManifestName, Mode: 0o644, Size: int64(len(body)), ModTime: mod, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return m, err
	}
	if _, err := tw.Write(body); err != nil {
		return m, err
	}
	return m, tw.Close()
}

// Extract reads an archive from r into dir, which must be empty or absent,
// and verifies it: every entry has an allowed name and is a regular file,
// the manifest is the last entry, and every file the manifest lists was
// extracted with exactly the listed size and checksum, with nothing extra.
// On any failure dir is left for the caller to remove and nothing in it may
// be used.
func Extract(r io.Reader, dir string) (Manifest, error) {
	var m Manifest
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return m, err
	}
	got := map[string]File{}
	tr := tar.NewReader(r)
	haveManifest := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return m, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if haveManifest {
			return m, fmt.Errorf("%w: entries follow the manifest", ErrInvalid)
		}
		if err := CheckPath(hdr.Name); err != nil {
			return m, err
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size < 0 || hdr.Size > maxFile {
			return m, fmt.Errorf("%w: entry %q is not a regular file of a sane size", ErrInvalid, hdr.Name)
		}
		if hdr.Name == ManifestName {
			if hdr.Size > maxManifest {
				return m, fmt.Errorf("%w: the manifest is larger than %d bytes", ErrInvalid, maxManifest)
			}
			body, err := io.ReadAll(tr) //kura:allow-content-io reads the manifest entry of a backup archive, never media
			if err != nil {
				return m, fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			if err := json.Unmarshal(body, &m); err != nil {
				return m, fmt.Errorf("%w: manifest: %v", ErrInvalid, err)
			}
			haveManifest = true
			continue
		}
		if _, dup := got[hdr.Name]; dup {
			return m, fmt.Errorf("%w: entry %q appears twice", ErrInvalid, hdr.Name)
		}
		dst := filepath.Join(dir, filepath.FromSlash(hdr.Name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return m, err
		}
		mode := fs.FileMode(0o644)
		if hdr.Name == DatabaseName || hdr.Name == KeyName {
			mode = 0o600
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) //kura:allow-content-io writes one of Kura's own files into a staging directory inside its data directory while restoring a backup
		if err != nil {
			return m, err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(tr, hdr.Size))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return m, fmt.Errorf("%w: %s: %v", ErrInvalid, hdr.Name, err)
		}
		got[hdr.Name] = File{Path: hdr.Name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}
	}
	if !haveManifest {
		return m, fmt.Errorf("%w: it has no manifest (truncated, or not a Kura backup)", ErrInvalid)
	}
	if m.Format != Format {
		return m, fmt.Errorf("%w: archive format %d, this build reads %d", ErrInvalid, m.Format, Format)
	}
	listed := map[string]bool{}
	for _, f := range m.Files {
		g, ok := got[f.Path]
		switch {
		case listed[f.Path]:
			return m, fmt.Errorf("%w: the manifest lists %q twice", ErrInvalid, f.Path)
		case !ok:
			return m, fmt.Errorf("%w: %q is in the manifest and not in the archive", ErrInvalid, f.Path)
		case g.Size != f.Size || g.SHA256 != f.SHA256:
			return m, fmt.Errorf("%w: %q does not match its checksum", ErrInvalid, f.Path)
		}
		listed[f.Path] = true
	}
	for name := range got {
		if !listed[name] {
			return m, fmt.Errorf("%w: %q is in the archive and not in the manifest", ErrInvalid, name)
		}
	}
	if !listed[DatabaseName] {
		return m, fmt.Errorf("%w: it holds no database", ErrInvalid)
	}
	return m, nil
}
