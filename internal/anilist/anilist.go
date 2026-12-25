// Package anilist reads anime records and their relations from AniList's
// public GraphQL API. Kura uses it, without any account or key, for what a
// show page needs (titles, description, dates, cover and banner, genres,
// studios, score) and for the relations that tie anime into a franchise.
//
// The API is official and documented; reads need no authentication. Its
// rate limit is per minute (the documentation states 90 requests, lowered
// to 30 while the API is degraded), so the client keeps well below it: one
// request at a time, a minimum spacing, at most Config.PerMinute requests
// in any minute, up to 50 anime per request, and every answer cached by the
// caller's store. A 429 is answered by waiting for Retry-After once.
//
// It is the only package that talks to AniList. It has not been part of an
// automated test against the live service: the tests use an httptest fake.
package anilist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// DefaultEndpoint is AniList's GraphQL endpoint.
const DefaultEndpoint = "https://graphql.anilist.co"

const (
	// DefaultPerMinute is the most requests sent in any minute.
	DefaultPerMinute = 20
	// DefaultInterval is the least time between two requests.
	DefaultInterval = 1500 * time.Millisecond
	// PageSize is how many anime one request asks for; AniList's maximum.
	PageSize = 50
	// FinishedAge and AiringAge are how long a cached record is reused.
	FinishedAge = 7 * 24 * time.Hour
	AiringAge   = 24 * time.Hour
	// MinAge is the age below which a record is never fetched again, even
	// when the caller forces a refresh.
	MinAge = 12 * time.Hour
	// DefaultMaxWalk bounds a franchise walk.
	DefaultMaxWalk = 300
)

// ErrDisabled reports a client that has no endpoint: the integration is
// switched off, or the build is a test that did not supply a fake.
var ErrDisabled = errors.New("anilist: disabled")

// FuzzyDate is a date AniList may know only in part.
type FuzzyDate struct {
	Year  int `json:"year"`
	Month int `json:"month"`
	Day   int `json:"day"`
}

// String is "2002-10-03", "2002-10", "2002" or "".
func (d FuzzyDate) String() string {
	switch {
	case d.Year <= 0:
		return ""
	case d.Month <= 0:
		return fmt.Sprintf("%04d", d.Year)
	case d.Day <= 0:
		return fmt.Sprintf("%04d-%02d", d.Year, d.Month)
	}
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, d.Month, d.Day)
}

// Edge is one relation of a media record.
type Edge struct {
	RelationType string `json:"relationType"`
	Node         struct {
		ID     int    `json:"id"`
		Type   string `json:"type"` // ANIME or MANGA
		Format string `json:"format"`
	} `json:"node"`
}

