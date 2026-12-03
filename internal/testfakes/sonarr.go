package testfakes

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
)

// SonarrProfileJSON and SonarrFormatsJSON are replies of a real Sonarr v4:
// GET /api/v3/qualityprofile (one profile, "Anime Remux") and an excerpt of
// GET /api/v3/customformat (32 of its 55 formats, with the select options
// of the fields cut away). The formats are the public TRaSH Guides and
// Dumpstarr anime formats; nothing in the files names the instance.
var (
	//go:embed testdata/sonarr/qualityprofile.json
	SonarrProfileJSON []byte
	//go:embed testdata/sonarr/customformat.json
	SonarrFormatsJSON []byte
)

// Sonarr is a fake of the Sonarr endpoints Kura reads. Written from the two
// replies above and from Sonarr's API as its own interface calls it:
// X-Api-Key, 401 without it. Its series and tags (SonarrSeries) are
// synthetic: invented titles on the synthetic dataset's TVDB IDs.
type Sonarr struct {
	Server *httptest.Server
	APIKey string

	mu       sync.Mutex
	profiles []map[string]any
	formats  []map[string]any
	series   []map[string]any
	tags     []map[string]any
	status   int
	calls    map[string]int
}

// NewSonarr starts the fake with the embedded profile and formats.
func NewSonarr(apiKey string) *Sonarr {
	s := &Sonarr{APIKey: apiKey, calls: map[string]int{}}
	if err := json.Unmarshal(SonarrProfileJSON, &s.profiles); err != nil {
		panic(err)
	}
	if err := json.Unmarshal(SonarrFormatsJSON, &s.formats); err != nil {
		panic(err)
	}
	s.series, s.tags = SonarrSeries()
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// SonarrSeries returns the fake's synthetic series and tags, in the shape
// of GET /api/v3/series and /api/v3/tag of Sonarr v4 (the fields an import
// reads, and a few it must ignore):
//
//   - 11 "Kura no Shiro", TVDB 990001, anime, monitored, seasons 1 and 2
//     monitored (AniDB 800001 and 800002), tag "anime";
//   - 12 "Nagai Tabi", TVDB 990002, anime, unmonitored;
//   - 13 "Unknown Show", TVDB 990099, anime, monitored: no dataset knows it;
//   - 14 "Office Drama", TVDB 990100, standard, monitored: not an anime.
func SonarrSeries() (series, tags []map[string]any) {
	season := func(n int, on bool) map[string]any {
		return map[string]any{"seasonNumber": n, "monitored": on, "statistics": map[string]any{"episodeFileCount": 0}}
	}
	series = []map[string]any{
		{"id": 11, "title": "Kura no Shiro", "tvdbId": 990001, "year": 2019, "seriesType": "anime", "monitored": true, "qualityProfileId": 7,
			"tags": []int{1}, "path": "/tv/Kura no Shiro", "seasons": []any{season(0, false), season(1, true), season(2, true)}},
		{"id": 12, "title": "Nagai Tabi", "tvdbId": 990002, "year": 2019, "seriesType": "anime", "monitored": false, "qualityProfileId": 7,
			"tags": []int{}, "path": "/tv/Nagai Tabi", "seasons": []any{season(1, false), season(2, false)}},
		{"id": 13, "title": "Unknown Show", "tvdbId": 990099, "year": 2020, "seriesType": "anime", "monitored": true, "qualityProfileId": 7,
			"tags": []int{1}, "path": "/tv/Unknown Show", "seasons": []any{season(1, true)}},
		{"id": 14, "title": "Office Drama", "tvdbId": 990100, "year": 2021, "seriesType": "standard", "monitored": true, "qualityProfileId": 7,
			"tags": []int{}, "path": "/tv/Office Drama", "seasons": []any{season(1, true)}},
	}
	tags = []map[string]any{{"id": 1, "label": "anime"}, {"id": 2, "label": "kids"}}
	return series, tags
}

// SetSeries replaces the fake's series.
func (s *Sonarr) SetSeries(series []map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.series = series
}

// Close stops the fake.
func (s *Sonarr) Close() { s.Server.Close() }

// Calls returns how often a path was asked.
func (s *Sonarr) Calls(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[path]
}

// Fail makes every request answer with this status; 0 ends it.
func (s *Sonarr) Fail(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

// SetScore changes the score the first profile gives a format.
func (s *Sonarr) SetScore(format string, score int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items, _ := s.profiles[0]["formatItems"].([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && m["name"] == format {
			m["score"] = score
		}
	}
}

// SetProfile changes a field of the first profile, such as minFormatScore.
func (s *Sonarr) SetProfile(field string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.profiles[0][field] = value
}

// AddFormat adds a custom format with one release-title pattern and gives
// it a score in the first profile.
func (s *Sonarr) AddFormat(id int, name, pattern string, score int) {
	s.AddFormatSpec(id, name, "ReleaseTitleSpecification", pattern, score)
}

// AddFormatSpec is AddFormat with the implementation of the specification.
func (s *Sonarr) AddFormatSpec(id int, name, implementation string, value any, score int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.formats = append(s.formats, map[string]any{"id": id, "name": name, "specifications": []any{
		map[string]any{"name": name, "implementation": implementation, "negate": false, "required": true,
			"fields": []any{map[string]any{"name": "value", "value": value}}}}})
	items, _ := s.profiles[0]["formatItems"].([]any)
	s.profiles[0]["formatItems"] = append(items, map[string]any{"format": id, "name": name, "score": score})
}

// RemoveFormat deletes a custom format.
func (s *Sonarr) RemoveFormat(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.formats[:0]
	for _, f := range s.formats {
		if f["name"] != name {
			kept = append(kept, f)
		}
	}
	s.formats = kept
}

func (s *Sonarr) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[r.URL.Path]++
	if r.Method != http.MethodGet {
		http.Error(w, "the fake is read-only", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("X-Api-Key") != s.APIKey || r.URL.Query().Get("apikey") != "" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
		return
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	var body any
	switch r.URL.Path {
	case "/api/v3/system/status":
		body = map[string]any{"appName": "Sonarr", "version": "4.0.15.2941"}
	case "/api/v3/qualityprofile":
		body = s.profiles
	case "/api/v3/customformat":
		body = s.formats
	case "/api/v3/series":
		body = s.series
	case "/api/v3/tag":
		body = s.tags
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}
