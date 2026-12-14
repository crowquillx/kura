package anidb

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// DefaultHTTPURL is the HTTP API endpoint: plain HTTP on port 9001
// (docs/research/anidb-identification.md, section 1.6).
const DefaultHTTPURL = "http://api.anidb.net:9001/httpapi"

// Defaults of the HTTP channel. The research reports "one request every
// two seconds" and "the same dataset at most once a day" second-hand; Kura
// keeps a wider margin on both.
const (
	DefaultHTTPInterval    = 4 * time.Second
	DefaultHTTPDailyBudget = 100
	DefaultBanBackoff      = 24 * time.Hour
	DefaultAgeFinished     = 7 * 24 * time.Hour
	DefaultAgeAiring       = 24 * time.Hour
	// MinRefetch is the floor no caller and no setting goes below: the
	// same anime is never requested twice within it.
	MinRefetch = 24 * time.Hour
	maxXMLBody = 16 << 20
)

// CacheEntry is one stored reply of request=anime.
type CacheEntry struct {
	AID       int
	FetchedAt time.Time
	// NotFound records that AniDB has no such anime; Body is then empty.
	NotFound bool
	// Finished is Anime.Finished at the time of the fetch.
	Finished bool
	// Body is the XML document, gzip-compressed.
	Body []byte
}

// Cache persists replies of the HTTP API.
type Cache interface {
	// Get returns nil when nothing is stored for the anime.
	Get(ctx context.Context, aid int) (*CacheEntry, error)
	Put(ctx context.Context, e CacheEntry) error
}

// MemCache is a Cache in memory, for tests and one-off use.
type MemCache struct {
	mu sync.Mutex
	m  map[int]CacheEntry
}

func (c *MemCache) Get(_ context.Context, aid int) (*CacheEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[aid]
	if !ok {
		return nil, nil
	}
	return &e, nil
}

func (c *MemCache) Put(_ context.Context, e CacheEntry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[int]CacheEntry{}
	}
	c.m[e.AID] = e
	return nil
}

// HTTPConfig configures the HTTP API client.
type HTTPConfig struct {
	// Enabled is the switch of the channel; off means ErrDisabled.
	Enabled bool
	// Client and ClientVer are the client name and version registered at
	// AniDB for the HTTP API. Empty means ErrNotConfigured.
	Client    string
	ClientVer int
	// BaseURL is DefaultHTTPURL unless a test replaces it.
	BaseURL      string
	AllowPrivate bool
	// Interval, DailyBudget, BanBackoff, AgeFinished and AgeAiring default
	// to the constants above. AgeFinished and AgeAiring are raised to
	// MinRefetch when lower.
	Interval    time.Duration
	DailyBudget int
	BanBackoff  time.Duration
	AgeFinished time.Duration
	AgeAiring   time.Duration
	Timeout     time.Duration
}

func (c *HTTPConfig) normalize() {
	if c.BaseURL == "" {
		c.BaseURL = DefaultHTTPURL
	}
	if c.Interval <= 0 {
		c.Interval = DefaultHTTPInterval
	}
	if c.DailyBudget <= 0 {
		c.DailyBudget = DefaultHTTPDailyBudget
	}
	if c.BanBackoff <= 0 {
		c.BanBackoff = DefaultBanBackoff
	}
	if c.AgeFinished < MinRefetch {
		c.AgeFinished = max(DefaultAgeFinished, MinRefetch)
	}
	if c.AgeAiring < MinRefetch {
		c.AgeAiring = max(DefaultAgeAiring, MinRefetch)
	}
	if c.Timeout <= 0 {
		c.Timeout = 30 * time.Second
	}
}

// HTTP is the HTTP API client. Keep one per configuration.
type HTTP struct {
	cfg     HTTPConfig
	lim     *Limiter
	cache   Cache
	clock   Clock
	http    *netguard.Client
	metrics *Metrics
}

// Deps are what a client needs from its owner.
type Deps struct {
	State   StateStore
	Cache   Cache // HTTP client only
	Clock   Clock
	Metrics *Metrics
}

func (d *Deps) normalize() {
	if d.Clock == nil {
		d.Clock = realClock{}
	}
	if d.State == nil {
		d.State = &MemState{}
	}
	if d.Cache == nil {
		d.Cache = &MemCache{}
	}
}

