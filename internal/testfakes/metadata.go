package testfakes

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AniListRel is one relation edge of a fake AniList record.
type AniListRel struct {
	Type string // PREQUEL, SEQUEL, SIDE_STORY, ADAPTATION, …
	ID   int
	// Manga marks the target as a manga: the client must not follow it.
	Manga bool
}

// AniListMedia builds a media object the way AniList's GraphQL API returns
// one for the query in internal/anilist. start is {year, month, day}.
func AniListMedia(id int, english, romaji string, start [3]int, status string, rels ...AniListRel) map[string]any {
	edges := []any{}
	for _, r := range rels {
		typ := "ANIME"
		if r.Manga {
			typ = "MANGA"
		}
		edges = append(edges, map[string]any{"relationType": r.Type, "node": map[string]any{"id": r.ID, "type": typ, "format": "TV"}})
	}
	var en any
	if english != "" {
		en = english
	}
	return map[string]any{
		"id": id, "idMal": id + 1000000, "type": "ANIME",
		"title":    map[string]any{"romaji": romaji, "english": en, "native": "ネイティブ" + strconv.Itoa(id)},
		"synonyms": []string{}, "format": "TV", "status": status, "episodes": 12, "duration": 24,
		"startDate": map[string]any{"year": start[0], "month": start[1], "day": start[2]},
		"endDate":   map[string]any{"year": nil, "month": nil, "day": nil},
		"season":    "FALL", "seasonYear": start[0],
		"description": "The story of <i>" + romaji + "</i>.<br><br>Second paragraph &amp; more.<br>(Source: Fake)",
		"coverImage":  map[string]any{"extraLarge": nil, "large": nil, "color": "#e4a15d"},
		"bannerImage": nil, "genres": []string{"Action", "Adventure"}, "averageScore": 79, "meanScore": 80,
		"studios":   map[string]any{"nodes": []any{map[string]any{"name": "Fake Studio"}}},
		"relations": map[string]any{"edges": edges}, "nextAiringEpisode": nil,
	}
}

// AniListNextAiring sets the next episode to air of a media object built by
// AniListMedia, as AniList's nextAiringEpisode field returns it.
func AniListNextAiring(media map[string]any, episode int, at time.Time) map[string]any {
	media["nextAiringEpisode"] = map[string]any{"episode": episode, "airingAt": at.Unix(), "timeUntilAiring": 0}
	return media
}

// AniList is a fake of AniList's GraphQL endpoint for the one query Kura
// sends: Page.media by id_in. It was written from AniList's published
// schema; it is not AniList.
type AniList struct {
	*httptest.Server
	mu sync.Mutex
	// Media holds the records by ID. An ID that is absent is not returned,
	// as AniList does for an ID it does not know.
	Media map[int]map[string]any
	// Batches records the IDs of each request.
	Batches [][]int
	// Searches records the text of each search request. A search matches
	// a record whose romaji or English title or synonym contains the text,
	// ignoring case; a title equal to the text comes first, then by ID.
	// AniList's own ranking (SEARCH_MATCH) is not reproduced.
	Searches []string
	// TooMany answers the next n requests with 429 and Retry-After: 1.
	TooMany int
	// Broken answers every request with 500.
	Broken bool

	// The account side. ClientID and ClientSecret are what the token
	// endpoint (path /oauth/token) accepts; Codes maps an authorization
	// code to the token it buys, once; Accounts maps a token to its user;
	// Lists holds the lists of a user ID, each a map as AniList renders a
	// MediaListGroup; ChunkSize, when above 0, splits a collection into
	// chunks of that many lists. Saved records SaveMediaListEntry calls,
	// and Authenticated counts the requests that carried a valid token.
	ClientID, ClientSecret string
	RedirectURI            string
	Codes                  map[string]string
	Accounts               map[string]AniListAccount
	Lists                  map[int][]map[string]any
	ChunkSize              int
	Saved                  [][2]int
	Authenticated          int
	TokenRequests          int
}

