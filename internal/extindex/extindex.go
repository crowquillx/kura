// Package extindex reads the AnimeTosho-successor JSON API by info hash. It
// is optional and off by default (setting index.animetosho.enabled).
//
// What it gives is a file list: per file the name, the exact size, and the
// ED2K and CRC32 hashes the index computed when it downloaded the torrent
// (docs/research/anidb-identification.md, section 2.4). Kura uses the list
// only as manifest evidence: an exact name-and-size correspondence between
// a backend's file and the index's raises the confidence of an
// identification, and the ED2K is recorded for a later AniDB lookup. The
// file list alone never produces tier "verified": that needs an AniDB file
// record. AniDBFile asks for one through the function the application
// installs (the AniDB UDP client); while there is none it fails with
// ErrAniDBLookupUnavailable.
//
// The successor has one operator and no published terms. Nothing here has
// been run against it; the tests use a fake written from the research
// document.
package extindex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/release"
)

// DefaultBaseURL is the successor's feed host named in the research.
const DefaultBaseURL = "https://feed.animetosho.net"

// ErrAniDBLookupUnavailable is what AniDBFile returns while no AniDB lookup
// is installed: an ED2K from the index cannot be turned into a file record.
var ErrAniDBLookupUnavailable = errors.New("extindex: no AniDB file lookup is available")

// AniDBLookup returns the AniDB file record for an ED2K and an exact size,
// or nil when AniDB has none. internal/app supplies it, built on the UDP
// client of internal/anidb with its limiter; this package never talks to
// AniDB itself.
type AniDBLookup func(ctx context.Context, ed2k string, size int64) (*identify.ExternalMatch, error)

// ErrUnavailable reports that the index could not be read.
var ErrUnavailable = errors.New("extindex: unavailable")

// Torrent is the index's record of one torrent.
type Torrent struct {
	ID       int    `json:"id"`
	Title    string `json:"title"`
	InfoHash string `json:"info_hash"`
	// AID is the index's own AniDB anime association for the torrent. It is
	// the index's claim, on the torrent and not on any file.
	AID     int                     `json:"anidb_aid"`
	IsBatch bool                    `json:"is_batch"`
	Files   []identify.ExternalFile `json:"files"`
}

type cached struct {
	at time.Time
	t  *Torrent
}

// Client reads the index. Keep one per configuration.
type Client struct {
	base string
	http *netguard.Client
	ttl  time.Duration
	now  func() time.Time
	// AniDB, when set, performs AniDBFile.
	AniDB AniDBLookup

	mu    sync.Mutex
	cache map[string]cached
}

var _ identify.ExternalIndex = (*Client)(nil)

// New builds a client for the index at baseURL ("" means DefaultBaseURL).
func New(baseURL string, allowPrivate bool) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{base: strings.TrimRight(baseURL, "/"), ttl: 24 * time.Hour, now: time.Now, cache: map[string]cached{},
		http: &netguard.Client{HTTP: netguard.NewHTTPClient(allowPrivate, 30*time.Second), UserAgent: "kura (anime library manager; file list lookup)",
			MinInterval: 3 * time.Second, MaxBody: 32 << 20}}
}

// HTTP exposes the polite client so tests can remove its waits.
func (c *Client) HTTP() *netguard.Client { return c.http }

type wireFile struct {
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	CRC32    string `json:"crc32"`
	ED2K     string `json:"ed2k"`
}

type wireTorrent struct {
	ID       int        `json:"id"`
	Title    string     `json:"title"`
	InfoHash string     `json:"info_hash"`
	AID      *int       `json:"anidb_aid"`
	IsBatch  bool       `json:"is_batch"`
	Deleted  bool       `json:"deleted"`
	Files    []wireFile `json:"files"`
}

