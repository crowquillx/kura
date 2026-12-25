// Package indexer searches indexers and turns what they return into
// normalised releases with AniDB episode coordinates.
//
// Three wire formats are spoken: Prowlarr's JSON API (the primary path,
// because it carries the info hash and the magnet), and generic Torznab and
// Newznab XML for direct indexers and for RSS. The facts about each format
// are in docs/research/acquisition-and-storage.md, section 8. Nothing here
// has been run against a live indexer or a live Prowlarr; the tests use
// fakes written from that document.
package indexer

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/release"
)

// Indexer kinds.
const (
	KindProwlarr = "prowlarr"
	KindTorznab  = "torznab"
	KindNewznab  = "newznab"
)

// CategoryTV is the Newznab TV category and CategoryAnime its TV/Anime
// subcategory.
const (
	CategoryTV    = 5000
	CategoryAnime = 5070
)

// DefaultCategories are sent when an indexer has none configured. Both are
// needed: an indexer that files anime under plain TV (the debrid scraper
// feeds behind Prowlarr do, as the first live search showed on 2026-12-01)
// answers a search for 5070 alone with nothing.
func DefaultCategories() []int { return []int{CategoryTV, CategoryAnime} }

// UserAgent is sent to every indexer.
const UserAgent = "kura (anime library manager)"

// Config is one configured indexer. APIKey is a secret.
type Config struct {
	ID      int64
	Name    string
	Kind    string
	BaseURL string
	APIKey  string
	// Categories are sent with every search; empty means DefaultCategories.
	Categories []int
	// RatePerMinute is the request budget (default 30). A negative value
	// turns the limit off; tests use that.
	RatePerMinute int
	// CacheTTL is how long a response is reused (default 10 minutes).
	CacheTTL time.Duration
	// Timeout bounds one request (default 30 s).
	Timeout time.Duration
	// MaxResults caps one search (default 100).
	MaxResults int
}

// Validate checks a configuration before it is stored.
func (c Config) Validate() error {
	switch c.Kind {
	case KindProwlarr, KindTorznab, KindNewznab:
	default:
		return errors.New("kind must be prowlarr, torznab or newznab")
	}
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name is required")
	}
	if err := netguard.CheckURL(c.BaseURL); err != nil {
		return err
	}
	if c.Kind == KindProwlarr && c.APIKey == "" {
		return errors.New("api_key is required for prowlarr")
	}
	for _, cat := range c.Categories {
		if cat <= 0 {
			return errors.New("categories must be positive numbers")
		}
	}
	return nil
}

// Error is a failure reported by an indexer, or on the way to it. It never
// contains the request URL.
type Error struct {
	Indexer string
	// Code is "auth", "rate_limited", "unavailable", "bad_response",
	// "blocked_address" or "indexer_error".
	Code   string
	Detail string
}

func (e *Error) Error() string { return fmt.Sprintf("indexer %s: %s: %s", e.Indexer, e.Code, e.Detail) }

type cacheEntry struct {
	at       time.Time
	releases []release.Release
}

// Client talks to one indexer. It keeps the rate limiter and the response
// cache, so it must be reused across searches.
type Client struct {
	cfg  Config
	http *netguard.Client
	now  func() time.Time

	mu    sync.Mutex
	cache map[string]cacheEntry
	caps  *Caps
}