// NewHTTP builds the HTTP API client.
func NewHTTP(cfg HTTPConfig, d Deps) *HTTP {
	cfg.normalize()
	d.normalize()
	return &HTTP{cfg: cfg, cache: d.Cache, clock: d.Clock, metrics: d.Metrics,
		lim: &Limiter{Channel: "http", MinInterval: cfg.Interval, DailyBudget: cfg.DailyBudget, Clock: d.Clock, Store: d.State, Metrics: d.Metrics},
		// The limiter above is the only rate limit and nothing is retried:
		// a second attempt is a second request.
		http: &netguard.Client{HTTP: netguard.NewHTTPClient(cfg.AllowPrivate, cfg.Timeout), UserAgent: "kura (anime library manager)",
			Retries: -1, MaxBody: maxXMLBody}}
}

// Limiter exposes the channel's limiter, for status and for the reset that
// follows a configuration change.
func (h *HTTP) Limiter() *Limiter { return h.lim }

func (h *HTTP) ready() error {
	switch {
	case !h.cfg.Enabled:
		return ErrDisabled
	case strings.TrimSpace(h.cfg.Client) == "" || h.cfg.ClientVer <= 0:
		return ErrNotConfigured
	}
	return nil
}

// FetchInfo says where an answer came from.
type FetchInfo struct {
	FromCache bool      `json:"from_cache"`
	FetchedAt time.Time `json:"fetched_at"`
}

func gunzip(b []byte, limit int64) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, limit+1)) //kura:allow-content-io inflates an HTTP reply or Kura's own cache row held in memory, never a file
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > limit {
		return nil, fmt.Errorf("%w: the document is larger than %d bytes", ErrProtocol, limit)
	}
	return out, nil
}

func gzipBytes(b []byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return buf.Bytes()
}

func (h *HTTP) fromEntry(e *CacheEntry) (*Anime, error) {
	if e.NotFound {
		return nil, ErrNotFound
	}
	body, err := gunzip(e.Body, maxXMLBody)
	if err != nil {
		return nil, fmt.Errorf("anidb: cached reply for anime %d is unreadable: %w", e.AID, err)
	}
	return ParseAnime(body)
}

// Cached returns the stored answer for an anime without any request; nil
// when there is none.
func (h *HTTP) Cached(ctx context.Context, aid int) (*Anime, FetchInfo, error) {
	e, err := h.cache.Get(ctx, aid)
	if err != nil || e == nil {
		return nil, FetchInfo{}, err
	}
	a, err := h.fromEntry(e)
	return a, FetchInfo{FromCache: true, FetchedAt: e.FetchedAt}, err
}

// Due reports whether a request for the anime would be sent now, going by
// the cache alone: nothing is stored, or what is stored has reached its
// re-fetch age. force lowers that age to MinRefetch.
func (h *HTTP) Due(ctx context.Context, aid int, force bool) (bool, error) {
	e, err := h.cache.Get(ctx, aid)
	if err != nil {
		return false, err
	}
	return e == nil || h.clock.Now().Sub(e.FetchedAt) >= h.minAge(e, force), nil
}

// EntryDue is Due for a cache entry the caller already holds; nil means
// nothing is stored.
func (h *HTTP) EntryDue(e *CacheEntry, force bool) bool {
	return e == nil || h.clock.Now().Sub(e.FetchedAt) >= h.minAge(e, force)
}

func (h *HTTP) minAge(e *CacheEntry, force bool) time.Duration {
	age := h.cfg.AgeAiring
	if e.Finished || e.NotFound {
		age = h.cfg.AgeFinished
	}
	if force {
		age = MinRefetch
	}
	if age < MinRefetch {
		age = MinRefetch
	}
	return age
}

