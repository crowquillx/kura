// Package artwork downloads images once into a directory under Kura's data
// directory and serves them from there. The published tree gets copies of
// these files as regular files, because Silo's NFO provider skips a
// symlinked image.
//
// A download is refused unless the URL uses https, has no credentials, and
// names a host on the allow-list. The reply must declare an image content
// type, must be at most MaxBytes long, and its first bytes must be those of
// a JPEG, PNG, WebP or GIF: the extension of the cached file comes from the
// bytes, not from the URL or the header. Redirects are not followed.
//
// The files are images Kura fetched from metadata services. They are never
// media: this package does not read anything under a library or mount root.
package artwork

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// DefaultHosts are the hosts an image may come from. They are the hosts
// the metadata services' own replies point at: AniList serves covers and
// banners from s4.anilist.co, and ani.zip's stills and show images are
// TheTVDB's and TMDB's.
var DefaultHosts = []string{"s4.anilist.co", "artworks.thetvdb.com", "image.tmdb.org"}

const (
	// DefaultMaxBytes caps one image.
	DefaultMaxBytes = 10 << 20
	DefaultInterval = 500 * time.Millisecond
)

var (
	// ErrRefused reports a URL the rules above do not allow. It is not
	// worth trying again.
	ErrRefused = errors.New("artwork: URL is not allowed")
	// ErrNotImage reports a reply that is not an image Kura accepts.
	ErrNotImage = errors.New("artwork: reply is not a JPEG, PNG, WebP or GIF image")
	ErrDisabled = errors.New("artwork: downloads are disabled")
)

// Config configures a Cache.
type Config struct {
	// Dir is the cache directory.
	Dir string
	// Hosts is the allow-list; nil means DefaultHosts.
	Hosts        []string
	AllowPrivate bool
	MaxBytes     int64
	Interval     time.Duration
	// Disabled refuses downloads; cached files are still served.
	Disabled  bool
	OnRequest func(status int, err error)
}

// Cache is the image cache.
type Cache struct {
	cfg Config
	// HTTP performs the downloads. Tests replace its transport and clock.
	HTTP *netguard.Client
}

// New builds a cache.
func New(cfg Config) *Cache {
	if cfg.Hosts == nil {
		cfg.Hosts = DefaultHosts
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	return &Cache{cfg: cfg, HTTP: &netguard.Client{HTTP: netguard.NewHTTPClient(cfg.AllowPrivate, 60*time.Second),
		UserAgent: "kura (anime library manager)", MinInterval: cfg.Interval, MaxBody: cfg.MaxBytes, Retries: 1, OnAttempt: cfg.OnRequest}}
}

// Check reports whether a URL may be downloaded.
func (c *Cache) Check(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: not a URL", ErrRefused)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("%w: only https is allowed", ErrRefused)
	}
	if u.User != nil {
		return fmt.Errorf("%w: credentials in a URL", ErrRefused)
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range c.cfg.Hosts {
		if host == strings.ToLower(h) {
			return nil
		}
	}
	return fmt.Errorf("%w: host %s is not on the allow-list", ErrRefused, host)
}

// Ext returns the extension, without the dot, of image data, going by its
// first bytes; "" for anything that is not a JPEG, PNG, WebP or GIF.
func Ext(b []byte) string {
	switch {
	case len(b) > 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "jpg"
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "webp"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "gif"
	}
	return ""
}

// name is the cache file of a URL, without the extension.
func name(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// Path is where the image of a URL is cached.
func (c *Cache) Path(raw, ext string) string {
	return filepath.Join(c.cfg.Dir, name(raw)+"."+ext)
}

// Fetch downloads the image of a URL into the cache and returns its
// extension and size.
func (c *Cache) Fetch(ctx context.Context, raw string) (ext string, size int64, err error) {
	if err := c.Check(raw); err != nil {
		return "", 0, err
	}
	if c.cfg.Disabled {
		return "", 0, ErrDisabled
	}
	res, err := c.HTTP.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "image/jpeg, image/png, image/webp")
		return req, nil
	})
	if err != nil {
		return "", 0, fmt.Errorf("artwork: %w", err)
	}
	if res.Status != http.StatusOK {
		return "", 0, fmt.Errorf("artwork: %w", &netguard.StatusError{Status: res.Status})
	}
	if ct := strings.ToLower(res.Header.Get("Content-Type")); !strings.HasPrefix(ct, "image/") {
		return "", 0, fmt.Errorf("%w (content type %q)", ErrNotImage, strings.SplitN(ct, ";", 2)[0])
	}
	if ext = Ext(res.Body); ext == "" {
		return "", 0, ErrNotImage
	}
	if err := os.MkdirAll(c.cfg.Dir, 0o755); err != nil {
		return "", 0, err
	}
	final := c.Path(raw, ext)
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, res.Body, 0o644); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	return ext, int64(len(res.Body)), nil
}

// Size returns the size of a cached image without reading it. ok is false
// when the file is not there, is empty or is larger than the cap.
func (c *Cache) Size(raw, ext string) (size int64, ok bool) {
	if ext == "" {
		return 0, false
	}
	info, err := os.Stat(c.Path(raw, ext))
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > c.cfg.MaxBytes {
		return 0, false
	}
	return info.Size(), true
}

// Load reads a cached image. ok is false when Size says so or the bytes are
// not an image's.
func (c *Cache) Load(raw, ext string) (data []byte, ok bool) {
	if _, ok := c.Size(raw, ext); !ok {
		return nil, false
	}
	data, err := os.ReadFile(c.Path(raw, ext)) //kura:allow-content-io reads an image from Kura's own cache, never media
	if err != nil || Ext(data) == "" {
		return nil, false
	}
	return data, true
}