// New builds a client. allowPrivate is the network.allow_private setting.
func New(cfg Config, allowPrivate bool) *Client {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.CacheTTL == 0 {
		cfg.CacheTTL = 10 * time.Minute
	}
	if cfg.MaxResults <= 0 {
		cfg.MaxResults = 100
	}
	if len(cfg.Categories) == 0 {
		cfg.Categories = DefaultCategories()
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	c := &Client{cfg: cfg, now: time.Now, cache: map[string]cacheEntry{},
		http: &netguard.Client{HTTP: netguard.NewHTTPClient(allowPrivate, cfg.Timeout), UserAgent: UserAgent, MaxBody: 16 << 20}}
	switch {
	case cfg.RatePerMinute < 0:
	case cfg.RatePerMinute == 0:
		c.http.MinInterval = 2 * time.Second
	default:
		c.http.MinInterval = time.Minute / time.Duration(cfg.RatePerMinute)
	}
	return c
}

// HTTP exposes the polite client so tests can replace its sleep and clock.
func (c *Client) HTTP() *netguard.Client { return c.http }

// Config returns the client's configuration without the secret.
func (c *Client) Config() Config {
	cfg := c.cfg
	cfg.APIKey = ""
	return cfg
}

func (c *Client) fail(code, format string, args ...any) *Error {
	return &Error{Indexer: c.cfg.Name, Code: code, Detail: fmt.Sprintf(format, args...)}
}

// get performs one GET. The API key goes into a header for Prowlarr's REST
// API and into the query for the Newznab-style endpoints, which accept
// nothing else.
func (c *Client) get(ctx context.Context, path string, q url.Values, keyInQuery bool) ([]byte, error) {
	if keyInQuery && c.cfg.APIKey != "" {
		q.Set("apikey", c.cfg.APIKey)
	}
	target := c.cfg.BaseURL + path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	res, err := c.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, errors.New("the indexer URL is not valid")
		}
		if !keyInQuery && c.cfg.APIKey != "" {
			req.Header.Set("X-Api-Key", c.cfg.APIKey)
		}
		req.Header.Set("Accept", "application/json, application/xml, text/xml")
		return req, nil
	})
	return c.answer(ctx, res, err)
}

// answer maps the outcome of one exchange to the body or an *Error that
// holds no URL.
func (c *Client) answer(ctx context.Context, res netguard.Response, err error) ([]byte, error) {
	var se *netguard.StatusError
	switch {
	case errors.Is(err, netguard.ErrBlockedAddress):
		return nil, c.fail("blocked_address", "the address is refused by the outbound rule")
	case errors.As(err, &se) && se.Status == http.StatusTooManyRequests:
		return nil, c.fail("rate_limited", "HTTP 429 after %d attempts", res.Attempts)
	case errors.As(err, &se):
		return nil, c.fail("unavailable", "HTTP %d after %d attempts", se.Status, res.Attempts)
	case errors.Is(err, netguard.ErrBodyTooLarge):
		return nil, c.fail("bad_response", "the response is larger than the limit")
	case err != nil:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, c.fail("unavailable", "%v", err)
	}
	switch {
	case res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden:
		return nil, c.fail("auth", "HTTP %d: the API key was refused", res.Status)
	case res.Status != http.StatusOK:
		return nil, c.fail("bad_response", "HTTP %d", res.Status)
	}
	return res.Body, nil
}

// Download fetches the file behind a download link the indexer listed (an
// .nzb), through the same rate limit, outbound rule, body cap (16 MiB) and
// request counter as a search: it is the one request the grab makes of the
// indexer, which the download client would otherwise make itself. The link
// is sent as the indexer gave it, API key included, and no header is added:
// it may point at another host. No error holds the link.
func (c *Client) Download(ctx context.Context, link string) ([]byte, error) {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, c.fail("bad_response", "the download link is not an http or https address")
	}
	res, err := c.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
		if err != nil {
			return nil, errors.New("the download link is not valid")
		}
		req.Header.Set("Accept", "application/x-nzb, application/xml, text/xml, */*")
		return req, nil
	})
	return c.answer(ctx, res, err)
}

// Caps is what an indexer says it can do.
type Caps struct {
	// SearchAvailable and TVSearchParams come from a Torznab or Newznab
	// caps document.
	SearchAvailable bool     `json:"search_available"`
	TVSearchParams  []string `json:"tv_search_params"`
	LimitMax        int      `json:"limit_max"`
	LimitDefault    int      `json:"limit_default"`
	Categories      []int    `json:"categories"`
	// Indexers are the indexers behind a Prowlarr instance.
	Indexers []Upstream `json:"indexers,omitempty"`
	// RSS reports whether Kura can read a feed of recent items from it.
	RSS bool `json:"rss"`
}

