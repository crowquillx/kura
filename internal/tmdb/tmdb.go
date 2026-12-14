// Package tmdb reads TV series records from The Movie Database (TMDB) for
// one purpose: the poster of each season, the specials included, which no
// other source of Kura's has (ADR 0029).
//
// It sends one kind of request, GET /3/tv/{series_id}, with the operator's
// own API key or read access token. Every reply is cached by the caller's
// store for 30 days, never asked again within 12 hours, and a series TMDB
// does not know is remembered for as long. The client is off without a
// base URL or a key. It is the only package that talks to TMDB.
//
// The reply shape is from TMDB's published reference
// (docs/research.md, "TMDB"); the client was never run against the live
// API.
package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

const (
	// DefaultBaseURL is TMDB's API v3.
	DefaultBaseURL = "https://api.themoviedb.org/3"
	// DefaultImageBase is TMDB's image host (secure_base_url of
	// /3/configuration).
	DefaultImageBase = "https://image.tmdb.org/t/p/"
	// PosterSize is the poster width asked for: large enough for a
	// media server's detail page, about 100 to 200 KB.
	PosterSize = "w780"
	// DefaultInterval spaces requests. TMDB states an upper limit "in the
	// 40 requests per second range"; Kura asks far less often.
	DefaultInterval = 250 * time.Millisecond
	// MaxAge is how long a reply is used; MinAge is the age below which a
	// reply is never fetched again, forced or not.
	MaxAge = 30 * 24 * time.Hour
	MinAge = 12 * time.Hour
	// MaxBody caps a reply. A series record is a few kilobytes.
	MaxBody = 2 << 20
)

var (
	// ErrDisabled reports a client without a base URL or a key.
	ErrDisabled = errors.New("tmdb: disabled")
	// ErrNotFound reports a series TMDB does not know.
	ErrNotFound = errors.New("tmdb: no such series")
	// ErrUnauthorized reports a key TMDB refused. It is not cached.
	ErrUnauthorized = errors.New("tmdb: the API key was refused")
)

// Entry is one cached reply.
type Entry struct {
	ID        int
	FetchedAt time.Time
	NotFound  bool
	Body      []byte
}

// Cache persists the replies. The application implements it in SQL.
type Cache interface {
	Get(ctx context.Context, id int) (Entry, bool, error)
	Put(ctx context.Context, e Entry) error
}

// Season is one season of a series. Number 0 holds the specials.
type Season struct {
	Number       int
	Name         string
	AirDate      string
	EpisodeCount int
	// PosterPath is TMDB's path of the poster, "" when it has none.
	PosterPath string
}

// Series is the part of a series record Kura reads.
type Series struct {
	ID         int
	Name       string
	PosterPath string
	Seasons    []Season
}

// Season returns the season with a number.
func (s *Series) Season(n int) (Season, bool) {
	if s == nil {
		return Season{}, false
	}
	for _, x := range s.Seasons {
		if x.Number == n {
			return x, true
		}
	}
	return Season{}, false
}

// flexInt reads a number, or a number written as a string; anything else
// is 0.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if n, err := strconv.ParseFloat(s, 64); err == nil && n >= 0 && n < 1e10 {
		*f = flexInt(n)
	}
	return nil
}

// flexString reads a string; anything else is "".
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*f = flexString(strings.TrimSpace(s))
	}
	return nil
}

