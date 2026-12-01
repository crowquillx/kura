package mediaserver

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".", "silo") }

func TestConfig(t *testing.T) {
	ok := Config{Enabled: true, Kind: "silo", BaseURL: "http://silo.internal:8090", APIKey: "k", LibraryID: "3",
		PathMap: []PathMapping{{From: "/srv/kura/library", To: "/media/anime"}, {From: "/srv/kura/library/special", To: "/media/special"}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"kind":            func(c *Config) { c.Kind = "plex" },
		"scheme":          func(c *Config) { c.BaseURL = "file:///etc/passwd" },
		"no host":         func(c *Config) { c.BaseURL = "http://" },
		"credentials":     func(c *Config) { c.BaseURL = "http://user:pass@silo.internal" },
		"query":           func(c *Config) { c.BaseURL = "http://silo.internal/?a=b" },
		"no key":          func(c *Config) { c.APIKey = "" },
		"library id":      func(c *Config) { c.LibraryID = "abc" },
		"library id zero": func(c *Config) { c.LibraryID = "007" },
		"relative map":    func(c *Config) { c.PathMap = []PathMapping{{From: "srv", To: "/x"}} },
		"root map":        func(c *Config) { c.PathMap = []PathMapping{{From: "/", To: "/x"}} },
		"unclean map":     func(c *Config) { c.PathMap = []PathMapping{{From: "/a/../b", To: "/x"}} },
	} {
		c := ok
		change(&c)
		if c.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A disabled configuration with nothing in it is valid.
	if err := (Config{Kind: "silo"}).Validate(); err != nil {
		t.Error(err)
	}
	for in, want := range map[string]string{
		"/srv/kura/library":             "/media/anime",
		"/srv/kura/library/Show":        "/media/anime/Show",
		"/srv/kura/library/special/One": "/media/special/One", // the longest prefix wins
		"/srv/kura/library2/Show":       "/srv/kura/library2/Show",
		"/elsewhere":                    "/elsewhere",
	} {
		if got := ok.MapPath(in); got != want {
			t.Errorf("MapPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAddressAllowed(t *testing.T) {
	for _, c := range []struct {
		ip                     string
		withPrivate, noPrivate bool
	}{
		{"169.254.169.254", false, false}, // cloud metadata
		{"169.254.0.1", false, false},
		{"fe80::1", false, false},
		{"::ffff:169.254.169.254", false, false}, // the same address, IPv4-mapped
		{"127.0.0.1", true, false},
		{"::1", true, false},
		{"10.1.2.3", true, false},
		{"192.168.1.10", true, false},
		{"172.16.0.1", true, false},
		{"100.100.1.1", true, false}, // carrier-grade NAT range
		{"fd00::1", true, false},
		{"0.0.0.0", true, false},
		{"93.184.216.34", true, true},
		{"2606:2800:220:1::1", true, true},
	} {
		ip := net.ParseIP(c.ip)
		if got := AddressAllowed(ip, true); got != c.withPrivate {
			t.Errorf("%s with allow_private: %v", c.ip, got)
		}
		if got := AddressAllowed(ip, false); got != c.noPrivate {
			t.Errorf("%s without allow_private: %v", c.ip, got)
		}
	}
}

func TestHTTPClientGuard(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	// Private allowed: the loopback test server is reachable.
	res, err := NewHTTPClient(true, 5*time.Second).Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	// A redirect is returned, not followed.
	res, err = NewHTTPClient(true, 5*time.Second).Get(ts.URL + "/redirect")
	if err != nil || res.StatusCode != http.StatusFound {
		t.Fatalf("redirect: %v %v", res, err)
	}
	res.Body.Close()
	// Private refused: the same server is not.
	if _, err := NewHTTPClient(false, 5*time.Second).Get(ts.URL); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("loopback with allow_private off: %v", err)
	}
	// A name is judged by the address it resolves to.
	_, port, _ := net.SplitHostPort(ts.Listener.Addr().String())
	if _, err := NewHTTPClient(false, 5*time.Second).Get("http://localhost:" + port); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("localhost with allow_private off: %v", err)
	}
	// Link-local is refused whatever the setting. Nothing is sent: the
	// guard runs before the connection is made.
	for _, allowPrivate := range []bool{true, false} {
		for _, url := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fe80::1]/"} {
			if _, err := NewHTTPClient(allowPrivate, 2*time.Second).Get(url); !errors.Is(err, ErrBlockedAddress) {
				t.Errorf("%s with allow_private=%v: %v", url, allowPrivate, err)
			}
		}
	}
}

func TestMinimal(t *testing.T) {
	set := map[string]struct{}{"/lib/A/Season 01": {}, "/lib/A": {}, "/lib/B/Season 02": {}, "/lib/AB": {}, "/lib/B/Season 01": {}}
	want := []string{"/lib/A", "/lib/AB", "/lib/B/Season 01", "/lib/B/Season 02"}
	if got := Minimal(set); !reflect.DeepEqual(got, want) {
		t.Errorf("Minimal = %v, want %v", got, want)
	}
	if got := Minimal(nil); len(got) != 0 {
		t.Errorf("Minimal(nil) = %v", got)
	}
}

type sink struct {
	mu      sync.Mutex
	batches [][]string
}

func (s *sink) flush(dirs []string) {
	s.mu.Lock()
	s.batches = append(s.batches, dirs)
	s.mu.Unlock()
}

func (s *sink) get() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.batches...)
}