// Upstream is one indexer configured in Prowlarr.
type Upstream struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Enabled  bool   `json:"enabled"`
	Privacy  string `json:"privacy,omitempty"`
}

type xmlCaps struct {
	XMLName xml.Name `xml:"caps"`
	Limits  struct {
		Max     int `xml:"max,attr"`
		Default int `xml:"default,attr"`
	} `xml:"limits"`
	Searching struct {
		Search struct {
			Available string `xml:"available,attr"`
		} `xml:"search"`
		TV struct {
			Available string `xml:"available,attr"`
			Params    string `xml:"supportedParams,attr"`
		} `xml:"tv-search"`
	} `xml:"searching"`
	Categories struct {
		Category []struct {
			ID     int `xml:"id,attr"`
			Subcat []struct {
				ID int `xml:"id,attr"`
			} `xml:"subcat"`
		} `xml:"category"`
	} `xml:"categories"`
}

type prowlarrIndexer struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Enable   bool   `json:"enable"`
	Privacy  string `json:"privacy"`
}

// Caps reads the indexer's capabilities; the answer is cached for the life
// of the client.
func (c *Client) Caps(ctx context.Context) (Caps, error) {
	c.mu.Lock()
	cached := c.caps
	c.mu.Unlock()
	if cached != nil {
		return *cached, nil
	}
	var caps Caps
	if c.cfg.Kind == KindProwlarr {
		body, err := c.get(ctx, "/api/v1/indexer", url.Values{}, false)
		if err != nil {
			return caps, err
		}
		var list []prowlarrIndexer
		if err := json.Unmarshal(body, &list); err != nil {
			return caps, c.fail("bad_response", "the indexer list is not the expected JSON")
		}
		for _, i := range list {
			caps.Indexers = append(caps.Indexers, Upstream{ID: i.ID, Name: i.Name, Protocol: i.Protocol, Enabled: i.Enable, Privacy: i.Privacy})
			caps.RSS = caps.RSS || i.Enable
		}
		caps.SearchAvailable = true
	} else {
		body, err := c.get(ctx, "/api", url.Values{"t": {"caps"}}, true)
		if err != nil {
			return caps, err
		}
		if err := c.errorDocument(body); err != nil {
			return caps, err
		}
		var x xmlCaps
		if err := xml.Unmarshal(body, &x); err != nil {
			return caps, c.fail("bad_response", "the caps document is not the expected XML")
		}
		caps.SearchAvailable = x.Searching.Search.Available != "no"
		if x.Searching.TV.Available == "yes" {
			for _, p := range strings.Split(x.Searching.TV.Params, ",") {
				if p = strings.TrimSpace(p); p != "" {
					caps.TVSearchParams = append(caps.TVSearchParams, p)
				}
			}
		}
		caps.LimitMax, caps.LimitDefault = x.Limits.Max, x.Limits.Default
		for _, cat := range x.Categories.Category {
			caps.Categories = append(caps.Categories, cat.ID)
			for _, s := range cat.Subcat {
				caps.Categories = append(caps.Categories, s.ID)
			}
		}
		caps.RSS = caps.SearchAvailable
	}
	if caps.TVSearchParams == nil {
		caps.TVSearchParams = []string{}
	}
	if caps.Categories == nil {
		caps.Categories = []int{}
	}
	c.mu.Lock()
	c.caps = &caps
	c.mu.Unlock()
	return caps, nil
}

// Query is one search request.
type Query struct {
	Text string `json:"text"`
	// Type is "search" or "tvsearch". A tvsearch is sent only to an
	// indexer whose caps list the season and ep parameters; otherwise the
	// text is sent as a plain search.
	Type    string `json:"type"`
	Season  int    `json:"season,omitempty"`
	Episode int    `json:"episode,omitempty"`
	// Why says what the query is for: "episode", "absolute", "batch"...
	Why string `json:"why"`
}