// Anime returns the anime with its episode list. A stored answer younger
// than its re-fetch age (7 days for a finished anime, 1 day for an airing
// one) is returned without a request. force lowers that age to MinRefetch,
// 24 hours, and no further: no caller can make Kura ask AniDB for the same
// anime twice within a day.
func (h *HTTP) Anime(ctx context.Context, aid int, force bool) (*Anime, FetchInfo, error) {
	if err := h.ready(); err != nil {
		return nil, FetchInfo{}, err
	}
	if aid <= 0 {
		return nil, FetchInfo{}, errors.New("anidb: the anime ID must be positive")
	}
	e, err := h.cache.Get(ctx, aid)
	if err != nil {
		return nil, FetchInfo{}, fmt.Errorf("anidb: read cache: %w", err)
	}
	if e != nil && h.clock.Now().Sub(e.FetchedAt) < h.minAge(e, force) {
		h.metrics.cacheHit("http")
		a, err := h.fromEntry(e)
		return a, FetchInfo{FromCache: true, FetchedAt: e.FetchedAt}, err
	}
	if err := h.lim.Acquire(ctx); err != nil {
		return nil, FetchInfo{}, err
	}
	target := h.cfg.BaseURL + "?" + url.Values{"request": {"anime"}, "client": {h.cfg.Client}, "clientver": {strconv.Itoa(h.cfg.ClientVer)},
		"protover": {"1"}, "aid": {strconv.Itoa(aid)}}.Encode()
	res, err := h.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, errors.New("anidb: the HTTP API URL is not valid")
		}
		return req, nil
	})
	now := h.clock.Now()
	var se *netguard.StatusError
	switch {
	case errors.As(err, &se) && se.Status == http.StatusInternalServerError:
		// The ban notice is reported with status 500.
		h.metrics.request("http", "banned")
		return nil, FetchInfo{}, h.lim.Backoff(ctx, BackoffBanned, "HTTP 500", h.cfg.BanBackoff)
	case errors.As(err, &se):
		h.metrics.request("http", "error")
		h.lim.Fail(ctx, BackoffServer, fmt.Sprintf("HTTP %d", se.Status), 15*time.Minute, 24*time.Hour)
		return nil, FetchInfo{}, &ServerError{Code: se.Status, Text: "HTTP status"}
	case err != nil:
		h.metrics.request("http", "error")
		if ctx.Err() == nil {
			h.lim.Fail(ctx, BackoffTimeout, "no HTTP response", time.Minute, time.Hour)
		}
		return nil, FetchInfo{}, fmt.Errorf("anidb: HTTP request failed: %w", err)
	case res.Status != http.StatusOK:
		h.metrics.request("http", "error")
		h.lim.Fail(ctx, BackoffServer, fmt.Sprintf("HTTP %d", res.Status), 15*time.Minute, 24*time.Hour)
		return nil, FetchInfo{}, &ServerError{Code: res.Status, Text: "HTTP status"}
	}
	body := res.Body
	if len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
		if body, err = gunzip(body, maxXMLBody); err != nil {
			h.metrics.request("http", "error")
			return nil, FetchInfo{}, fmt.Errorf("%w: the gzip body is unreadable", ErrProtocol)
		}
	}
	a, err := ParseAnime(body)
	var re *RemoteError
	switch {
	case errors.As(err, &re) && re.banned():
		h.metrics.request("http", "banned")
		return nil, FetchInfo{}, h.lim.Backoff(ctx, BackoffBanned, re.Text, h.cfg.BanBackoff)
	case errors.As(err, &re) && re.notFound():
		h.metrics.request("http", "not_found")
		h.lim.Success(ctx)
		if err := h.cache.Put(ctx, CacheEntry{AID: aid, FetchedAt: now, NotFound: true, Body: []byte{}}); err != nil {
			return nil, FetchInfo{}, fmt.Errorf("anidb: write cache: %w", err)
		}
		return nil, FetchInfo{FetchedAt: now}, ErrNotFound
	case errors.As(err, &re):
		// Any other error document is about the client itself (an unknown
		// or outdated client name). Asking again would only repeat it.
		h.metrics.request("http", "refused")
		h.lim.Backoff(ctx, BackoffClient, re.Text, time.Hour)
		return nil, FetchInfo{}, re
	case err != nil:
		h.metrics.request("http", "error")
		h.lim.Fail(ctx, BackoffServer, "unreadable reply", 15*time.Minute, 24*time.Hour)
		return nil, FetchInfo{}, err
	case a.AID != aid:
		h.metrics.request("http", "error")
		return nil, FetchInfo{}, fmt.Errorf("%w: asked for anime %d, got %d", ErrProtocol, aid, a.AID)
	}
	h.metrics.request("http", "ok")
	h.lim.Success(ctx)
	if err := h.cache.Put(ctx, CacheEntry{AID: aid, FetchedAt: now, Finished: a.Finished(now), Body: gzipBytes(body)}); err != nil {
		return nil, FetchInfo{}, fmt.Errorf("anidb: write cache: %w", err)
	}
	return a, FetchInfo{FetchedAt: now}, nil
}
