package anidb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// DefaultImageURL is the base of AniDB's image CDN. It is not in the
// research document and the terms for automated downloads are unknown
// (docs/research.md, unresolved list), which is why image download is off
// unless the operator turns it on.
const DefaultImageURL = "https://cdn.anidb.net/images/main"

const (
	DefaultImageMaxBytes    = 4 << 20
	DefaultImageDailyBudget = 50
)

// ImagesConfig configures the poster downloader.
type ImagesConfig struct {
	// Enabled is setting metadata.anidb_images. Off means ErrDisabled for
	// downloads; files already cached are still served.
	Enabled bool
	BaseURL string
	// Dir is the cache directory, under Kura's data directory.
	Dir          string
	AllowPrivate bool
	MaxBytes     int64
	Interval     time.Duration
	DailyBudget  int
	BanBackoff   time.Duration
}

// Images downloads posters into a cache directory, one request at a time.
type Images struct {
	cfg     ImagesConfig
	lim     *Limiter
	clock   Clock
	http    *netguard.Client
	metrics *Metrics
}

// NewImages builds the poster downloader.
func NewImages(cfg ImagesConfig, d Deps) *Images {
	d.normalize()
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultImageURL
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultImageMaxBytes
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultHTTPInterval
	}
	if cfg.DailyBudget <= 0 {
		cfg.DailyBudget = DefaultImageDailyBudget
	}
	if cfg.BanBackoff <= 0 {
		cfg.BanBackoff = DefaultBanBackoff
	}
	return &Images{cfg: cfg, clock: d.Clock, metrics: d.Metrics,
		lim: &Limiter{Channel: "images", MinInterval: cfg.Interval, DailyBudget: cfg.DailyBudget, Clock: d.Clock, Store: d.State, Metrics: d.Metrics},
		http: &netguard.Client{HTTP: netguard.NewHTTPClient(cfg.AllowPrivate, 30*time.Second), UserAgent: "kura (anime library manager)",
			Retries: -1, MaxBody: cfg.MaxBytes}}
}

// Limiter exposes the channel's limiter.
func (i *Images) Limiter() *Limiter { return i.lim }

// imageExt returns the file extension of image data, going by its first
// bytes and not by what a server or a name claims; "" for anything that is
// not a JPEG, PNG, WebP or GIF.
func imageExt(data []byte) string {
	switch http.DetectContentType(data) {
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	}
	return ""
}

func (i *Images) path(name string) string { return filepath.Join(i.cfg.Dir, name) }

// Cached returns the cached poster of that name and its extension; ok is
// false when it is not in the cache. It never sends a request.
func (i *Images) Cached(name string) (data []byte, ext string, ok bool) {
	if i == nil || i.cfg.Dir == "" || !ValidPictureName(name) {
		return nil, "", false
	}
	data, err := os.ReadFile(i.path(name)) //kura:allow-content-io reads a poster from Kura's own cache directory under the data dir
	if err != nil || int64(len(data)) > i.cfg.MaxBytes {
		return nil, "", false
	}
	if ext = imageExt(data); ext == "" {
		return nil, "", false
	}
	return data, ext, true
}

// Poster returns the poster of that name, downloading it once. A name that
// was refused is not asked for again within a day.
func (i *Images) Poster(ctx context.Context, name string) (data []byte, ext string, err error) {
	if !ValidPictureName(name) {
		return nil, "", errors.New("anidb: not a picture name")
	}
	if data, ext, ok := i.Cached(name); ok {
		i.metrics.cacheHit("images")
		return data, ext, nil
	}
	if !i.cfg.Enabled {
		return nil, "", ErrDisabled
	}
	if i.cfg.Dir == "" {
		return nil, "", ErrNotConfigured
	}
	miss := i.path(name) + ".missing"
	if st, err := os.Stat(miss); err == nil && i.clock.Now().Sub(st.ModTime()) < MinRefetch {
		i.metrics.cacheHit("images")
		return nil, "", ErrNotFound
	}
	if err := i.lim.Acquire(ctx); err != nil {
		return nil, "", err
	}
	target := netguard.JoinURL(i.cfg.BaseURL, name)
	res, err := i.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, errors.New("anidb: the image URL is not valid")
		}
		req.Header.Set("Accept", "image/jpeg, image/png, image/webp, image/gif")
		return req, nil
	})
	var se *netguard.StatusError
	switch {
	case errors.As(err, &se) && se.Status > http.StatusInternalServerError:
		i.metrics.request("images", "error")
		i.lim.Fail(ctx, BackoffServer, fmt.Sprintf("HTTP %d", se.Status), 15*time.Minute, 24*time.Hour)
		return nil, "", &ServerError{Code: se.Status, Text: "HTTP status"}
	case se != nil || (err == nil && res.Status == http.StatusForbidden):
		// A refusal from the CDN (403, 429, or 500 as the HTTP API reports
		// a ban) is treated like a ban: stop asking.
		i.metrics.request("images", "banned")
		return nil, "", i.lim.Backoff(ctx, BackoffBanned, fmt.Sprintf("HTTP %d", res.Status), i.cfg.BanBackoff)
	case errors.Is(err, netguard.ErrBodyTooLarge):
		i.metrics.request("images", "error")
		i.markMissing(miss)
		return nil, "", fmt.Errorf("anidb: the image is larger than %d bytes", i.cfg.MaxBytes)
	case err != nil:
		i.metrics.request("images", "error")
		if ctx.Err() == nil {
			i.lim.Fail(ctx, BackoffTimeout, "no HTTP response", time.Minute, time.Hour)
		}
		return nil, "", fmt.Errorf("anidb: image request failed: %w", err)
	case res.Status != http.StatusOK:
		i.metrics.request("images", "not_found")
		i.markMissing(miss)
		return nil, "", ErrNotFound
	}
	ct, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	ext = imageExt(res.Body)
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "image/") || ext == "" {
		i.metrics.request("images", "error")
		i.markMissing(miss)
		return nil, "", fmt.Errorf("%w: the reply is not an image", ErrProtocol)
	}
	i.metrics.request("images", "ok")
	i.lim.Success(ctx)
	if err := os.MkdirAll(i.cfg.Dir, 0o750); err != nil {
		return nil, "", fmt.Errorf("anidb: image cache: %w", err)
	}
	tmp := i.path(name) + ".tmp"
	if err := os.WriteFile(tmp, res.Body, 0o640); err != nil {
		return nil, "", fmt.Errorf("anidb: image cache: %w", err)
	}
	if err := os.Rename(tmp, i.path(name)); err != nil {
		return nil, "", fmt.Errorf("anidb: image cache: %w", err)
	}
	_ = os.Remove(miss)
	return res.Body, ext, nil
}

func (i *Images) markMissing(path string) {
	if err := os.MkdirAll(i.cfg.Dir, 0o750); err != nil {
		return
	}
	_ = os.WriteFile(path, nil, 0o640)
	now := i.clock.Now()
	_ = os.Chtimes(path, now, now)
}