func (c *Client) cached(key string) ([]release.Release, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[key]
	if !ok || c.cfg.CacheTTL < 0 || c.now().Sub(e.at) > c.cfg.CacheTTL {
		return nil, false
	}
	return append([]release.Release(nil), e.releases...), true
}

func (c *Client) store(key string, rs []release.Release) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) >= 256 {
		for k, e := range c.cache {
			if c.now().Sub(e.at) > c.cfg.CacheTTL {
				delete(c.cache, k)
			}
		}
		if len(c.cache) >= 256 {
			c.cache = map[string]cacheEntry{}
		}
	}
	c.cache[key] = cacheEntry{at: c.now(), releases: append([]release.Release(nil), rs...)}
}

func (c *Client) cats() []string {
	out := make([]string, len(c.cfg.Categories))
	for i, cat := range c.cfg.Categories {
		out[i] = strconv.Itoa(cat)
	}
	return out
}

// Search runs one query and returns normalised releases.
func (c *Client) Search(ctx context.Context, q Query) ([]release.Release, error) {
	key := fmt.Sprintf("search|%s|%s|%d|%d", q.Type, strings.ToLower(q.Text), q.Season, q.Episode)
	if rs, ok := c.cached(key); ok {
		return rs, nil
	}
	var rs []release.Release
	var err error
	if c.cfg.Kind == KindProwlarr {
		v := url.Values{"query": {q.Text}, "type": {"search"}, "limit": {strconv.Itoa(c.cfg.MaxResults)}}
		for _, cat := range c.cats() {
			v.Add("categories", cat)
		}
		var body []byte
		if body, err = c.get(ctx, "/api/v1/search", v, false); err == nil {
			rs, err = c.parseProwlarr(body)
		}
	} else {
		v := url.Values{"t": {"search"}, "q": {q.Text}, "cat": {strings.Join(c.cats(), ",")}, "limit": {strconv.Itoa(c.cfg.MaxResults)}, "extended": {"1"}}
		if q.Type == "tvsearch" && q.Season > 0 && q.Episode > 0 {
			if caps, cerr := c.Caps(ctx); cerr == nil && slices.Contains(caps.TVSearchParams, "season") && slices.Contains(caps.TVSearchParams, "ep") {
				v.Set("t", "tvsearch")
				v.Set("season", strconv.Itoa(q.Season))
				v.Set("ep", strconv.Itoa(q.Episode))
			}
		}
		var body []byte
		if body, err = c.get(ctx, "/api", v, true); err == nil {
			rs, err = c.parseXML(body, strconv.FormatInt(c.cfg.ID, 10), c.cfg.Name)
		}
	}
	if err != nil {
		return nil, err
	}
	c.store(key, rs)
	return rs, nil
}

// RSS returns the newest items of the indexer. For Prowlarr it reads the
// per-indexer Newznab feed of every enabled indexer behind it; that XML has
// the info hash and no magnet, so the magnet is built from the hash. When
// some of those feeds fail, the items of the others come with the error, and
// the answer is not cached.
func (c *Client) RSS(ctx context.Context) ([]release.Release, error) {
	if rs, ok := c.cached("rss"); ok {
		return rs, nil
	}
	v := func() url.Values {
		return url.Values{"t": {"search"}, "cat": {strings.Join(c.cats(), ",")}, "limit": {strconv.Itoa(c.cfg.MaxResults)}, "extended": {"1"}}
	}
	var out []release.Release
	if c.cfg.Kind == KindProwlarr {
		caps, err := c.Caps(ctx)
		if err != nil {
			return nil, err
		}
		var errs []error
		for _, up := range caps.Indexers {
			if !up.Enabled {
				continue
			}
			body, err := c.get(ctx, fmt.Sprintf("/%d/api", up.ID), v(), true)
			if err == nil {
				var rs []release.Release
				if rs, err = c.parseXML(body, fmt.Sprintf("%d:%d", c.cfg.ID, up.ID), up.Name); err == nil {
					out = append(out, rs...)
					continue
				}
			}
			errs = append(errs, fmt.Errorf("%s: %w", up.Name, err))
		}
		if len(errs) > 0 {
			return out, errors.Join(errs...)
		}
	} else {
		body, err := c.get(ctx, "/api", v(), true)
		if err != nil {
			return nil, err
		}
		if out, err = c.parseXML(body, strconv.FormatInt(c.cfg.ID, 10), c.cfg.Name); err != nil {
			return nil, err
		}
	}
	c.store("rss", out)
	return out, nil
}

