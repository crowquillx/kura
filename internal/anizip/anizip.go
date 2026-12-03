// Package anizip reads episode metadata from ani.zip, a community service
// that joins AniDB's episode list with titles, air dates, overviews and
// stills from other databases, keyed by AniDB anime ID.
//
// ani.zip is unofficial and undocumented. It publishes no terms of use and
// no rate limit, and it can change or disappear without notice. The client
// is therefore careful and replaceable: one request per second at most,
// every reply cached by the caller's store (seven days for an anime that
// has finished, one day for one that is airing, and never a second request
// for the same anime within twelve hours), a capped reply size, tolerant
// parsing, and one setting that switches it off (metadata.anizip.enabled).
// Nothing in Kura depends on it: without it episodes are published with
// their numbers only.
//
// It is the only package that talks to ani.zip. The tests use an httptest
// fake written from replies seen by hand; the reply shape is not
// guaranteed.
package anizip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// DefaultBaseURL is the host of the service.
const DefaultBaseURL = "https://api.ani.zip"

const (
	DefaultInterval = time.Second
	FinishedAge     = 7 * 24 * time.Hour
	AiringAge       = 24 * time.Hour
	// MinAge is the age below which a reply is never fetched again.
	MinAge = 12 * time.Hour
	// MaxBody caps a reply. A long-running show's reply is about 1 MB.
	MaxBody = 8 << 20
	// finishedAfter is how long after its last air date an anime counts as
	// finished: the service states no status.
	finishedAfter = 30 * 24 * time.Hour
)

// ErrDisabled reports a client without a base URL.
var ErrDisabled = errors.New("ani.zip: disabled")

// ErrNotFound reports an anime the service does not know.
var ErrNotFound = errors.New("ani.zip: no such anime")

// Entry is one cached reply.
type Entry struct {
	AID       int
	FetchedAt time.Time
	NotFound  bool
	Finished  bool
	Body      []byte
}

// Cache persists the replies. The application implements it in SQL.
type Cache interface {
	Get(ctx context.Context, aid int) (Entry, bool, error)
	Put(ctx context.Context, e Entry) error
}

// flexInt reads a number the service writes sometimes as a number and
// sometimes as a string; anything else is 0.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if n, err := strconv.ParseFloat(s, 64); err == nil && n > 0 && n < 1e9 {
		*f = flexInt(n)
	}
	return nil
}

// flexString reads a string, or a number as its text; anything else is "".
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if json.Unmarshal(b, &n) == nil {
		*f = flexString(n.String())
	}
	return nil
}

// flexTitles reads a map of language code to title and skips values that
// are not strings.
type flexTitles map[string]string

func (f *flexTitles) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if json.Unmarshal(b, &raw) != nil {
		return nil
	}
	out := flexTitles{}
	for k, v := range raw {
		var s string
		if json.Unmarshal(v, &s) == nil && strings.TrimSpace(s) != "" {
			out[k] = strings.TrimSpace(s)
		}
	}
	*f = out
	return nil
}

// Episode is one episode of a reply. Kind and Number are parsed from the
// reply's key, which is AniDB's episode label: "1", "S1", "C2".
type Episode struct {
	Kind   string
	Number int
	// Titles by language code: "en", "x-jat", "ja".
	Titles  map[string]string
	AirDate string // YYYY-MM-DD or ""
	// AirTime is when the episode airs or aired, in UTC (RFC 3339), from
	// the reply's airDateUtc; "" when the reply has none. The date in
	// AirDate is the broadcaster's local date and may differ from it.
	AirTime  string
	Runtime  int // minutes
	Overview string
	Image    string
	AniDBEID int
}