// Torrent returns the index's record for an info hash, or nil when it has
// none. Both outcomes are cached for a day.
func (c *Client) Torrent(ctx context.Context, infoHash string) (*Torrent, error) {
	hash := release.NormalizeInfoHash(infoHash)
	if hash == "" {
		return nil, errors.New("extindex: not an info hash")
	}
	c.mu.Lock()
	if e, ok := c.cache[hash]; ok && c.now().Sub(e.at) < c.ttl {
		c.mu.Unlock()
		return e.t, nil
	}
	c.mu.Unlock()
	target := c.base + "/json?" + url.Values{"show": {"torrent"}, "btih": {hash}}.Encode()
	res, err := c.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, errors.New("extindex: the base URL is not valid")
		}
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var out *Torrent
	switch {
	case res.Status == http.StatusNotFound:
	case res.Status != http.StatusOK:
		return nil, fmt.Errorf("%w: HTTP %d", ErrUnavailable, res.Status)
	default:
		var w *wireTorrent
		if err := json.Unmarshal(res.Body, &w); err != nil {
			return nil, fmt.Errorf("%w: the answer is not the expected JSON", ErrUnavailable)
		}
		// Hash casing varies between new and imported entries.
		if w != nil && !w.Deleted && release.NormalizeInfoHash(w.InfoHash) == hash {
			out = &Torrent{ID: w.ID, Title: w.Title, InfoHash: hash, IsBatch: w.IsBatch, Files: []identify.ExternalFile{}}
			if w.AID != nil && *w.AID > 0 {
				out.AID = *w.AID
			}
			for _, f := range w.Files {
				out.Files = append(out.Files, identify.ExternalFile{Name: f.Filename, Size: f.Size, ED2K: strings.ToUpper(f.ED2K), CRC32: strings.ToUpper(f.CRC32)})
			}
		}
	}
	c.mu.Lock()
	c.cache[hash] = cached{at: c.now(), t: out}
	c.mu.Unlock()
	return out, nil
}

// FilesByInfoHash lists the files of a torrent with their hashes.
func (c *Client) FilesByInfoHash(ctx context.Context, infoHash string) ([]identify.ExternalFile, error) {
	t, err := c.Torrent(ctx, infoHash)
	if err != nil || t == nil {
		return nil, err
	}
	return t.Files, nil
}

// AniDBFile returns the AniDB file record for an ED2K the index supplied
// and the file's exact size, or nil when AniDB has none. A hit is what
// gives tier "verified"; the hash is the index's, so the claim is labelled
// "hash from index" and content_verified stays false.
func (c *Client) AniDBFile(ctx context.Context, ed2k string, size int64) (*identify.ExternalMatch, error) {
	if c.AniDB == nil {
		return nil, ErrAniDBLookupUnavailable
	}
	if size <= 0 || len(strings.TrimSpace(ed2k)) != 32 {
		return nil, errors.New("extindex: an AniDB file lookup needs an ED2K hash and the exact size")
	}
	return c.AniDB(ctx, strings.ToUpper(strings.TrimSpace(ed2k)), size)
}

// Manifest returns the manifest evidence for one backend file: the index's
// file of the same base name and the same exact size, if it lists one.
func (t *Torrent) Manifest(name string, size int64) []identify.ManifestEntry {
	if t == nil || size <= 0 {
		return nil
	}
	for _, f := range t.Files {
		if f.Size == size && path.Base(f.Name) == path.Base(name) {
			e := identify.ManifestEntry{Provider: "animetosho", Name: path.Base(f.Name), Size: f.Size, ED2K: f.ED2K, CRC32: f.CRC32,
				Note: "file list of the index's torrent record"}
			if t.AID > 0 {
				e.AIDs = []int{t.AID}
			}
			return []identify.ManifestEntry{e}
		}
	}
	return nil
}

// BySize returns the manifest evidence of every file of the torrent record
// with exactly this byte length, whatever its name, with MatchedBy "size".
// It is for a backend file whose own name is obfuscated; the caller decides
// whether a match is unique and one-to-one.
func (t *Torrent) BySize(size int64) []identify.ManifestEntry {
	if t == nil || size <= 0 {
		return nil
	}
	var out []identify.ManifestEntry
	for _, f := range t.Files {
		if f.Size != size {
			continue
		}
		e := identify.ManifestEntry{Provider: "animetosho", Name: path.Base(f.Name), Size: f.Size, ED2K: f.ED2K, CRC32: f.CRC32,
			Note: "file list of the index's torrent record", MatchedBy: identify.MatchedBySize}
		if t.AID > 0 {
			e.AIDs = []int{t.AID}
		}
		out = append(out, e)
	}
	return out
}