// TestResult is the outcome of a connection test.
type TestResult struct {
	OK     bool   `json:"ok"`
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
	Caps   *Caps  `json:"capabilities,omitempty"`
}

// Test checks reachability and the credential by reading the capabilities.
func (c *Client) Test(ctx context.Context) TestResult {
	c.mu.Lock()
	c.caps = nil
	c.mu.Unlock()
	caps, err := c.Caps(ctx)
	var ie *Error
	switch {
	case errors.As(err, &ie):
		return TestResult{Code: ie.Code, Detail: ie.Detail}
	case err != nil:
		return TestResult{Code: "unavailable", Detail: "the request did not complete"}
	}
	return TestResult{OK: true, Caps: &caps}
}

type prowlarrRelease struct {
	GUID        string `json:"guid"`
	Title       string `json:"title"`
	Size        int64  `json:"size"`
	Files       int    `json:"files"`
	IndexerID   int    `json:"indexerId"`
	Indexer     string `json:"indexer"`
	PublishDate string `json:"publishDate"`
	DownloadURL string `json:"downloadUrl"`
	InfoURL     string `json:"infoUrl"`
	MagnetURL   string `json:"magnetUrl"`
	InfoHash    string `json:"infoHash"`
	Seeders     *int   `json:"seeders"`
	Leechers    *int   `json:"leechers"`
	Protocol    string `json:"protocol"`
	Categories  []struct {
		ID int `json:"id"`
	} `json:"categories"`
}

func (c *Client) parseProwlarr(body []byte) ([]release.Release, error) {
	var list []prowlarrRelease
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, c.fail("bad_response", "the search result is not the expected JSON")
	}
	out := make([]release.Release, 0, len(list))
	for _, p := range list {
		if strings.TrimSpace(p.Title) == "" {
			continue
		}
		r := release.Release{Title: p.Title, GUID: p.GUID, InfoURL: p.InfoURL, Size: p.Size, Files: p.Files, InfoHash: p.InfoHash,
			IndexerID: fmt.Sprintf("%d:%d", c.cfg.ID, p.IndexerID), Indexer: p.Indexer, Leechers: -1, Protocol: release.Torrent}
		if strings.EqualFold(p.Protocol, "usenet") {
			r.Protocol = release.Usenet
		}
		if strings.HasPrefix(p.MagnetURL, "magnet:") {
			r.Magnet = p.MagnetURL
		}
		if strings.HasPrefix(p.DownloadURL, "magnet:") {
			r.Magnet = p.DownloadURL
		} else if isHTTP(p.DownloadURL) {
			r.DownloadURL = p.DownloadURL
		}
		if p.Seeders != nil {
			r.Seeders = *p.Seeders
		}
		if p.Leechers != nil {
			r.Leechers = *p.Leechers
		}
		if t, err := time.Parse(time.RFC3339, p.PublishDate); err == nil {
			r.PublishedAt = t.UTC()
		}
		for _, cat := range p.Categories {
			r.Categories = append(r.Categories, cat.ID)
		}
		r.Normalize()
		out = append(out, r)
	}
	return out, nil
}

