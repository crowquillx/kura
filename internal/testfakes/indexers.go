// Package testfakes holds httptest fakes of the external services Kura
// talks to: Prowlarr, a Torznab indexer, SeaDex, the AnimeTosho-successor
// index, and Decypharr's qBittorrent-compatible and SABnzbd-compatible APIs.
// Each is written from the documents under docs/research/ and from nothing
// else: none is a recording of a live service, and passing a test against
// one says nothing about the live service. Only tests import this package.
package testfakes

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Item is one release an indexer fake lists.
type Item struct {
	Title    string
	InfoHash string // 40 hex; empty for usenet
	Size     int64
	Files    int
	Seeders  int
	// IndexerID and Indexer name the upstream indexer inside Prowlarr.
	IndexerID int
	Indexer   string
	NyaaID    int
	Usenet    bool
	Published time.Time
}

// Prowlarr is a fake of Prowlarr's REST API and per-indexer Newznab feed
// (research/acquisition-and-storage.md, section 8).
type Prowlarr struct {
	Server *httptest.Server
	APIKey string

	mu    sync.Mutex
	items []Item
	// Requests logs "METHOD path?query" of every request, without the key.
	Requests []string
	// Fail makes the next n requests answer with FailStatus (default 429)
	// and a Retry-After of one second.
	Fail       int
	FailStatus int
	// nzbs are the files the download links of usenet items answer with,
	// by NyaaID; a link of an item without one answers 404.
	nzbs map[int][]byte
}

// ServeNZB makes the download link of an item answer with an .nzb.
func (p *Prowlarr) ServeNZB(it Item, nzb []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.nzbs == nil {
		p.nzbs = map[int][]byte{}
	}
	p.nzbs[it.NyaaID] = nzb
}

// Downloads returns how many download links were requested.
func (p *Prowlarr) Downloads() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, r := range p.Requests {
		if strings.Contains(r, "/download?") {
			n++
		}
	}
	return n
}

// NZBDoc writes a synthetic .nzb that names files in the order given, each
// with one segment of its size; a file without a name gets a subject that
// quotes none. Nothing in it is real usenet data.
func NZBDoc(name string, files ...FakeFile) []byte {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">`)
	fmt.Fprintf(&sb, `<head><meta type="name">%s</meta></head>`, esc(name))
	for i, f := range files {
		subject := fmt.Sprintf("[%d/%d] - yEnc (1/1)", i+1, len(files))
		if f.Name != "" {
			subject = fmt.Sprintf("[%d/%d] - &quot;%s&quot; yEnc (1/1)", i+1, len(files), esc(f.Name))
		}
		fmt.Fprintf(&sb, `<file poster="poster@example.invalid" date="1700000000" subject="%s"><groups><group>alt.binaries.example</group></groups>`, subject)
		fmt.Fprintf(&sb, `<segments><segment bytes="%d" number="1">seg%d@example.invalid</segment></segments></file>`, f.Size, i)
	}
	sb.WriteString(`</nzb>`)
	return []byte(sb.String())
}

// NewProwlarr starts the fake.
func NewProwlarr(apiKey string, items ...Item) *Prowlarr {
	p := &Prowlarr{APIKey: apiKey, items: items}
	p.Server = httptest.NewServer(http.HandlerFunc(p.serve))
	return p
}

// Close stops the fake.
func (p *Prowlarr) Close() { p.Server.Close() }

// Add lists more items, as if they had just been posted.
func (p *Prowlarr) Add(items ...Item) {
	p.mu.Lock()
	p.items = append(p.items, items...)
	p.mu.Unlock()
}

// Searches returns how many search requests were made.
func (p *Prowlarr) Searches() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, r := range p.Requests {
		if strings.Contains(r, "/api/v1/search") {
			n++
		}
	}
	return n
}

// SearchQueries returns the query text of every search request, in order.
func (p *Prowlarr) SearchQueries() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []string{}
	for _, r := range p.Requests {
		if u, err := url.Parse(r); err == nil && strings.Contains(u.Path, "/api/v1/search") {
			out = append(out, u.Query().Get("query"))
		}
	}
	return out
}

// match is how a Nyaa-like index searches: every query word must appear in
// the title.
func match(title, query string) bool {
	t := strings.ToLower(title)
	for _, w := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(t, w) {
			return false
		}
	}
	return true
}

// DownloadURL returns the proxied download link the fake lists for an item.
func (p *Prowlarr) DownloadURL(it Item) string { return p.downloadURL(it) }

func (p *Prowlarr) downloadURL(it Item) string {
	// The proxied download link carries the API key, as Prowlarr's does.
	return fmt.Sprintf("%s/%d/download?apikey=%s&link=x&file=%d", p.Server.URL, it.IndexerID, p.APIKey, it.NyaaID)
}