// Parse reads a series record. It is tolerant: a field of another type is
// empty, a season that cannot be read is skipped, and only a body that is
// not a JSON object, or one without an ID, is an error.
func Parse(body []byte) (*Series, error) {
	var raw struct {
		ID         flexInt           `json:"id"`
		Name       flexString        `json:"name"`
		PosterPath flexString        `json:"poster_path"`
		Seasons    []json.RawMessage `json:"seasons"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("tmdb: reply is not a series record: %w", err)
	}
	if raw.ID <= 0 {
		return nil, errors.New("tmdb: reply has no series ID")
	}
	s := &Series{ID: int(raw.ID), Name: string(raw.Name), PosterPath: cleanPath(string(raw.PosterPath))}
	seen := map[int]bool{}
	for _, r := range raw.Seasons {
		var x struct {
			Number       *flexInt   `json:"season_number"`
			Name         flexString `json:"name"`
			AirDate      flexString `json:"air_date"`
			EpisodeCount flexInt    `json:"episode_count"`
			PosterPath   flexString `json:"poster_path"`
		}
		if json.Unmarshal(r, &x) != nil || x.Number == nil || seen[int(*x.Number)] {
			continue
		}
		seen[int(*x.Number)] = true
		s.Seasons = append(s.Seasons, Season{Number: int(*x.Number), Name: string(x.Name), AirDate: string(x.AirDate),
			EpisodeCount: int(x.EpisodeCount), PosterPath: cleanPath(string(x.PosterPath))})
	}
	return s, nil
}

// cleanPath keeps an image path of the form TMDB documents ("/abc.jpg"):
// one segment, a leading slash, a JPEG or PNG name. Anything else is "",
// so that a reply cannot steer the image URL elsewhere.
func cleanPath(p string) string {
	if len(p) < 6 || len(p) > 128 || p[0] != '/' {
		return ""
	}
	for _, r := range p[1:] {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.'
		if !ok {
			return ""
		}
	}
	if strings.Contains(p, "..") {
		return ""
	}
	switch strings.ToLower(p[strings.LastIndexByte(p, '.')+1:]) {
	case "jpg", "jpeg", "png":
		return p
	}
	return ""
}

// Config configures a client.
type Config struct {
	// BaseURL is the API; empty disables the client.
	BaseURL string
	// ImageBase is where image paths are resolved; empty means
	// DefaultImageBase.
	ImageBase string
	// Key is the operator's v3 API key or v4 read access token. A read
	// access token (a JWT, with dots) is sent as a bearer token; a v3 key
	// as the api_key parameter, which TMDB documents as equivalent. Empty
	// disables the client.
	Key          string
	AllowPrivate bool
	Interval     time.Duration
	OnRequest    func(status int, err error)
}

// Client is the polite TMDB client.
type Client struct {
	cfg   Config
	cache Cache
	// HTTP performs the requests. Tests replace its clock.
	HTTP *netguard.Client
}

// New builds a client.
func New(cfg Config, cache Cache) *Client {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.ImageBase == "" {
		cfg.ImageBase = DefaultImageBase
	}
	if !strings.HasSuffix(cfg.ImageBase, "/") {
		cfg.ImageBase += "/"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	cfg.Key = strings.TrimSpace(cfg.Key)
	return &Client{cfg: cfg, cache: cache, HTTP: &netguard.Client{HTTP: netguard.NewHTTPClient(cfg.AllowPrivate, 30*time.Second),
		UserAgent: "kura (anime library manager)", MinInterval: cfg.Interval, MaxBody: MaxBody, Retries: 1,
		BackoffBase: 2 * time.Second, BackoffCap: 30 * time.Second, OnAttempt: cfg.OnRequest}}
}

// Enabled reports whether the client may send requests.
func (c *Client) Enabled() bool { return c != nil && c.cfg.BaseURL != "" && c.cfg.Key != "" }

// ImageURL turns an image path of a reply into a URL at a size ("w780",
// "original"); "" for an empty path.
func (c *Client) ImageURL(path, size string) string {
	if path = cleanPath(path); path == "" {
		return ""
	}
	return c.cfg.ImageBase + size + path
}

func (c *Client) now() time.Time {
	if c.HTTP.Now != nil {
		return c.HTTP.Now()
	}
	return time.Now()
}

// Result is the answer for one series.
type Result struct {
	Series    *Series
	FetchedAt time.Time
	// Cached is true when no request was sent.
	Cached bool
}

// Get returns a series record: from the cache while it is younger than
// MaxAge (MinAge when force is set), from TMDB otherwise. When TMDB cannot
// be reached and the cache holds an older reply, that reply is returned
// together with the error. A cached reply is served even when the client
// is disabled.
func (c *Client) Get(ctx context.Context, id int, force bool) (Result, error) {
	if id <= 0 {
		return Result{}, fmt.Errorf("tmdb: invalid series ID %d", id)
	}
	e, ok, err := c.cache.Get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	var old *Series
	if ok && !e.NotFound {
		if old, err = Parse(e.Body); err != nil {
			ok = false
		}
	}
	if ok {
		age, limit := c.now().Sub(e.FetchedAt), MaxAge
		if force {
			limit = MinAge
		}
		if age < MinAge || age < limit {
			if e.NotFound {
				return Result{FetchedAt: e.FetchedAt, Cached: true}, ErrNotFound
			}
			return Result{Series: old, FetchedAt: e.FetchedAt, Cached: true}, nil
		}
	}
	fallback := func(err error) (Result, error) {
		if old != nil {
			return Result{Series: old, FetchedAt: e.FetchedAt, Cached: true}, err
		}
		return Result{}, err
	}
	if !c.Enabled() {
		return fallback(ErrDisabled)
	}
	res, err := c.HTTP.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		u := c.cfg.BaseURL + "/tv/" + strconv.Itoa(id)
		bearer := strings.Contains(c.cfg.Key, ".")
		if !bearer {
			u += "?api_key=" + url.QueryEscape(c.cfg.Key)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, errors.New("tmdb: cannot build the request")
		}
		req.Header.Set("Accept", "application/json")
		if bearer {
			req.Header.Set("Authorization", "Bearer "+c.cfg.Key)
		}
		return req, nil
	})
	if err != nil {
		return fallback(fmt.Errorf("tmdb: %w", err))
	}
	now := c.now()
	switch res.Status {
	case http.StatusOK:
	case http.StatusNotFound:
		if err := c.cache.Put(ctx, Entry{ID: id, FetchedAt: now, NotFound: true}); err != nil {
			return Result{}, err
		}
		return Result{FetchedAt: now}, ErrNotFound
	case http.StatusUnauthorized:
		return fallback(ErrUnauthorized)
	default:
		return fallback(fmt.Errorf("tmdb: %w", &netguard.StatusError{Status: res.Status}))
	}
	s, err := Parse(res.Body)
	if err != nil {
		return fallback(err)
	}
	if err := c.cache.Put(ctx, Entry{ID: id, FetchedAt: now, Body: res.Body}); err != nil {
		return Result{}, err
	}
	return Result{Series: s, FetchedAt: now}, nil
}
