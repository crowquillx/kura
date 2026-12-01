package artwork

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/testfakes"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func setup(t *testing.T) (*testfakes.ImageHost, *Cache) {
	t.Helper()
	host := testfakes.NewImageHost()
	t.Cleanup(host.Close)
	u, _ := url.Parse(host.URL)
	c := New(Config{Dir: filepath.Join(t.TempDir(), "images"), Hosts: []string{u.Hostname()}, AllowPrivate: true, Interval: time.Millisecond})
	c.HTTP.HTTP = host.Client() // trusts the fake's certificate
	return host, c
}

func TestCheck(t *testing.T) {
	c := New(Config{Dir: t.TempDir()})
	for raw, ok := range map[string]bool{
		"https://s4.anilist.co/file/anilistcdn/media/anime/cover/large/bx20.jpg": true,
		"https://artworks.thetvdb.com/banners/episodes/1.jpg":                    true,
		"https://S4.ANILIST.CO/x.png":                                            true,
		"http://s4.anilist.co/x.jpg":                                             false, // not https
		"https://evil.example/x.jpg":                                             false, // not on the list
		"https://s4.anilist.co.evil.example/x.jpg":                               false,
		"https://user:pw@s4.anilist.co/x.jpg":                                    false,
		"https://127.0.0.1/x.jpg":                                                false,
		"file:///etc/passwd":                                                     false,
		"/relative.jpg":                                                          false,
		"":                                                                       false,
	} {
		if err := c.Check(raw); (err == nil) != ok {
			t.Errorf("Check(%q) = %v, want allowed=%v", raw, err, ok)
		}
		if err := c.Check(raw); err != nil && !errors.Is(err, ErrRefused) {
			t.Errorf("Check(%q): %v is not ErrRefused", raw, err)
		}
	}
}

func TestFetchAndLoad(t *testing.T) {
	host, c := setup(t)
	ctx := context.Background()
	for path, tc := range map[string]struct {
		body []byte
		ext  string
	}{"/p.jpg": {testfakes.TinyJPEG, "jpg"}, "/wrong-name.jpg": {testfakes.TinyPNG, "png"}, "/w": {testfakes.TinyWebP, "webp"}} {
		raw := host.Put(path, tc.body)
		if tc.ext == "webp" {
			host.Types[path] = "image/webp"
		}
		ext, size, err := c.Fetch(ctx, raw)
		if err != nil || ext != tc.ext || size != int64(len(tc.body)) {
			t.Errorf("%s: ext %q size %d err %v", path, ext, size, err)
			continue
		}
		// The extension comes from the bytes, not from the URL.
		data, ok := c.Load(raw, ext)
		if !ok || string(data) != string(tc.body) {
			t.Errorf("%s: not loaded back", path)
		}
		info, err := os.Lstat(c.Path(raw, ext))
		if err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s: cache file: %v", path, err)
		}
	}
	if _, ok := c.Load("https://nowhere/x", "jpg"); ok {
		t.Error("loaded an image that was never fetched")
	}
	entries, _ := os.ReadDir(filepath.Dir(c.Path("x", "jpg")))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temporary file left: %s", e.Name())
		}
	}
}

func TestFetchRefusals(t *testing.T) {
	host, c := setup(t)
	ctx := context.Background()
	c.cfg.MaxBytes, c.HTTP.MaxBody = 64, 64
	html := host.Put("/page.jpg", []byte("<html>not an image</html>"))
	lying := host.Put("/lying.jpg", []byte("plain text"))
	host.Types["/lying.jpg"] = "image/jpeg"
	big := host.Put("/big.jpg", append(append([]byte{}, testfakes.TinyJPEG...), make([]byte, 100)...))
	svg := host.Put("/x.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	host.Types["/x.svg"] = "image/svg+xml"
	for name, raw := range map[string]string{"an HTML page": html, "text labelled as JPEG": lying, "an SVG": svg} {
		if _, _, err := c.Fetch(ctx, raw); !errors.Is(err, ErrNotImage) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := c.Fetch(ctx, big); err == nil {
		t.Error("an image over the cap was accepted")
	}
	if _, _, err := c.Fetch(ctx, host.URL+"/missing.jpg"); err == nil || errors.Is(err, ErrNotImage) || errors.Is(err, ErrRefused) {
		t.Errorf("a 404: %v", err)
	}
	before := host.Total()
	// A URL the rules refuse is never requested.
	if _, _, err := c.Fetch(ctx, strings.Replace(html, "https://", "http://", 1)); !errors.Is(err, ErrRefused) {
		t.Errorf("http: %v", err)
	}
	if _, _, err := c.Fetch(ctx, "https://other.example/x.jpg"); !errors.Is(err, ErrRefused) {
		t.Errorf("other host: %v", err)
	}
	if host.Total() != before {
		t.Error("a refused URL was requested")
	}
	if entries, _ := os.ReadDir(c.cfg.Dir); len(entries) != 0 {
		t.Errorf("a refused image reached the cache: %d files", len(entries))
	}
}

func TestExt(t *testing.T) {
	for want, b := range map[string][]byte{"jpg": testfakes.TinyJPEG, "png": testfakes.TinyPNG, "webp": testfakes.TinyWebP, "gif": []byte("GIF89a....")} {
		if got := Ext(b); got != want {
			t.Errorf("Ext = %q, want %q", got, want)
		}
	}
	for _, b := range [][]byte{nil, []byte("RIFF....WAVE"), []byte("<svg"), {0xFF, 0xD8}} {
		if got := Ext(b); got != "" {
			t.Errorf("Ext(%q) = %q", b, got)
		}
	}
}
