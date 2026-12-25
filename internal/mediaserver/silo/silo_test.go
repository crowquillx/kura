package silo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/mediaserver"
)

const key = "sa_synthetic_key"

type recorded struct {
	Method, Path, Auth, ContentType, UserAgent, Raw string
}

type server struct {
	mu       sync.Mutex
	requests []recorded
	answers  []int // status codes to give, in order; then 202
	ts       *httptest.Server
}

func newServer(t *testing.T, answers ...int) *server {
	s := &server{answers: answers}
	s.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, recorded{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), r.Header.Get("User-Agent"), string(raw)})
		status := http.StatusAccepted
		if len(s.answers) > 0 {
			status, s.answers = s.answers[0], s.answers[1:]
		}
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case status == http.StatusFound:
			http.Redirect(w, r, "http://169.254.169.254/", http.StatusFound)
		case status >= 400:
			w.WriteHeader(status)
			fmt.Fprint(w, `{"type":"https://silo.invalid/problems/x","title":"Problem","detail":"synthetic failure"}`)
		case r.URL.Path == capabilitiesPath:
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{"state":"available"}`)
		default:
			w.WriteHeader(status)
			fmt.Fprint(w, `{"status":"accepted","mode":"subtree","library_id":"4"}`)
		}
	}))
	t.Cleanup(s.ts.Close)
	return s
}

func (s *server) client(attempts *[]mediaserver.Attempt) *Client {
	c := New(mediaserver.Config{BaseURL: s.ts.URL + "/", APIKey: key, LibraryID: "4"}, true)
	c.Backoff, c.MaxBackoff = 5*time.Millisecond, 20*time.Millisecond
	var mu sync.Mutex
	c.OnAttempt = func(a mediaserver.Attempt) {
		mu.Lock()
		*attempts = append(*attempts, a)
		mu.Unlock()
	}
	return c
}

// TestScanRequestShape pins the request to what Silo's source defines:
// POST /api/v2/scan, Authorization: Bearer <key>, a JSON body with "path"
// and the library ID as a decimal string in "library_id".
func TestScanRequestShape(t *testing.T) {
	s := newServer(t)
	var attempts []mediaserver.Attempt
	res, err := s.client(&attempts).ScanDir(context.Background(), "/media/anime/Show [anidb-1]")
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != "subtree" || res.LibraryID != "4" || res.Attempts != 1 {
		t.Errorf("result: %+v", res)
	}
	if len(s.requests) != 1 {
		t.Fatalf("%d requests", len(s.requests))
	}
	r := s.requests[0]
	if r.Method != "POST" || r.Path != "/api/v2/scan" || r.Auth != "Bearer "+key || r.ContentType != "application/json" || !strings.Contains(r.UserAgent, "Kura") {
		t.Errorf("request: %+v", r)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(r.Raw), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 2 || body["path"] != "/media/anime/Show [anidb-1]" || body["library_id"] != "4" {
		t.Errorf("body: %s", r.Raw)
	}
	if len(attempts) != 1 || !attempts[0].OK || attempts[0].Status != 202 || attempts[0].Path != "/media/anime/Show [anidb-1]" {
		t.Errorf("attempts: %+v", attempts)
	}

	// Without a library ID only the path is sent.
	c := s.client(&attempts)
	c.LibraryID = ""
	if _, err := c.ScanDir(context.Background(), "/x"); err != nil {
		t.Fatal(err)
	}
	if got := s.requests[1].Raw; got != `{"path":"/x"}` {
		t.Errorf("body without a library: %s", got)
	}
}

func TestRetryAndPermanentFailures(t *testing.T) {
	// Two server errors, then accepted.
	s := newServer(t, 503, 500)
	var attempts []mediaserver.Attempt
	res, err := s.client(&attempts).ScanDir(context.Background(), "/x")
	if err != nil || res.Attempts != 3 || len(s.requests) != 3 {
		t.Fatalf("retry: %+v %v, %d requests", res, err, len(s.requests))
	}
	if len(attempts) != 3 || attempts[0].OK || attempts[0].Status != 503 || !attempts[2].OK || attempts[1].Number != 2 {
		t.Errorf("attempts: %+v", attempts)
	}

	// Three server errors: the error is returned and is not permanent.
	s = newServer(t, 503, 503, 503)
	attempts = nil
	_, err = s.client(&attempts).ScanDir(context.Background(), "/x")
	var perm *mediaserver.PermanentError
	if err == nil || errors.As(err, &perm) || len(s.requests) != 3 {
		t.Fatalf("exhausted retries: %v, %d requests", err, len(s.requests))
	}
	if strings.Contains(err.Error(), key) {
		t.Error("the error text contains the API key")
	}

	// A client error is permanent and is not retried.
	for _, status := range []int{400, 401, 403, 404, 409, 422} {
		s = newServer(t, status)
		_, err = s.client(&attempts).ScanDir(context.Background(), "/x")
		if !errors.As(err, &perm) || len(s.requests) != 1 || !strings.Contains(err.Error(), "synthetic failure") {
			t.Errorf("HTTP %d: %v, %d requests", status, err, len(s.requests))
		}
	}
	// 429 is retried.
	s = newServer(t, 429)
	if _, err = s.client(&attempts).ScanDir(context.Background(), "/x"); err != nil || len(s.requests) != 2 {
		t.Errorf("HTTP 429: %v, %d requests", err, len(s.requests))
	}
	// A redirect is not followed (it would carry the key elsewhere) and is
	// a permanent failure.
	s = newServer(t, 302)
	if _, err = s.client(&attempts).ScanDir(context.Background(), "/x"); !errors.As(err, &perm) || len(s.requests) != 1 {
		t.Errorf("redirect: %v, %d requests", err, len(s.requests))
	}

	// An unreachable server is a transient failure, tried three times.
	dead := newServer(t)
	c := dead.client(&attempts)
	dead.ts.Close()
	attempts = nil
	if _, err = c.ScanDir(context.Background(), "/x"); err == nil || errors.As(err, &perm) || len(attempts) != 3 || attempts[0].Status != 0 {
		t.Errorf("unreachable: %v, attempts %+v", err, attempts)
	}

	// The outbound guard refuses a link-local base URL before anything is sent.
	blocked := New(mediaserver.Config{BaseURL: "http://169.254.169.254", APIKey: key}, true)
	if _, err = blocked.ScanDir(context.Background(), "/x"); !errors.As(err, &perm) || !errors.Is(err, mediaserver.ErrBlockedAddress) {
		t.Errorf("link-local base URL: %v", err)
	}
	// And a scheme other than http or https never reaches the transport.
	bad := New(mediaserver.Config{BaseURL: "gopher://silo", APIKey: key}, true)
	if _, err = bad.ScanDir(context.Background(), "/x"); !errors.As(err, &perm) {
		t.Errorf("gopher base URL: %v", err)
	}

	// Cancellation stops the retries.
	s = newServer(t, 503, 503, 503)
	c = s.client(&attempts)
	c.Backoff = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err = c.ScanDir(ctx, "/x"); !errors.Is(err, context.DeadlineExceeded) || len(s.requests) != 1 {
		t.Errorf("cancelled: %v, %d requests", err, len(s.requests))
	}
}

func TestCheck(t *testing.T) {
	s := newServer(t)
	var attempts []mediaserver.Attempt
	res, err := s.client(&attempts).Check(context.Background())
	if err != nil || !res.OK || res.State != "available" || res.Status != 200 {
		t.Fatalf("check: %+v %v", res, err)
	}
	if r := s.requests[0]; r.Method != "GET" || r.Path != "/api/v2/scan/capabilities" || r.Auth != "Bearer "+key {
		t.Errorf("request: %+v", r)
	}
	// A rejected key is a failed test, reported without the key, tried once.
	s = newServer(t, 401)
	res, err = s.client(&attempts).Check(context.Background())
	if err != nil || res.OK || res.Status != 401 || strings.Contains(res.Detail, key) || len(s.requests) != 1 {
		t.Fatalf("check with a bad key: %+v %v", res, err)
	}
	// Another web server that answers every path with 200 is not Silo.
	for _, body := range []string{"<!doctype html><title>App</title>", "", "[]", "{}"} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
		res, err = (&Client{BaseURL: ts.URL, APIKey: key, HTTP: ts.Client()}).Check(context.Background())
		ts.Close()
		if err != nil || res.OK || res.Status != 200 || res.Detail == "" {
			t.Errorf("check answered with %q: %+v %v", body, res, err)
		}
	}
}