// Media is one AniList anime as the query below returns it.
type Media struct {
	ID    int    `json:"id"`
	IDMal int    `json:"idMal"`
	Type  string `json:"type"`
	Title struct {
		Romaji  string `json:"romaji"`
		English string `json:"english"`
		Native  string `json:"native"`
	} `json:"title"`
	Synonyms    []string  `json:"synonyms"`
	Format      string    `json:"format"`
	Status      string    `json:"status"`
	Episodes    int       `json:"episodes"`
	Duration    int       `json:"duration"`
	StartDate   FuzzyDate `json:"startDate"`
	EndDate     FuzzyDate `json:"endDate"`
	Season      string    `json:"season"`
	SeasonYear  int       `json:"seasonYear"`
	Description string    `json:"description"`
	CoverImage  struct {
		ExtraLarge string `json:"extraLarge"`
		Large      string `json:"large"`
		Color      string `json:"color"`
	} `json:"coverImage"`
	BannerImage  string   `json:"bannerImage"`
	Genres       []string `json:"genres"`
	AverageScore int      `json:"averageScore"`
	MeanScore    int      `json:"meanScore"`
	Studios      struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"studios"`
	Relations struct {
		Edges []Edge `json:"edges"`
	} `json:"relations"`
	// NextAiringEpisode is the next episode to air, in AniList's numbering
	// of this entry; nil when none is scheduled.
	NextAiringEpisode *NextAiring `json:"nextAiringEpisode"`
}

// NextAiring is the next episode of an entry to air.
type NextAiring struct {
	Episode int `json:"episode"`
	// AiringAt is a Unix time in seconds.
	AiringAt int64 `json:"airingAt"`
}

// At returns the air time; zero when AniList gave none.
func (n *NextAiring) At() time.Time {
	if n == nil || n.AiringAt <= 0 {
		return time.Time{}
	}
	return time.Unix(n.AiringAt, 0).UTC()
}

// Finished reports whether the anime will not change any more.
func (m *Media) Finished() bool { return m.Status == "FINISHED" || m.Status == "CANCELLED" }

// Related returns the IDs of the anime this one is tied to by a relation
// type in include, in ascending order. Manga and novels are left out.
func (m *Media) Related(include map[string]bool) []int { return RelatedOf(m.Ties(), include) }

// Tie is a relation of an anime to another anime.
type Tie struct {
	ID int
	// Type is the relation type in capitals.
	Type string
}

// Ties returns the relations to other anime, in the record's order. Manga
// and novels are left out.
func (m *Media) Ties() []Tie {
	var out []Tie
	for _, e := range m.Relations.Edges {
		if e.Node.Type == "ANIME" && e.Node.ID > 0 {
			out = append(out, Tie{ID: e.Node.ID, Type: strings.ToUpper(e.RelationType)})
		}
	}
	return out
}

// RelatedOf returns the IDs of the ties whose type is in include, in
// ascending order.
func RelatedOf(ties []Tie, include map[string]bool) []int {
	var out []int
	for _, t := range ties {
		if include[t.Type] {
			out = append(out, t.ID)
		}
	}
	sort.Ints(out)
	return out
}

// mediaFields are the fields of every media object Kura asks for; a record
// a search returns is the same as one asked for by ID, so both go to the
// same cache.
const mediaFields = `
      id idMal type
      title { romaji english native }
      synonyms format status episodes duration
      startDate { year month day }
      endDate { year month day }
      season seasonYear
      description(asHtml: false)
      coverImage { extraLarge large color }
      bannerImage genres averageScore meanScore
      studios(isMain: true) { nodes { name } }
      relations { edges { relationType(version: 2) node { id type format } } }
      nextAiringEpisode { episode airingAt }`

const query = `query ($ids: [Int], $page: Int) {
  Page(page: $page, perPage: 50) {
    pageInfo { hasNextPage }
    media(id_in: $ids, type: ANIME) {` + mediaFields + `
    }
  }
}`

// searchQuery asks for anime by text, best match first.
const searchQuery = `query ($search: String, $perPage: Int) {
  Page(page: 1, perPage: $perPage) {
    media(search: $search, type: ANIME, sort: [SEARCH_MATCH]) {` + mediaFields + `
    }
  }
}`

// MaxSearch is the most results one search asks for.
const MaxSearch = 25

// Entry is one cached record.
type Entry struct {
	ID        int
	FetchedAt time.Time
	NotFound  bool
	Body      []byte // the media object as JSON; empty when NotFound
}

// Cache persists the records. The application implements it in SQL.
type Cache interface {
	Get(ctx context.Context, id int) (Entry, bool, error)
	Put(ctx context.Context, e Entry) error
}

// Config configures a Client.
type Config struct {
	// Endpoint is the GraphQL URL; "" disables the client.
	Endpoint     string
	AllowPrivate bool
	PerMinute    int
	Interval     time.Duration
	// OnRequest, when set, is told the outcome of each request.
	OnRequest func(status int, err error)
}

// Client is the polite AniList client.
type Client struct {
	cfg   Config
	cache Cache
	// HTTP performs the requests. Tests replace its clock.
	HTTP *netguard.Client

	mu     sync.Mutex
	recent []time.Time // starts of the requests of the last minute
}

// New builds a client.
func New(cfg Config, cache Cache) *Client {
	if cfg.PerMinute <= 0 {
		cfg.PerMinute = DefaultPerMinute
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	return &Client{cfg: cfg, cache: cache, HTTP: &netguard.Client{HTTP: netguard.NewHTTPClient(cfg.AllowPrivate, 30*time.Second),
		UserAgent: "kura (anime library manager)", MinInterval: cfg.Interval, MaxBody: 4 << 20, Retries: 1,
		BackoffBase: 5 * time.Second, BackoffCap: 70 * time.Second, OnAttempt: cfg.OnRequest}}
}

// Enabled reports whether the client may send requests.
func (c *Client) Enabled() bool { return c != nil && c.cfg.Endpoint != "" }

func (c *Client) now() time.Time {
	if c.HTTP.Now != nil {
		return c.HTTP.Now()
	}
	return time.Now()
}

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.HTTP.Sleep != nil {
		return c.HTTP.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// minuteGate blocks until fewer than PerMinute requests started in the
// last minute, then records this one.
func (c *Client) minuteGate(ctx context.Context) error {
	for {
		c.mu.Lock()
		now := c.now()
		keep := c.recent[:0]
		for _, t := range c.recent {
			if now.Sub(t) < time.Minute {
				keep = append(keep, t)
			}
		}
		c.recent = keep
		if len(c.recent) < c.cfg.PerMinute {
			c.recent = append(c.recent, now)
			c.mu.Unlock()
			return nil
		}
		wait := time.Minute - now.Sub(c.recent[0])
		c.mu.Unlock()
		if err := c.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

func decode(body []byte) (*Media, error) {
	var m Media
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("anilist: cached record: %w", err)
	}
	return &m, nil
}

// Decode parses a cached record.
func Decode(body []byte) (*Media, error) { return decode(body) }

// fresh reports whether a cached entry answers the request without asking
// AniList again.
func fresh(e Entry, m *Media, now time.Time, force bool) bool {
	age := now.Sub(e.FetchedAt)
	switch {
	case age < MinAge:
		return true
	case force:
		return false
	case e.NotFound || (m != nil && m.Finished()):
		return age < FinishedAge
	}
	return age < AiringAge
}

// Media returns the records of the given AniList IDs, from the cache where
// it is fresh enough and from AniList otherwise. An ID AniList does not
// know is absent from the result. When AniList cannot be reached, whatever
// the cache holds is returned together with the error.
func (c *Client) Media(ctx context.Context, ids []int, force bool) (map[int]*Media, error) {
	out := map[int]*Media{}
	stale := map[int]*Media{}
	var need []int
	seen := map[int]bool{}
	now := c.now()
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		e, ok, err := c.cache.Get(ctx, id)
		if err != nil {
			return out, err
		}
		var m *Media
		if ok && !e.NotFound {
			if m, err = decode(e.Body); err != nil {
				ok = false
			}
		}
		if ok && fresh(e, m, now, force) {
			if m != nil {
				out[id] = m
			}
			continue
		}
		if m != nil {
			stale[id] = m
		}
		need = append(need, id)
	}
	if len(need) == 0 {
		return out, nil
	}
	useStale := func(err error) (map[int]*Media, error) {
		for id, m := range stale {
			if out[id] == nil {
				out[id] = m
			}
		}
		return out, err
	}
	if !c.Enabled() {
		return useStale(ErrDisabled)
	}
	sort.Ints(need)
	for start := 0; start < len(need); start += PageSize {
		batch := need[start:min(start+PageSize, len(need))]
		got, err := c.fetch(ctx, batch)
		if err != nil {
			return useStale(err)
		}
		at := c.now()
		for _, id := range batch {
			raw, ok := got[id]
			e := Entry{ID: id, FetchedAt: at, NotFound: !ok, Body: raw}
			if ok {
				m, err := decode(raw)
				if err != nil {
					return useStale(err)
				}
				out[id] = m
			}
			if err := c.cache.Put(ctx, e); err != nil {
				return useStale(err)
			}
		}
	}
	return out, nil
}

// Search asks AniList for the anime whose titles match text, best match
// first, at most limit of them (at most MaxSearch). Every record returned
// is put into the cache, as a record asked for by ID would be, so the
// search itself is the only request it costs. The text is trimmed and cut
// to 100 characters; an empty text asks nothing. A search is never served
// from the cache: the caller keeps its own short memory of recent ones.
func (c *Client) Search(ctx context.Context, text string, limit int) ([]*Media, error) {
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > 100 {
		text = string(r[:100])
	}
	if text == "" {
		return nil, nil
	}
	if limit <= 0 || limit > MaxSearch {
		limit = MaxSearch
	}
	if !c.Enabled() {
		return nil, ErrDisabled
	}
	raws, err := c.post(ctx, searchQuery, map[string]any{"search": text, "perPage": limit})
	if err != nil {
		return nil, err
	}
	at := c.now()
	out := make([]*Media, 0, len(raws))
	for _, raw := range raws {
		m, err := decode(raw)
		if err != nil || m.ID <= 0 {
			continue
		}
		if err := c.cache.Put(ctx, Entry{ID: m.ID, FetchedAt: at, Body: raw}); err != nil {
			return out, err
		}
		out = append(out, m)
	}
	return out, nil
}

// fetch asks AniList for one batch of at most PageSize IDs.
func (c *Client) fetch(ctx context.Context, ids []int) (map[int]json.RawMessage, error) {
	raws, err := c.post(ctx, query, map[string]any{"ids": ids, "page": 1})
	if err != nil {
		return nil, err
	}
	out := map[int]json.RawMessage{}
	for _, raw := range raws {
		var head struct {
			ID int `json:"id"`
		}
		if json.Unmarshal(raw, &head) == nil && head.ID > 0 {
			out[head.ID] = raw
		}
	}
	return out, nil
}

// post sends one Page query through the gate and returns its media
// objects in the order AniList gave them.
func (c *Client) post(ctx context.Context, q string, vars map[string]any) ([]json.RawMessage, error) {
	if err := c.minuteGate(ctx); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{"query": q, "variables": vars})
	if err != nil {
		return nil, err
	}
	res, err := c.HTTP.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("anilist: %w", err)
	}
	if res.Status != http.StatusOK {
		return nil, fmt.Errorf("anilist: %w", &netguard.StatusError{Status: res.Status})
	}
	var reply struct {
		Data struct {
			Page struct {
				Media []json.RawMessage `json:"media"`
			} `json:"Page"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(res.Body, &reply); err != nil {
		return nil, fmt.Errorf("anilist: reply is not the expected JSON: %w", err)
	}
	if len(reply.Errors) > 0 {
		msg := reply.Errors[0].Message
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("anilist: the API answered with an error: %s", msg)
	}
	return reply.Data.Page.Media, nil
}

// Walk returns every anime reachable from the start IDs over relations of
// the included types, the start records among them. It asks for one level
// of the graph per request, and stops at maxNodes records (0 means
// DefaultMaxWalk); truncated is then true. Records AniList does not have
// are skipped.
func (c *Client) Walk(ctx context.Context, start []int, include map[string]bool, maxNodes int, force bool) (found map[int]*Media, truncated bool, err error) {
	if maxNodes <= 0 {
		maxNodes = DefaultMaxWalk
	}
	found = map[int]*Media{}
	asked := map[int]bool{}
	level := append([]int(nil), start...)
	for len(level) > 0 {
		var batch []int
		for _, id := range level {
			if id > 0 && !asked[id] {
				if len(asked) >= maxNodes {
					truncated = true
					break
				}
				asked[id] = true
				batch = append(batch, id)
			}
		}
		if len(batch) == 0 {
			break
		}
		got, err := c.Media(ctx, batch, force)
		for id, m := range got {
			found[id] = m
		}
		if err != nil {
			return found, truncated, err
		}
		level = level[:0]
		for _, id := range batch {
			if m := got[id]; m != nil {
				level = append(level, m.Related(include)...)
			}
		}
	}
	return found, truncated, nil
}