// AniListAccount is a user of the fake.
type AniListAccount struct {
	ID   int
	Name string
}

// AniListEntry builds a list entry of the fake for a media record made
// with AniListMedia.
func AniListEntry(media map[string]any, status string, progress int) map[string]any {
	return map[string]any{"mediaId": media["id"], "status": status, "progress": progress, "updatedAt": 1790000000,
		"media": map[string]any{"id": media["id"], "idMal": media["idMal"], "title": media["title"], "format": media["format"], "status": media["status"],
			"episodes": media["episodes"], "startDate": media["startDate"]}}
}

// AniListList builds one list of the fake.
func AniListList(name, status string, custom bool, entries ...map[string]any) map[string]any {
	return map[string]any{"name": name, "isCustomList": custom, "status": status, "entries": entries}
}

func (f *AniList) token(w http.ResponseWriter, r *http.Request) {
	f.TokenRequests++
	var req map[string]string
	_ = json.NewDecoder(r.Body).Decode(&req)
	w.Header().Set("Content-Type", "application/json")
	token, ok := f.Codes[req["code"]]
	if req["grant_type"] != "authorization_code" || req["client_id"] != f.ClientID || req["client_secret"] != f.ClientSecret || req["redirect_uri"] != f.RedirectURI || !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"invalid_request","message":"The request is missing a required parameter.","hint":"Check the code"}`)
		return
	}
	delete(f.Codes, req["code"])
	_ = json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "expires_in": 31536000, "access_token": token, "refresh_token": "unused"})
}

// account answers the queries that need a token. It reports false when
// the query is not one of them.
func (f *AniList) account(w http.ResponseWriter, r *http.Request, query string, vars map[string]any) bool {
	var kind string
	for _, k := range []string{"Viewer", "MediaListCollection", "SaveMediaListEntry"} {
		if strings.Contains(query, k) {
			kind = k
		}
	}
	if kind == "" {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	acct, ok := f.Accounts[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"errors":[{"message":"Invalid token","status":401}],"data":null}`)
		return true
	}
	f.Authenticated++
	num := func(k string) int { v, _ := vars[k].(float64); return int(v) }
	var data any
	switch kind {
	case "Viewer":
		data = map[string]any{"Viewer": map[string]any{"id": acct.ID, "name": acct.Name}}
	case "MediaListCollection":
		lists := f.Lists[num("userId")]
		chunk, more := max(num("chunk"), 1), false
		if f.ChunkSize > 0 {
			from := min((chunk-1)*f.ChunkSize, len(lists))
			to := min(from+f.ChunkSize, len(lists))
			more, lists = to < len(lists), lists[from:to]
		} else if chunk > 1 {
			lists = nil
		}
		if lists == nil {
			lists = []map[string]any{}
		}
		data = map[string]any{"MediaListCollection": map[string]any{"hasNextChunk": more, "lists": lists}}
	case "SaveMediaListEntry":
		f.Saved = append(f.Saved, [2]int{num("mediaId"), num("progress")})
		data = map[string]any{"SaveMediaListEntry": map[string]any{"id": 1, "progress": num("progress")}}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	return true
}

