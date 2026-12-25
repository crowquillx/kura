package mediaserver

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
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