func waitBatches(t *testing.T, s *sink, n int) [][]string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(s.get()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("got %d batches, want %d", len(s.get()), n)
		}
		time.Sleep(2 * time.Millisecond)
	}
	return s.get()
}

func TestCoalescer(t *testing.T) {
	// A burst becomes one batch, sent after the quiet time.
	s := &sink{}
	c := &Coalescer{Debounce: 60 * time.Millisecond, Flush: s.flush}
	start := time.Now()
	for i := 0; i < 5; i++ {
		c.Add("/lib/A/Season 01", "/lib/B")
		c.Add("/lib/A")
		time.Sleep(10 * time.Millisecond)
	}
	if n := len(s.get()); n != 0 {
		t.Fatalf("%d batches were sent during the burst", n)
	}
	got := waitBatches(t, s, 1)
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Errorf("the batch was sent %s after the first report: the debounce did not restart", elapsed)
	}
	if !reflect.DeepEqual(got[0], []string{"/lib/A", "/lib/B"}) {
		t.Errorf("batch = %v", got[0])
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(s.get()); n != 1 {
		t.Fatalf("%d batches after one burst", n)
	}

	// A full batch goes at once.
	s = &sink{}
	c = &Coalescer{Debounce: time.Hour, MaxBatch: 3, Flush: s.flush}
	c.Add("/a", "/b")
	c.Add("/c")
	if got := s.get(); len(got) != 1 || len(got[0]) != 3 {
		t.Fatalf("full batch: %v", got)
	}

	// Reports cannot be held back for ever by a steady trickle.
	s = &sink{}
	c = &Coalescer{Debounce: 40 * time.Millisecond, MaxWait: 120 * time.Millisecond, Flush: s.flush}
	stop := time.After(400 * time.Millisecond)
trickle:
	for i := 0; ; i++ {
		select {
		case <-stop:
			break trickle
		default:
			c.Add("/lib/" + string(rune('a'+i%20)))
			time.Sleep(10 * time.Millisecond)
		}
	}
	if n := len(s.get()); n < 2 {
		t.Errorf("a steady trickle produced %d batches in 400 ms with a 120 ms limit", n)
	}

	// Stop sends what is waiting and refuses later reports.
	s = &sink{}
	c = &Coalescer{Debounce: time.Hour, Flush: s.flush}
	c.Add("/x")
	c.Stop()
	c.Add("/y")
	if got := s.get(); len(got) != 1 || !reflect.DeepEqual(got[0], []string{"/x"}) {
		t.Fatalf("after Stop: %v", got)
	}
}
