package testfakes

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
)

// TMDBKey and TMDBToken are the credentials the TMDB fake accepts: a v3
// API key as the api_key parameter, or a read access token (shaped like a
// JWT) as a bearer token. Both are made up.
const (
	TMDBKey   = "0123456789abcdef0123456789abcdef"
	TMDBToken = "eyJmYWtlIjoidG1kYiJ9.eyJzdWIiOiJrdXJhLXRlc3QifQ.ZmFrZQ"
)

// TMDBSeason is one season of a fake series record.
type TMDBSeason struct {
	Number int
	Name   string
	Poster string // TMDB's path, "/abc.jpg"; "" for none
}

// TMDBSeriesRecord builds a series record shaped like the reply of TMDB's
// GET /3/tv/{series_id}, as its API reference documents it. Only the
// fields Kura reads and a few neighbours are filled.
func TMDBSeriesRecord(id int, name, poster string, seasons ...TMDBSeason) string {
	ss := []any{}
	for _, s := range seasons {
		var p any
		if s.Poster != "" {
			p = s.Poster
		}
		ss = append(ss, map[string]any{"air_date": "2020-01-05", "episode_count": 12, "id": id*100 + s.Number, "name": s.Name,
			"overview": "", "poster_path": p, "season_number": s.Number, "vote_average": 0})
	}
	var p any
	if poster != "" {
		p = poster
	}
	b, _ := json.Marshal(map[string]any{"id": id, "name": name, "original_name": name, "poster_path": p, "backdrop_path": nil,
		"first_air_date": "2020-01-05", "number_of_seasons": len(seasons), "seasons": ss})
	return string(b)
}

// TMDB is a fake of TMDB's API v3 for the one request Kura sends,
// GET /3/tv/{series_id}. It was written from TMDB's published API
// reference; it is not TMDB.
type TMDB struct {
	*httptest.Server
	mu sync.Mutex
	// Series holds the records by ID; an absent ID is answered with 404.
	Series map[int]string
	Hits   map[int]int
	// Auth records how each request authenticated: "bearer", "api_key"
	// or "none".
	Auth []string
	// Broken answers every request with 503.
	Broken bool
}

// NewTMDB starts the fake.
func NewTMDB() *TMDB {
	f := &TMDB{Series: map[int]string{}, Hits: map[int]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json;charset=utf-8")
		auth := "none"
		switch {
		case r.Header.Get("Authorization") == "Bearer "+TMDBToken:
			auth = "bearer"
		case r.URL.Query().Get("api_key") == TMDBKey:
			auth = "api_key"
		}
		f.Auth = append(f.Auth, auth)
		if auth == "none" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"success":false,"status_code":7,"status_message":"Invalid API key: You must be granted a valid key."}`)
			return
		}
		id, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/3/tv/"))
		if !strings.HasPrefix(r.URL.Path, "/3/tv/") || err != nil {
			http.NotFound(w, r)
			return
		}
		f.Hits[id]++
		if f.Broken {
			http.Error(w, `{"status_code":11}`, http.StatusServiceUnavailable)
			return
		}
		body, ok := f.Series[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"success":false,"status_code":34,"status_message":"The resource you requested could not be found."}`)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	return f
}

// Total is the number of series requests the fake has seen.
func (f *TMDB) Total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, v := range f.Hits {
		n += v
	}
	return n
}