func isHTTP(u string) bool {
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

type xmlAttr struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type xmlItem struct {
	Title     string   `xml:"title"`
	GUID      string   `xml:"guid"`
	Link      string   `xml:"link"`
	Comments  string   `xml:"comments"`
	PubDate   string   `xml:"pubDate"`
	Size      int64    `xml:"size"`
	Category  []string `xml:"category"`
	Enclosure struct {
		URL    string `xml:"url,attr"`
		Length int64  `xml:"length,attr"`
		Type   string `xml:"type,attr"`
	} `xml:"enclosure"`
	// Attr matches torznab:attr and newznab:attr alike: encoding/xml
	// compares local names when the tag names no namespace.
	Attr []xmlAttr `xml:"attr"`
}

type xmlRSS struct {
	XMLName xml.Name
	Channel struct {
		Items []xmlItem `xml:"item"`
	} `xml:"channel"`
	// A Newznab error document is <error code="" description=""/>.
	Code        string `xml:"code,attr"`
	Description string `xml:"description,attr"`
}

// errorDocument returns the failure a Newznab error document states, or nil
// for any other body. Many servers send it with HTTP 200.
func (c *Client) errorDocument(body []byte) error {
	var x xmlRSS
	if err := xml.Unmarshal(body, &x); err != nil || x.XMLName.Local != "error" {
		return nil
	}
	code := "indexer_error"
	if x.Code == "100" || x.Code == "101" || x.Code == "102" {
		code = "auth" // Newznab: incorrect credentials, suspended, no privileges
	}
	return c.fail(code, "code %s: %s", x.Code, x.Description)
}

func (c *Client) parseXML(body []byte, indexerID, indexerName string) ([]release.Release, error) {
	if err := c.errorDocument(body); err != nil {
		return nil, err
	}
	var x xmlRSS
	if err := xml.Unmarshal(body, &x); err != nil {
		return nil, c.fail("bad_response", "the feed is not well-formed XML")
	}
	out := make([]release.Release, 0, len(x.Channel.Items))
	for _, it := range x.Channel.Items {
		if strings.TrimSpace(it.Title) == "" {
			continue
		}
		r := release.Release{Title: it.Title, GUID: strings.TrimSpace(it.GUID), InfoURL: strings.TrimSpace(it.Comments), Size: it.Size,
			IndexerID: indexerID, Indexer: indexerName, Leechers: -1, Protocol: release.Torrent}
		if c.cfg.Kind == KindNewznab || strings.Contains(it.Enclosure.Type, "nzb") {
			r.Protocol = release.Usenet
		}
		if r.Size == 0 {
			r.Size = it.Enclosure.Length
		}
		var audio, subs []string
		peers := -1
		for _, a := range it.Attr {
			switch strings.ToLower(a.Name) {
			case "size":
				if n, err := strconv.ParseInt(a.Value, 10, 64); err == nil && n > 0 {
					r.Size = n
				}
			case "seeders":
				r.Seeders, _ = strconv.Atoi(a.Value)
			case "peers":
				peers, _ = strconv.Atoi(a.Value)
			case "infohash":
				r.InfoHash = a.Value
			case "magneturl":
				if strings.HasPrefix(a.Value, "magnet:") {
					r.Magnet = a.Value
				}
			case "files":
				r.Files, _ = strconv.Atoi(a.Value)
			case "category":
				if n, err := strconv.Atoi(a.Value); err == nil {
					r.Categories = append(r.Categories, n)
				}
			case "language":
				audio = append(audio, a.Value)
			case "subs":
				subs = append(subs, a.Value)
			}
		}
		if peers >= 0 {
			r.Leechers = max(peers-r.Seeders, 0)
		}
		for _, u := range []string{it.Enclosure.URL, strings.TrimSpace(it.Link)} {
			switch {
			case strings.HasPrefix(u, "magnet:") && r.Magnet == "":
				r.Magnet = u
			case isHTTP(u) && r.DownloadURL == "":
				r.DownloadURL = u
			}
		}
		if r.InfoURL == "" && isHTTP(r.GUID) {
			r.InfoURL = r.GUID
		}
		for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC3339} {
			if t, err := time.Parse(layout, strings.TrimSpace(it.PubDate)); err == nil {
				r.PublishedAt = t.UTC()
				break
			}
		}
		sort.Ints(r.Categories)
		r.Normalize()
		r.Declare(audio, subs, "indexer attribute")
		out = append(out, r)
	}
	return out, nil
}