// NewAniList starts the fake.
func NewAniList() *AniList {
	f := &AniList{Media: map[int]map[string]any{}, Codes: map[string]string{}, Accounts: map[string]AniListAccount{}, Lists: map[int][]map[string]any{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// Requests is the number of requests answered with 200.
func (f *AniList) Requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.Batches)
}

func (f *AniList) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "POST application/json only", http.StatusBadRequest)
		return
	}
	if f.Broken {
		http.Error(w, "broken", http.StatusInternalServerError)
		return
	}
	if r.URL.Path == "/oauth/token" {
		f.token(w, r)
		return
	}
	if f.TooMany > 0 {
		f.TooMany--
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"errors":[{"message":"Too Many Requests.","status":429}],"data":null}`)
		return
	}
	raw, _ := io.ReadAll(r.Body) //kura:allow-content-io reads an HTTP request body in a test fake, never a file
	var generic struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(raw, &generic); err == nil && f.account(w, r, generic.Query, generic.Variables) {
		return
	}
	if text, ok := generic.Variables["search"].(string); ok {
		f.search(w, text, generic.Variables["perPage"])
		return
	}
	var req struct {
		Query     string `json:"query"`
		Variables struct {
			IDs  []int `json:"ids"`
			Page int   `json:"page"`
		} `json:"variables"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.Query == "" {
		http.Error(w, `{"errors":[{"message":"bad request"}]}`, http.StatusBadRequest)
		return
	}
	if len(req.Variables.IDs) > 50 {
		http.Error(w, `{"errors":[{"message":"perPage is at most 50"}]}`, http.StatusBadRequest)
		return
	}
	f.Batches = append(f.Batches, append([]int(nil), req.Variables.IDs...))
	ids := append([]int(nil), req.Variables.IDs...)
	sort.Ints(ids)
	media := []any{}
	for _, id := range ids {
		if m, ok := f.Media[id]; ok {
			media = append(media, m)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"Page": map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "media": media}}})
}

func (f *AniList) search(w http.ResponseWriter, text string, perPage any) {
	f.Searches = append(f.Searches, text)
	limit := 50
	if n, ok := perPage.(float64); ok && n > 0 && n < 50 {
		limit = int(n)
	}
	needle := strings.ToLower(text)
	type hit struct {
		id    int
		exact bool
	}
	var hits []hit
	for id, m := range f.Media {
		var names []string
		if t, ok := m["title"].(map[string]any); ok {
			for _, k := range []string{"romaji", "english"} {
				if v, ok := t[k].(string); ok {
					names = append(names, v)
				}
			}
		}
		if syn, ok := m["synonyms"].([]string); ok {
			names = append(names, syn...)
		}
		h := hit{id: id}
		found := false
		for _, n := range names {
			n = strings.ToLower(n)
			if strings.Contains(n, needle) {
				found = true
				h.exact = h.exact || n == needle
			}
		}
		if found {
			hits = append(hits, h)
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].exact != hits[j].exact {
			return hits[i].exact
		}
		return hits[i].id < hits[j].id
	})
	media := []any{}
	for i, h := range hits {
		if i >= limit {
			break
		}
		media = append(media, f.Media[h.id])
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"Page": map[string]any{"media": media}}})
}

// AniZipEpisode is one episode of a fake ani.zip reply.
type AniZipEpisode struct {
	Label   string // "1", "S1"
	Title   string
	AirDate string
	// AirTime is the airDateUtc field, RFC 3339; "" leaves it out.
	AirTime  string
	Overview string
	Image    string
	EID      int
}

// AniZipReply builds a reply shaped like ani.zip's /mappings answer, as it
// was seen by hand; the service documents nothing.
func AniZipReply(aid, anilistID int, title string, images map[string]string, eps ...AniZipEpisode) string {
	episodes := map[string]any{}
	for _, e := range eps {
		episodes[e.Label] = map[string]any{
			"episode": e.Label, "anidbEid": e.EID, "title": map[string]any{"en": e.Title, "x-jat": "Romaji " + e.Label, "ja": nil},
			"airDate": e.AirDate, "airdate": e.AirDate, "runtime": 24, "length": 25, "overview": e.Overview, "image": e.Image, "rating": "7.5",
		}
		if e.AirTime != "" {
			episodes[e.Label].(map[string]any)["airDateUtc"] = e.AirTime
		}
	}
	imgs := []any{}
	for _, kind := range []string{"Banner", "Poster", "Fanart", "Clearlogo"} {
		if u := images[kind]; u != "" {
			imgs = append(imgs, map[string]any{"coverType": kind, "url": u})
		}
	}
	var al any
	if anilistID > 0 {
		al = anilistID
	}
	b, _ := json.Marshal(map[string]any{
		"titles": map[string]any{"en": title, "x-jat": title + " (romaji)", "ja": nil}, "episodes": episodes, "episodeCount": len(eps), "specialCount": 0,
		"images": imgs, "mappings": map[string]any{"anidb_id": aid, "anilist_id": al, "type": "TV", "thetvdb_id": 1},
	})
	return string(b)
}

