package testfakes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// SeaDexTorrent is one torrent record of the SeaDex fake. InfoHash may be
// the literal "<redacted>", as SeaDex writes it for private trackers.
type SeaDexTorrent struct {
	InfoHash  string
	Tracker   string
	Group     string
	IsBest    bool
	DualAudio bool
	Files     map[string]int64 // name -> length
}

// SeaDex is a fake of SeaDex's PocketBase API
// (research/mappings-and-parsing.md, section 4).
type SeaDex struct {
	Server *httptest.Server

	mu       sync.Mutex
	entries  map[int][]SeaDexTorrent
	Requests []string
	Agents   []string
	Fail     int
}

// NewSeaDex starts the fake.
func NewSeaDex() *SeaDex {
	s := &SeaDex{entries: map[int][]SeaDexTorrent{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Close stops the fake.
func (s *SeaDex) Close() { s.Server.Close() }

// Set replaces the torrents of an AniList entry.
func (s *SeaDex) Set(anilistID int, torrents ...SeaDexTorrent) {
	s.mu.Lock()
	s.entries[anilistID] = torrents
	s.mu.Unlock()
}

func (s *SeaDex) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.Requests = append(s.Requests, r.URL.Path+"?"+r.URL.RawQuery)
	s.Agents = append(s.Agents, r.Header.Get("User-Agent"))
	failing := s.Fail > 0
	if failing {
		s.Fail--
	}
	s.mu.Unlock()
	if failing {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if r.URL.Path != "/api/collections/entries/records" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var id int
	if _, err := fmt.Sscanf(r.URL.Query().Get("filter"), "alID=%d", &id); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	torrents, ok := s.entries[id]
	s.mu.Unlock()
	items := []map[string]any{}
	if ok {
		var trs []map[string]any
		for i, t := range torrents {
			files := []map[string]any{}
			for name, length := range t.Files {
				files = append(files, map[string]any{"name": name, "length": length})
			}
			url := "https://nyaa.si/view/1"
			if t.InfoHash == "<redacted>" {
				url = "/torrents.php?id=1&torrentid=2"
			}
			trs = append(trs, map[string]any{"id": fmt.Sprintf("t%d", i), "infoHash": t.InfoHash, "tracker": t.Tracker, "releaseGroup": t.Group,
				"isBest": t.IsBest, "dualAudio": t.DualAudio, "tags": []string{}, "url": url, "files": files})
		}
		items = append(items, map[string]any{"id": "e1", "alID": id, "notes": "fixture", "incomplete": false, "theoreticalBest": "",
			"updated": "2026-11-01 00:00:00.000Z", "expand": map[string]any{"trs": trs}})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"page": 1, "perPage": 500, "items": items})
}

// IndexFile is one file of an AnimeTosho fake torrent.
type IndexFile struct {
	Name  string
	Size  int64
	ED2K  string
	CRC32 string
}

// AnimeTosho is a fake of the successor's JSON API, by info hash only
// (research/anidb-identification.md, section 2.4).
type AnimeTosho struct {
	Server *httptest.Server

	mu       sync.Mutex
	torrents map[string]map[string]any
	Requests int
}

// NewAnimeTosho starts the fake.
func NewAnimeTosho() *AnimeTosho {
	a := &AnimeTosho{torrents: map[string]map[string]any{}}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.Requests++
		t, ok := a.torrents[strings.ToLower(r.URL.Query().Get("btih"))]
		a.mu.Unlock()
		if r.URL.Path != "/json" || r.URL.Query().Get("show") != "torrent" || !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(t)
	}))
	return a
}

// Close stops the fake.
func (a *AnimeTosho) Close() { a.Server.Close() }

// Set records a torrent. The stored hash is upper-case, as on the legacy
// entries the research found.
func (a *AnimeTosho) Set(infoHash, title string, aid int, files ...IndexFile) {
	list := []map[string]any{}
	for i, f := range files {
		list = append(list, map[string]any{"id": i + 1, "filename": f.Name, "size": f.Size, "crc32": f.CRC32, "ed2k": strings.ToLower(f.ED2K), "is_archive": false})
	}
	t := map[string]any{"id": 1, "title": title, "info_hash": strings.ToUpper(infoHash), "anidb_aid": aid, "anidb_eid": nil, "anidb_fid": nil,
		"is_batch": len(files) > 1, "deleted": false, "num_files": len(files), "files": list}
	if aid == 0 {
		t["anidb_aid"] = nil
	}
	a.mu.Lock()
	a.torrents[strings.ToLower(infoHash)] = t
	a.mu.Unlock()
}
