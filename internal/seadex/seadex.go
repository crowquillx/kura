// Package seadex reads SeaDex, the community's list of the best release per
// anime, and uses it two ways: to mark search results as a SeaDex pick, and
// as manifest evidence, because every SeaDex torrent record lists its files
// by exact name and byte length.
//
// SeaDex is a PocketBase application keyed by AniList ID; the facts are in
// docs/research/mappings-and-parsing.md, section 4. It publishes no terms
// and no rate limit, so the client is off by default, spaces its requests,
// caches every answer and sends a descriptive User-Agent. It has not been
// run against the live service; the tests use a fake written from the
// research document.
package seadex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/release"
)

// DefaultBaseURL is the host the research found SeaDex on.
const DefaultBaseURL = "https://seadex.moe"

// SettingKey is the settings key that holds Config.
const SettingKey = "seadex"

// Config is the stored SeaDex configuration.
type Config struct {
	Enabled bool   `json:"enabled"`
	BaseURL string `json:"base_url"`
	// CacheHours is how long an entry is reused (default 6).
	CacheHours int `json:"cache_hours"`
}

// Normalize fills the defaults.
func (c *Config) Normalize() {
	if c.BaseURL == "" {
		c.BaseURL = DefaultBaseURL
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.CacheHours <= 0 {
		c.CacheHours = 6
	}
}

// Validate checks a configuration before it is stored.
func (c Config) Validate() error {
	if err := netguard.CheckURL(c.BaseURL); err != nil {
		return err
	}
	if c.CacheHours < 1 || c.CacheHours > 24*30 {
		return errors.New("cache_hours must be from 1 to 720")
	}
	return nil
}

// File is one file of a SeaDex torrent record.
type File struct {
	Name   string `json:"name"`
	Length int64  `json:"length"`
}

// Torrent is one SeaDex torrent record.
type Torrent struct {
	// InfoHash is the lower-case hex hash; empty when SeaDex redacts it,
	// which it does for private trackers.
	InfoHash  string `json:"info_hash,omitempty"`
	Redacted  bool   `json:"redacted,omitempty"`
	Tracker   string `json:"tracker"`
	Group     string `json:"release_group"`
	IsBest    bool   `json:"is_best"`
	DualAudio bool   `json:"dual_audio"`
	URL       string `json:"url,omitempty"`
	Files     []File `json:"files"`
}

// Entry is SeaDex's record for one AniList anime. Found is false when
// SeaDex has none.
type Entry struct {
	AniListID  int       `json:"anilist_id"`
	Found      bool      `json:"found"`
	Notes      string    `json:"notes,omitempty"`
	Incomplete bool      `json:"incomplete,omitempty"`
	Updated    string    `json:"updated,omitempty"`
	Torrents   []Torrent `json:"torrents"`
}

type cached struct {
	at    time.Time
	entry Entry
}

// Client reads SeaDex. Keep one per configuration: it holds the cache and
// the rate limiter.
type Client struct {
	cfg  Config
	http *netguard.Client
	now  func() time.Time

	mu    sync.Mutex
	cache map[int]cached
}

// New builds a client.
func New(cfg Config, allowPrivate bool) *Client {
	cfg.Normalize()
	return &Client{cfg: cfg, now: time.Now, cache: map[int]cached{},
		http: &netguard.Client{HTTP: netguard.NewHTTPClient(allowPrivate, 30*time.Second), UserAgent: "kura (anime library manager; SeaDex lookup)",
			MinInterval: 2 * time.Second, MaxBody: 8 << 20}}
}

// HTTP exposes the polite client so tests can remove its waits.
func (c *Client) HTTP() *netguard.Client { return c.http }

// ErrUnavailable reports that SeaDex could not be read.
var ErrUnavailable = errors.New("seadex: unavailable")

type pbTorrent struct {
	InfoHash     string `json:"infoHash"`
	Tracker      string `json:"tracker"`
	ReleaseGroup string `json:"releaseGroup"`
	IsBest       bool   `json:"isBest"`
	DualAudio    bool   `json:"dualAudio"`
	URL          string `json:"url"`
	Files        []File `json:"files"`
}

type pbPage struct {
	Items []struct {
		AlID       int    `json:"alID"`
		Notes      string `json:"notes"`
		Incomplete bool   `json:"incomplete"`
		Updated    string `json:"updated"`
		Expand     struct {
			Trs []pbTorrent `json:"trs"`
		} `json:"expand"`
	} `json:"items"`
}

// Entry returns SeaDex's record for an AniList ID, from the cache when it is
// fresh. A missing record is cached like a present one.
func (c *Client) Entry(ctx context.Context, anilistID int) (Entry, error) {
	if anilistID <= 0 {
		return Entry{}, errors.New("seadex: the AniList ID must be positive")
	}
	c.mu.Lock()
	if e, ok := c.cache[anilistID]; ok && c.now().Sub(e.at) < time.Duration(c.cfg.CacheHours)*time.Hour {
		c.mu.Unlock()
		return e.entry, nil
	}
	c.mu.Unlock()
	q := url.Values{"filter": {"alID=" + strconv.Itoa(anilistID)}, "expand": {"trs"}, "perPage": {"500"}, "skipTotal": {"true"}}
	target := c.cfg.BaseURL + "/api/collections/entries/records?" + q.Encode()
	res, err := c.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, errors.New("seadex: the base URL is not valid")
		}
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	if err != nil {
		return Entry{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if res.Status != http.StatusOK {
		return Entry{}, fmt.Errorf("%w: HTTP %d", ErrUnavailable, res.Status)
	}
	var page pbPage
	if err := json.Unmarshal(res.Body, &page); err != nil {
		return Entry{}, fmt.Errorf("%w: the answer is not the expected JSON", ErrUnavailable)
	}
	entry := Entry{AniListID: anilistID, Torrents: []Torrent{}}
	for _, it := range page.Items {
		if it.AlID != anilistID {
			continue
		}
		entry.Found, entry.Notes, entry.Incomplete, entry.Updated = true, it.Notes, it.Incomplete, it.Updated
		for _, t := range it.Expand.Trs {
			tr := Torrent{InfoHash: release.NormalizeInfoHash(t.InfoHash), Tracker: t.Tracker, Group: t.ReleaseGroup, IsBest: t.IsBest,
				DualAudio: t.DualAudio, URL: t.URL, Files: t.Files}
			// A private tracker's hash is the literal "<redacted>".
			tr.Redacted = tr.InfoHash == ""
			if tr.Files == nil {
				tr.Files = []File{}
			}
			entry.Torrents = append(entry.Torrents, tr)
		}
	}
	c.mu.Lock()
	c.cache[anilistID] = cached{at: c.now(), entry: entry}
	c.mu.Unlock()
	return entry, nil
}

// Listing is everything SeaDex says about one AniDB anime: the entries of
// the AniList IDs the datasets link it to.
type Listing struct {
	AID     int     `json:"aid"`
	Entries []Entry `json:"entries"`
}

// Listed reports whether SeaDex has any record for the anime.
func (l Listing) Listed() bool {
	for _, e := range l.Entries {
		if e.Found {
			return true
		}
	}
	return false
}

// AniListIDs returns the AniList IDs the datasets link an AniDB anime to.
func AniListIDs(ix *mapping.Index, aid int) []int {
	var out []int
	for _, l := range ix.Links(aid) {
		if l.Provider != "anilist" {
			continue
		}
		if id, err := strconv.Atoi(l.ExternalID); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	sort.Ints(out)
	return out
}

// ForAnime reads the entries of an AniDB anime, mapped to AniList through
// the datasets. An anime with no AniList link has an empty listing.
func (c *Client) ForAnime(ctx context.Context, ix *mapping.Index, aid int) (Listing, error) {
	l := Listing{AID: aid, Entries: []Entry{}}
	for _, id := range AniListIDs(ix, aid) {
		e, err := c.Entry(ctx, id)
		if err != nil {
			return l, err
		}
		l.Entries = append(l.Entries, e)
	}
	return l, nil
}

// Marks.
const (
	MarkBest = "best"
	MarkAlt  = "alt"
)

func mark(t Torrent) string {
	if t.IsBest {
		return MarkBest
	}
	return MarkAlt
}

func sameFiles(want []File, have []File) bool {
	if len(want) == 0 || len(want) != len(have) {
		return false
	}
	type k struct {
		name string
		size int64
	}
	set := map[k]int{}
	for _, f := range have {
		set[k{path.Base(f.Name), f.Length}]++
	}
	for _, f := range want {
		key := k{path.Base(f.Name), f.Length}
		if set[key] == 0 {
			return false
		}
		set[key]--
	}
	return true
}

// Mark says whether a release is a SeaDex pick: "best", "alt" or "". The
// info hash decides when both sides have one. Otherwise, and for the
// private-tracker records whose hash SeaDex redacts, the release matches a
// record only when its file list equals the record's exactly, by name and by
// byte length; files may be nil when the caller has no file list.
func (l Listing) Mark(infoHash string, files []File) string {
	infoHash = release.NormalizeInfoHash(infoHash)
	best := ""
	for _, e := range l.Entries {
		for _, t := range e.Torrents {
			match := t.InfoHash == infoHash
			if infoHash == "" || t.InfoHash == "" {
				match = sameFiles(files, t.Files)
			}
			if match {
				if m := mark(t); m == MarkBest {
					return MarkBest
				} else {
					best = m
				}
			}
		}
	}
	return best
}

// Record returns the torrent record with this info hash that lists its
// files: the best-marked one when several records share the hash. A
// redacted record has no hash and is never returned.
func (l Listing) Record(infoHash string) (Torrent, bool) {
	infoHash = release.NormalizeInfoHash(infoHash)
	var found *Torrent
	if infoHash == "" {
		return Torrent{}, false
	}
	for i := range l.Entries {
		for j := range l.Entries[i].Torrents {
			t := &l.Entries[i].Torrents[j]
			if t.InfoHash != infoHash || len(t.Files) == 0 {
				continue
			}
			if found == nil || (t.IsBest && !found.IsBest) {
				found = t
			}
		}
	}
	if found == nil {
		return Torrent{}, false
	}
	return *found, true
}

// MarkRelease marks a search result. A single-file release whose title is
// its file name can match a redacted record by name and size.
func (l Listing) MarkRelease(r *release.Release) string {
	var files []File
	if r.Files <= 1 && r.Size > 0 {
		files = []File{{Name: r.Title, Length: r.Size}}
	}
	return l.Mark(r.InfoHash, files)
}

// Manifest returns the manifest evidence for one file: an entry for every
// SeaDex torrent record of the anime that lists a file of this exact base
// name and byte length. When infoHash is given, records with another known
// hash are left out.
func (l Listing) Manifest(infoHash, name string, size int64) []identify.ManifestEntry {
	infoHash = release.NormalizeInfoHash(infoHash)
	// The same release is often recorded twice, on a public and on a
	// private tracker: one entry is enough, the best-marked one.
	var found *identify.ManifestEntry
	for _, e := range l.Entries {
		for _, t := range e.Torrents {
			if infoHash != "" && t.InfoHash != "" && t.InfoHash != infoHash {
				continue
			}
			for _, f := range t.Files {
				if size <= 0 || f.Length != size || path.Base(f.Name) != path.Base(name) {
					continue
				}
				if found != nil && !(t.IsBest && !strings.Contains(found.Note, "SeaDex "+MarkBest)) {
					continue
				}
				found = &identify.ManifestEntry{Provider: "seadex", Name: path.Base(f.Name), Size: f.Length, AIDs: []int{l.AID},
					Note: "SeaDex " + mark(t) + " (" + t.Group + ", " + t.Tracker + ")"}
			}
		}
	}
	if found == nil {
		return nil
	}
	return []identify.ManifestEntry{*found}
}

// BySize returns the manifest evidence of every file of exactly this byte
// length in any torrent record of the anime, whatever its name and info
// hash, with MatchedBy "size": one entry per distinct base name, the
// best-marked record's when several list it, sorted by name. It is for a
// file whose own name is obfuscated; the caller decides whether a match is
// unique and one-to-one.
func (l Listing) BySize(size int64) []identify.ManifestEntry {
	if size <= 0 {
		return nil
	}
	found := map[string]identify.ManifestEntry{}
	for _, e := range l.Entries {
		for _, t := range e.Torrents {
			for _, f := range t.Files {
				name := path.Base(f.Name)
				if f.Length != size || name == "" || name == "." || name == "/" {
					continue
				}
				if cur, ok := found[name]; ok && !(t.IsBest && !strings.Contains(cur.Note, "SeaDex "+MarkBest)) {
					continue
				}
				found[name] = identify.ManifestEntry{Provider: "seadex", Name: name, Size: f.Length, AIDs: []int{l.AID},
					Note: "SeaDex " + mark(t) + " (" + t.Group + ", " + t.Tracker + ")", MatchedBy: identify.MatchedBySize}
			}
		}
	}
	names := make([]string, 0, len(found))
	for n := range found {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]identify.ManifestEntry, 0, len(names))
	for _, n := range names {
		out = append(out, found[n])
	}
	return out
}