// AniZip is a fake of ani.zip's /mappings?anidb_id=N.
type AniZip struct {
	*httptest.Server
	mu sync.Mutex
	// Replies holds the body per AniDB ID; an absent ID is answered 404.
	Replies map[int]string
	// Hits counts the requests per AniDB ID.
	Hits   map[int]int
	Broken bool
}

// NewAniZip starts the fake.
func NewAniZip() *AniZip {
	f := &AniZip{Replies: map[int]string{}, Hits: map[int]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		aid, err := strconv.Atoi(r.URL.Query().Get("anidb_id"))
		if r.URL.Path != "/mappings" || err != nil {
			http.NotFound(w, r)
			return
		}
		f.Hits[aid]++
		if f.Broken {
			http.Error(w, "broken", http.StatusBadGateway)
			return
		}
		body, ok := f.Replies[aid]
		if !ok {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	return f
}

// Total is the number of requests the fake has seen.
func (f *AniZip) Total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, v := range f.Hits {
		n += v
	}
	return n
}

// TinyJPEG, TinyPNG and TinyWebP start with the bytes of their format; they
// are not images a viewer could show.
var (
	TinyJPEG = append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte("fake jpeg body")...)
	TinyPNG  = append([]byte("\x89PNG\r\n\x1a\n"), []byte("fake png body")...)
	TinyWebP = []byte("RIFF\x10\x00\x00\x00WEBPfake webp")
)

// ImageHost is a fake image host. It speaks HTTPS, as the downloader
// accepts nothing else; a test trusts its certificate through
// Server.Client().
type ImageHost struct {
	*httptest.Server
	mu sync.Mutex
	// Files maps a path to a body; Types overrides the content type of a
	// path (the default is taken from the body).
	Files map[string][]byte
	Types map[string]string
	Hits  map[string]int
}

// NewImageHost starts the fake.
func NewImageHost() *ImageHost {
	f := &ImageHost{Files: map[string][]byte{}, Types: map[string]string{}, Hits: map[string]int{}}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.Hits[r.URL.Path]++
		body, ok := f.Files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		ct := f.Types[r.URL.Path]
		if ct == "" {
			ct = http.DetectContentType(body)
		}
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(body)
	}))
	return f
}

// Total is the number of requests the fake has seen.
func (f *ImageHost) Total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, v := range f.Hits {
		n += v
	}
	return n
}

// Put stores a file and returns its URL.
func (f *ImageHost) Put(path string, body []byte) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Files[path] = body
	return fmt.Sprintf("%s%s", f.URL, path)
}

// AniZipFileSample is a reply of ani.zip's file-record API
// (GET /file/ed2k/{ED2K}, GET /file/{file ID}). Its shape is that of a real
// reply to a request by file ID, read by hand on 2026-12-01: the same
// fields in the same order with the same types, the nulls and the empty
// "relations" included. Every value is synthetic,
// because the repository holds no real AniDB data. Nothing documents the
// API; a fake built from one reply proves little about the service.
const AniZipFileSample = `{"id":9900003,"animeId":800001,"episodeId":8100003,"fileSize":734003200,"md5":"0123456789ABCDEF0123456789ABCDEF","crc32":"ABCD1234","ed2k":"000000000000000000000000000A0003","extension":"mkv","releasedAt":1587686400,"qualityType":"UNKNOWN","sourceType":"UNKNOWN","notes":"","createdAt":1588351745,"updatedAt":1588368487,"userCount":2,"sha1":"0123456789ABCDEF0123456789ABCDEF01234567","length":0,"type":"VIDEO","avdumpVerified":true,"group":{"id":7001,"name":"Fake Subs & Friends","tag":"FakeSubs","website":"","email":"","ircServer":"","ircChannel":"","description":"","createdAt":1445241038,"updatedAt":1544823653,"rating":8.98,"votes":1},"relations":[],"version":1,"crcMatches":null,"hasChapters":false,"isCensored":null}`

