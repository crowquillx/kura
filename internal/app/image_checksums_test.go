package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// cacheFiles are the files of the image cache.
func (m *metaRig) cacheFiles() []string {
	m.t.Helper()
	got, err := filepath.Glob(filepath.Join(m.a.DataDir, "images", "*"))
	m.must(err)
	if len(got) < 4 {
		m.t.Fatalf("only %d cached images", len(got))
	}
	return got
}

func (m *metaRig) checksums() map[string]string {
	m.t.Helper()
	rows, err := m.a.Store.Q().ListMetadataImages(m.ctx)
	m.must(err)
	out := map[string]string{}
	for _, r := range rows {
		if r.State == "ok" {
			out[r.Url] = r.Checksum
		}
	}
	return out
}

// consistent checks that every published file is what the manifest says.
func (m *metaRig) consistent() {
	m.t.Helper()
	_, files := m.tree()
	owned, err := m.a.Store.Owned(m.ctx, m.pres.ID)
	m.must(err)
	for rel, body := range files {
		if o := owned.Files[rel]; o.Sum != publish.SumContent([]byte(body)) || o.Size != int64(len(body)) {
			m.t.Errorf("%s is not what the manifest records: %+v", rel, o)
		}
	}
	if len(owned.Files) != len(files) {
		m.t.Errorf("%d files on disk, %d in the manifest", len(files), len(owned.Files))
	}
}

var imageDamage = map[string]func(path string, b []byte) error{
	"missing":   func(p string, _ []byte) error { return os.Remove(p) },
	"truncated": func(p string, b []byte) error { return os.WriteFile(p, b[:len(b)-1], 0o644) },
	"corrupt": func(p string, b []byte) error {
		return os.WriteFile(p, append(b[:len(b)-1:len(b)-1], b[len(b)-1]^1), 0o644)
	},
	"replaced": func(p string, b []byte) error { return os.WriteFile(p, bytes.Repeat([]byte("z"), len(b)), 0o644) },
	"another": func(p string, _ []byte) error {
		return os.WriteFile(p, append([]byte("GIF89a"), make([]byte, 40)...), 0o644)
	},
}

func damageAll(m *metaRig, how string) {
	m.t.Helper()
	for _, p := range m.cacheFiles() {
		b, err := os.ReadFile(p)
		m.must(err)
		m.must(imageDamage[how](p, b))
	}
}

// Once the checksums are stored a plan opens no cached image, and damage to
// the cache neither reaches a published image nor removes one.
func TestDamagedImageCacheLeavesPublishedImages(t *testing.T) {
	for _, mode := range []string{library.ModeFranchise, library.ModeAniDB} {
		for how := range imageDamage {
			t.Run(mode+"/"+how, func(t *testing.T) {
				t.Parallel()
				m := newMetaRig(t, mode)
				m.acquire(shiro1, shiroSize+1, "")
				m.acquire(zoku1, shiroSize+2, "")
				m.refreshAll()
				m.publishAll()
				m.consistent()
				links, files := m.tree()
				for url, sum := range m.checksums() {
					if sum == "" {
						t.Errorf("no checksum was stored for %s", url)
					}
				}
				damageAll(m, how)
				if out := m.plan(); len(out.Plan.Ops) != 0 {
					t.Errorf("a plan over a damaged cache has work: %v", out.OpCounts)
				}
				if out := m.publishAll(); out.Result.Counts.Changed != 0 {
					t.Errorf("a publish over a damaged cache changed the tree: %+v", out.Result.Counts)
				}
				links2, files2 := m.tree()
				if len(links2) != len(links) || len(files2) != len(files) {
					t.Errorf("%d links and %d files, had %d and %d", len(links2), len(files2), len(links), len(files))
				}
				for rel, body := range files {
					if files2[rel] != body {
						t.Errorf("%s changed", rel)
					}
				}
			})
		}
	}
}

// Nothing damaged is published for the first time, and the publish goes on
// without it.
func TestDamagedImagesAreNotPublished(t *testing.T) {
	for how := range imageDamage {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			m := newMetaRig(t, library.ModeFranchise)
			m.acquire(shiro1, shiroSize+1, "")
			m.refreshAll()
			before := m.plan() // stores the checksums
			damageAll(m, how)
			out := m.publishAll()
			links, files := m.tree()
			if out.Result.Counts.Failed != 0 || len(links) != 1 {
				t.Fatalf("publish: %+v, %d links", out.Result.Counts, len(links))
			}
			for rel := range files {
				if !strings.HasSuffix(rel, ".nfo") {
					t.Errorf("%s was published from a damaged cache", rel)
				}
			}
			// What the size gives away is not even planned; the rest is found
			// out when it is read.
			nfos := len(files)
			if planned := out.OpCounts["write_file"]; (how == "corrupt" || how == "replaced") == (planned == nfos) {
				t.Errorf("%d writes planned for %d files", planned, nfos)
			}
			if before.OpCounts["write_file"] <= len(files) {
				t.Errorf("the test damaged nothing: %d writes planned, %d files", before.OpCounts["write_file"], len(files))
			}
			m.consistent()
		})
	}
}

// Rows from before the checksum column are filled in by the first plan that
// needs them, only from a file that is still the one downloaded.
func TestImageChecksumsFillInLazily(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.acquire(shiro1, shiroSize+1, "")
	m.refreshAll()
	m.plan()
	want := m.checksums()
	jpg := publish.SumContent(testfakes.TinyJPEG)
	for url, sum := range want {
		if sum != jpg {
			t.Errorf("%s has checksum %q", url, sum)
		}
	}
	clearSums := func() {
		rows, err := m.a.Store.Q().ListMetadataImages(m.ctx)
		m.must(err)
		for _, r := range rows {
			m.must(m.a.Store.Q().SetMetadataImageChecksum(m.ctx, db.SetMetadataImageChecksumParams{Url: r.Url, Ext: r.Ext, Size: r.Size}))
		}
	}
	clearSums()
	m.plan()
	for url, sum := range m.checksums() {
		if sum != want[url] {
			t.Errorf("%s was not filled in again: %q", url, sum)
		}
	}
	m.publishAll()
	_, files := m.tree()
	for _, how := range []string{"truncated", "replaced"} { // another size, and not an image
		clearSums()
		damageAll(m, how)
		m.publishAll()
		for url, sum := range m.checksums() {
			if sum != "" {
				t.Errorf("%s: the checksum of a damaged file was stored for %s", how, url)
			}
		}
		if _, now := m.tree(); len(now) != len(files) {
			t.Errorf("%s: %d files, had %d", how, len(now), len(files))
		}
	}
	m.consistent()
}