func (p *Prowlarr) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key := r.Header.Get("X-Api-Key")
	if key == "" {
		key = q.Get("apikey")
	}
	logged := r.URL.Query()
	logged.Del("apikey")
	p.mu.Lock()
	p.Requests = append(p.Requests, r.Method+" "+r.URL.Path+"?"+logged.Encode())
	failing := p.Fail > 0
	if failing {
		p.Fail--
	}
	status := p.FailStatus
	items := append([]Item(nil), p.items...)
	var nzb []byte
	if strings.HasSuffix(r.URL.Path, "/download") {
		file, _ := strconv.Atoi(q.Get("file"))
		nzb = p.nzbs[file]
	}
	p.mu.Unlock()
	if key != p.APIKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if failing {
		if status == 0 {
			status = http.StatusTooManyRequests
		}
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(status)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/download") && nzb != nil:
		w.Header().Set("Content-Type", "application/x-nzb")
		_, _ = w.Write(nzb)
	case r.URL.Path == "/api/v1/indexer":
		seen := map[int]bool{}
		list := []map[string]any{}
		for _, it := range items {
			if seen[it.IndexerID] {
				continue
			}
			seen[it.IndexerID] = true
			proto := "torrent"
			if it.Usenet {
				proto = "usenet"
			}
			list = append(list, map[string]any{"id": it.IndexerID, "name": it.Indexer, "protocol": proto, "enable": true, "privacy": "public",
				"capabilities": map[string]any{"supportsRawSearch": true}})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(list)
	case r.URL.Path == "/api/v1/search":
		list := []map[string]any{}
		for _, it := range items {
			if !match(it.Title, q.Get("query")) {
				continue
			}
			m := map[string]any{"guid": fmt.Sprintf("https://nyaa.si/view/%d", it.NyaaID), "title": it.Title, "size": it.Size, "files": it.Files,
				"indexerId": it.IndexerID, "indexer": it.Indexer, "publishDate": it.Published.UTC().Format(time.RFC3339),
				"infoUrl": fmt.Sprintf("https://nyaa.si/view/%d", it.NyaaID), "downloadUrl": p.downloadURL(it), "protocol": "torrent",
				"categories": []map[string]any{{"id": 5070, "name": "TV/Anime"}}}
			if it.Usenet {
				m["protocol"] = "usenet"
			} else {
				m["infoHash"], m["seeders"], m["leechers"] = strings.ToUpper(it.InfoHash), it.Seeders, 1
				m["magnetUrl"] = "magnet:?xt=urn:btih:" + it.InfoHash
			}
			list = append(list, m)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(list)
	case strings.HasSuffix(r.URL.Path, "/api"):
		id, _ := strconv.Atoi(strings.Trim(strings.TrimSuffix(r.URL.Path, "/api"), "/"))
		var mine []Item
		for _, it := range items {
			if it.IndexerID == id && match(it.Title, q.Get("q")) {
				mine = append(mine, it)
			}
		}
		// Prowlarr's XML has the info hash and no magneturl attribute.
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, TorznabXML(mine, false, func(it Item) string { return p.downloadURL(it) }))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func esc(s string) string {
	var sb strings.Builder
	_ = xml.EscapeText(&sb, []byte(s))
	return sb.String()
}

// TorznabXML renders items as a Torznab (or, for usenet items, Newznab)
// feed.
func TorznabXML(items []Item, magnetAttr bool, link func(Item) string) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>`)
	for _, it := range items {
		ns, typ := "torznab", "application/x-bittorrent"
		if it.Usenet {
			ns, typ = "newznab", "application/x-nzb"
		}
		fmt.Fprintf(&sb, `<item><title>%s</title><guid>https://nyaa.si/view/%d</guid><comments>https://nyaa.si/view/%d</comments><pubDate>%s</pubDate><size>%d</size><link>%s</link><enclosure url="%s" length="%d" type="%s"/>`,
			esc(it.Title), it.NyaaID, it.NyaaID, it.Published.UTC().Format(time.RFC1123Z), it.Size, esc(link(it)), esc(link(it)), it.Size, typ)
		fmt.Fprintf(&sb, `<%s:attr name="category" value="5070"/><%s:attr name="files" value="%d"/>`, ns, ns, it.Files)
		if !it.Usenet {
			fmt.Fprintf(&sb, `<torznab:attr name="seeders" value="%d"/><torznab:attr name="peers" value="%d"/><torznab:attr name="infohash" value="%s"/>`, it.Seeders, it.Seeders+1, it.InfoHash)
			if magnetAttr {
				fmt.Fprintf(&sb, `<torznab:attr name="magneturl" value="magnet:?xt=urn:btih:%s"/>`, it.InfoHash)
			}
		}
		sb.WriteString(`</item>`)
	}
	sb.WriteString(`</channel></rss>`)
	return sb.String()
}

// Torznab is a fake of a direct Torznab or Newznab indexer.
type Torznab struct {
	Server *httptest.Server
	APIKey string
	// TVParams is the supportedParams of tv-search in the caps document.
	TVParams string

	mu       sync.Mutex
	items    []Item
	Requests []string
}

// NewTorznab starts the fake.
func NewTorznab(apiKey string, items ...Item) *Torznab {
	t := &Torznab{APIKey: apiKey, items: items, TVParams: "q,season,ep"}
	t.Server = httptest.NewServer(http.HandlerFunc(t.serve))
	return t
}

// Close stops the fake.
func (t *Torznab) Close() { t.Server.Close() }

func (t *Torznab) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	logged := r.URL.Query()
	logged.Del("apikey")
	t.mu.Lock()
	t.Requests = append(t.Requests, r.URL.Path+"?"+logged.Encode())
	items := append([]Item(nil), t.items...)
	t.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	if r.URL.Path != "/api" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if q.Get("apikey") != t.APIKey {
		// Many servers answer errors with HTTP 200.
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><error code="100" description="Incorrect user credentials"/>`)
		return
	}
	switch q.Get("t") {
	case "caps":
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><caps><limits max="100" default="50"/><searching><search available="yes" supportedParams="q"/><tv-search available="yes" supportedParams="%s"/></searching><categories><category id="5000" name="TV"><subcat id="5070" name="Anime"/></category></categories></caps>`, t.TVParams)
	case "search", "tvsearch":
		var mine []Item
		for _, it := range items {
			if match(it.Title, q.Get("q")) {
				mine = append(mine, it)
			}
		}
		fmt.Fprint(w, TorznabXML(mine, true, func(it Item) string { return fmt.Sprintf("%s/dl/%d?apikey=%s", t.Server.URL, it.NyaaID, t.APIKey) }))
	default:
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><error code="202" description="No such function"/>`)
	}
}