// AniZipFileRelation is one entry of a fake reply's "relations": a further
// episode the file covers. The field names are the ones the Shoko plugin
// that uses the API reads; no real reply with a relation was seen.
type AniZipFileRelation struct {
	AnimeID, EpisodeID int
	Start, End         float64
}

// AniZipFileReply builds a reply from AniZipFileSample with the given file
// ID, anime ID, episode ID, size and ED2K.
func AniZipFileReply(fid, aid, eid int, size int64, ed2k string, relations ...AniZipFileRelation) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(AniZipFileSample), &m); err != nil {
		panic(err)
	}
	m["id"], m["animeId"], m["episodeId"], m["fileSize"], m["ed2k"] = fid, aid, eid, size, strings.ToUpper(ed2k)
	rels := []any{}
	for _, r := range relations {
		rels = append(rels, map[string]any{"fileId": fid, "animeId": r.AnimeID, "episodeId": r.EpisodeID, "startPercentage": r.Start, "endPercentage": r.End})
	}
	m["relations"] = rels
	b, _ := json.Marshal(m)
	return string(b)
}

// AniZipFiles is a fake of ani.zip's file-record API. A hash or a file ID
// it holds no record for is answered 404, as the service does.
type AniZipFiles struct {
	*httptest.Server
	mu sync.Mutex
	// Records holds the reply body per upper-case ED2K.
	Records map[string]string
	// Hits counts the requests per upper-case ED2K (or per file ID path).
	Hits map[string]int
	// UserAgents and Accepts record the headers of every request.
	UserAgents, Accepts []string
	// Status, when not 0, is the status every request is answered with;
	// RetryAfter is then sent as the Retry-After header when not "".
	Status     int
	RetryAfter string
}

// NewAniZipFiles starts the fake.
func NewAniZipFiles() *AniZipFiles {
	f := &AniZipFiles{Records: map[string]string{}, Hits: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.UserAgents, f.Accepts = append(f.UserAgents, r.UserAgent()), append(f.Accepts, r.Header.Get("Accept"))
		var body string
		var ok bool
		switch {
		case strings.HasPrefix(r.URL.Path, "/file/ed2k/"):
			key := strings.ToUpper(strings.TrimPrefix(r.URL.Path, "/file/ed2k/"))
			f.Hits[key]++
			body, ok = f.Records[key]
		case strings.HasPrefix(r.URL.Path, "/file/"):
			id := strings.TrimPrefix(r.URL.Path, "/file/")
			f.Hits[id]++
			for _, b := range f.Records {
				var rec struct {
					ID int `json:"id"`
				}
				if json.Unmarshal([]byte(b), &rec) == nil && strconv.Itoa(rec.ID) == id {
					body, ok = b, true
				}
			}
		}
		if f.Status != 0 {
			if f.RetryAfter != "" {
				w.Header().Set("Retry-After", f.RetryAfter)
			}
			http.Error(w, "unavailable", f.Status)
			return
		}
		if !ok {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=900")
		_, _ = io.WriteString(w, body)
	}))
	return f
}

// Add stores a record under its ED2K.
func (f *AniZipFiles) Add(ed2k, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Records[strings.ToUpper(ed2k)] = body
}

// Set changes the status every request is answered with (0: normal).
func (f *AniZipFiles) Set(status int, retryAfter string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Status, f.RetryAfter = status, retryAfter
}

// Total is the number of requests the fake has seen.
func (f *AniZipFiles) Total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, v := range f.Hits {
		n += v
	}
	return n
}

// LastUserAgent returns the User-Agent of the last request.
func (f *AniZipFiles) LastUserAgent() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.UserAgents) == 0 {
		return ""
	}
	return f.UserAgents[len(f.UserAgents)-1]
}