type rawEpisode struct {
	Title    flexTitles `json:"title"`
	AirDate  flexString `json:"airDate"`
	AirDate2 flexString `json:"airdate"`
	AirUTC   flexString `json:"airDateUtc"`
	Runtime  flexInt    `json:"runtime"`
	Length   flexInt    `json:"length"`
	Overview flexString `json:"overview"`
	Summary  flexString `json:"summary"`
	Image    flexString `json:"image"`
	EID      flexInt    `json:"anidbEid"`
}

// Image is one show-level image of a reply.
type Image struct {
	CoverType string // "Poster", "Fanart", "Banner", "Clearlogo"
	URL       string
}

// Mapping is a parsed reply.
type Mapping struct {
	Titles   map[string]string
	Episodes []Episode
	Images   []Image
	// AniListID is the AniList ID the service ties the anime to, 0 when it
	// states none.
	AniListID int
	// Skipped counts episode entries that could not be read.
	Skipped int
}

// Image returns the URL of the first image of a cover type, or "".
func (m *Mapping) Image(coverType string) string {
	for _, i := range m.Images {
		if strings.EqualFold(i.CoverType, coverType) {
			return i.URL
		}
	}
	return ""
}

// ParseLabel reads an AniDB episode label: "7" is regular episode 7, and a
// letter S, C, T, P or O before the number names the kind.
func ParseLabel(label string) (kind string, number int, ok bool) {
	label = strings.TrimSpace(label)
	kind = "R"
	if label != "" && strings.ContainsRune("SCTPO", rune(label[0]|0x20)-0x20) && (label[0] < '0' || label[0] > '9') {
		kind, label = strings.ToUpper(label[:1]), label[1:]
	}
	n, err := strconv.Atoi(label)
	if err != nil || n <= 0 || n > 99999 {
		return "", 0, false
	}
	return kind, n, true
}

func validDate(s string) string {
	if len(s) >= 10 {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s[:10]
		}
	}
	return ""
}

// validTime returns an RFC 3339 time in UTC, or "" for anything else.
func validTime(s string) string {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Parse reads a reply. It is tolerant: a field of an unexpected type is
// left empty and an episode entry that cannot be read is counted in
// Skipped. Only a body that is not a JSON object is an error.
func Parse(body []byte) (*Mapping, error) {
	var raw struct {
		Titles   flexTitles                 `json:"titles"`
		Episodes map[string]json.RawMessage `json:"episodes"`
		Images   []struct {
			CoverType flexString `json:"coverType"`
			URL       flexString `json:"url"`
		} `json:"images"`
		Mappings struct {
			AniListID flexInt `json:"anilist_id"`
		} `json:"mappings"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("ani.zip: reply is not the expected JSON: %w", err)
	}
	m := &Mapping{Titles: raw.Titles, AniListID: int(raw.Mappings.AniListID)}
	for _, i := range raw.Images {
		if i.URL != "" {
			m.Images = append(m.Images, Image{CoverType: string(i.CoverType), URL: string(i.URL)})
		}
	}
	for label, body := range raw.Episodes {
		kind, n, ok := ParseLabel(label)
		var e rawEpisode
		if !ok || json.Unmarshal(body, &e) != nil {
			m.Skipped++
			continue
		}
		ep := Episode{Kind: kind, Number: n, Titles: e.Title, Runtime: int(e.Runtime), Image: string(e.Image), AniDBEID: int(e.EID),
			AirDate: validDate(string(e.AirDate)), Overview: strings.TrimSpace(string(e.Overview))}
		if ep.AirDate == "" {
			ep.AirDate = validDate(string(e.AirDate2))
		}
		ep.AirTime = validTime(string(e.AirUTC))
		if ep.Runtime == 0 {
			ep.Runtime = int(e.Length)
		}
		if ep.Overview == "" {
			ep.Overview = strings.TrimSpace(string(e.Summary))
		}
		m.Episodes = append(m.Episodes, ep)
	}
	return m, nil
}

// finished reports whether the last regular episode aired long enough ago
// for the list to be taken as complete.
func (m *Mapping) finished(now time.Time) bool {
	last := ""
	for _, e := range m.Episodes {
		if e.Kind == "R" && e.AirDate > last {
			last = e.AirDate
		}
	}
	if last == "" {
		return false
	}
	t, err := time.Parse("2006-01-02", last)
	return err == nil && now.Sub(t) > finishedAfter
}

// Config configures a Client.
type Config struct {
	// BaseURL is the service; "" disables the client.
	BaseURL      string
	AllowPrivate bool
	Interval     time.Duration
	OnRequest    func(status int, err error)
}

// Client is the polite ani.zip client.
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
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Client{cfg: cfg, cache: cache, HTTP: &netguard.Client{HTTP: netguard.NewHTTPClient(cfg.AllowPrivate, 30*time.Second),
		UserAgent: "kura (anime library manager)", MinInterval: cfg.Interval, MaxBody: MaxBody, Retries: 1,
		BackoffBase: 5 * time.Second, BackoffCap: 60 * time.Second, OnAttempt: cfg.OnRequest}}
}

// Enabled reports whether the client may send requests.
func (c *Client) Enabled() bool { return c != nil && c.cfg.BaseURL != "" }

func (c *Client) now() time.Time {
	if c.HTTP.Now != nil {
		return c.HTTP.Now()
	}
	return time.Now()
}

// Result is the answer for one anime.
type Result struct {
	Mapping   *Mapping
	FetchedAt time.Time
	// Cached is true when no request was sent.
	Cached bool
}

// Get returns the mapping of an AniDB anime: from the cache while it is
// fresh, from the service otherwise. force lowers the reuse age to MinAge
// and no further. When the service cannot be reached and the cache holds an
// older reply, that reply is returned together with the error.
func (c *Client) Get(ctx context.Context, aid int, force bool) (Result, error) {
	if aid <= 0 {
		return Result{}, fmt.Errorf("ani.zip: invalid AniDB ID %d", aid)
	}
	e, ok, err := c.cache.Get(ctx, aid)
	if err != nil {
		return Result{}, err
	}
	var old *Mapping
	if ok && !e.NotFound {
		if old, err = Parse(e.Body); err != nil {
			ok = false
		}
	}
	if ok {
		age, limit := c.now().Sub(e.FetchedAt), AiringAge
		if e.Finished || e.NotFound {
			limit = FinishedAge
		}
		if force {
			limit = MinAge
		}
		if age < MinAge || age < limit {
			if e.NotFound {
				return Result{FetchedAt: e.FetchedAt, Cached: true}, ErrNotFound
			}
			return Result{Mapping: old, FetchedAt: e.FetchedAt, Cached: true}, nil
		}
	}
	fallback := func(err error) (Result, error) {
		if old != nil {
			return Result{Mapping: old, FetchedAt: e.FetchedAt, Cached: true}, err
		}
		return Result{}, err
	}
	if !c.Enabled() {
		return fallback(ErrDisabled)
	}
	res, err := c.HTTP.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.BaseURL+"/mappings?anidb_id="+strconv.Itoa(aid), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	if err != nil {
		return fallback(fmt.Errorf("ani.zip: %w", err))
	}
	now := c.now()
	switch {
	case res.Status == http.StatusNotFound:
		if err := c.cache.Put(ctx, Entry{AID: aid, FetchedAt: now, NotFound: true}); err != nil {
			return Result{}, err
		}
		return Result{FetchedAt: now}, ErrNotFound
	case res.Status != http.StatusOK:
		return fallback(fmt.Errorf("ani.zip: %w", &netguard.StatusError{Status: res.Status}))
	}
	m, err := Parse(res.Body)
	if err != nil {
		return fallback(err)
	}
	if err := c.cache.Put(ctx, Entry{AID: aid, FetchedAt: now, Finished: m.finished(now), Body: res.Body}); err != nil {
		return Result{}, err
	}
	return Result{Mapping: m, FetchedAt: now}, nil
}
