package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func client(retries int) (*Client, *[]time.Duration) {
	var waits []time.Duration
	c := &Client{HTTP: NewHTTPClient(true, 5*time.Second), UserAgent: "kura-test", Retries: retries, MaxBody: 64}
	c.Sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	return c, &waits
}

func get(url string) func(ctx context.Context) (*http.Request, error) {
	return func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	}
}

func TestRetriesHonourRetryAfter(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Header.Get("User-Agent") != "kura-test" {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		switch {
		case n == 1:
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case n == 2:
			w.WriteHeader(http.StatusBadGateway)
		default:
			fmt.Fprint(w, "ok")
		}
	}))
	defer ts.Close()
	cases := []struct {
		name    string
		retries int
		status  int
		waits   []time.Duration
		err     bool
	}{
		{"two retries reach the good answer", 2, 200, []time.Duration{7 * time.Second, time.Second}, false},
		{"one retry stops at the 502", 1, 502, []time.Duration{7 * time.Second}, true},
		{"no retry returns the 429", -1, 429, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls.Store(0)
			cl, waits := client(c.retries)
			res, err := cl.Do(context.Background(), get(ts.URL))
			var se *StatusError
			if res.Status != c.status || (err != nil) != c.err || (c.err && !errors.As(err, &se)) {
				t.Fatalf("status %d err %v", res.Status, err)
			}
			if fmt.Sprint(*waits) != fmt.Sprint(c.waits) {
				t.Errorf("waits %v, want %v", *waits, c.waits)
			}
		})
	}
	// A Retry-After beyond the cap is cut to the cap.
	calls.Store(0)
	cl, waits := client(1)
	cl.BackoffCap = 2 * time.Second
	if _, err := cl.Do(context.Background(), get(ts.URL)); err == nil || (*waits)[0] != 2*time.Second {
		t.Errorf("cap: waits %v err %v", *waits, err)
	}
	// So is one too large for a Duration, or for an integer.
	for _, v := range []string{"10000000000", "100000000000000000000"} {
		huge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", v)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		cl, waits := client(1)
		_, _ = cl.Do(context.Background(), get(huge.URL))
		huge.Close()
		if fmt.Sprint(*waits) != "[30s]" {
			t.Errorf("Retry-After %s: waits %v", v, *waits)
		}
	}
}

func TestBodyCapAndOtherStatuses(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			fmt.Fprint(w, strings.Repeat("x", 65))
		case "/exact":
			fmt.Fprint(w, strings.Repeat("x", 64))
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":"torrent_not_cached"}`)
		}
	}))
	defer ts.Close()
	cl, _ := client(2)
	if _, err := cl.Do(context.Background(), get(ts.URL+"/big")); !errors.Is(err, ErrBodyTooLarge) {
		t.Errorf("a body over the cap: %v", err)
	}
	if res, err := cl.Do(context.Background(), get(ts.URL+"/exact")); err != nil || len(res.Body) != 64 {
		t.Errorf("a body at the cap: %d %v", len(res.Body), err)
	}
	// A 404 is an answer, not a failure: the caller reads it.
	res, err := cl.Do(context.Background(), get(ts.URL+"/missing"))
	if err != nil || res.Status != 404 || res.Attempts != 1 || !strings.Contains(string(res.Body), "torrent_not_cached") {
		t.Errorf("404: %+v %v", res, err)
	}
}

func TestErrorsNeverHoldTheURL(t *testing.T) {
	cl, _ := client(1)
	_, err := cl.Do(context.Background(), get("http://127.0.0.1:1/api?apikey=super-secret-key"))
	if err == nil || strings.Contains(err.Error(), "super-secret-key") || strings.Contains(err.Error(), "apikey") {
		t.Fatalf("error %v", err)
	}
	blocked := &Client{HTTP: NewHTTPClient(false, 2*time.Second), Retries: 3}
	blocked.Sleep = func(context.Context, time.Duration) error { t.Error("a blocked address was retried"); return nil }
	if _, err := blocked.Do(context.Background(), get("http://127.0.0.1:1/x?apikey=super-secret-key")); !errors.Is(err, ErrBlockedAddress) || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("blocked: %v", err)
	}
}

func TestRateLimitSpacesRequests(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ts.Close()
	now := time.Unix(1000, 0)
	var waits []time.Duration
	cl := &Client{HTTP: NewHTTPClient(true, time.Second), MinInterval: 2 * time.Second, Now: func() time.Time { return now }}
	cl.Sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); now = now.Add(d); return nil }
	for i := 0; i < 3; i++ {
		if _, err := cl.Do(context.Background(), get(ts.URL)); err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(waits) != fmt.Sprint([]time.Duration{2 * time.Second, 2 * time.Second}) {
		t.Errorf("waits %v: the first request goes at once, the next two wait", waits)
	}
}

func TestAddressRule(t *testing.T) {
	cases := []struct {
		ip                       string
		withPrivate, withoutPriv bool
	}{
		{"93.184.216.34", true, true},
		{"2606:2800:220:1::1", true, true},
		{"127.0.0.1", true, false},
		{"::1", true, false},
		{"10.1.2.3", true, false},
		{"172.16.0.1", true, false},
		{"192.168.1.10", true, false},
		{"100.64.0.1", true, false},
		{"fd00::1", true, false},
		{"0.0.0.0", true, false},
		{"169.254.0.1", false, false},
		{"169.254.169.254", false, false},        // cloud metadata
		{"::ffff:169.254.169.254", false, false}, // the same address, IPv4-mapped
		{"fe80::1", false, false},
	}
	for _, c := range cases {
		ip := net.ParseIP(c.ip)
		if AddressAllowed(ip, true) != c.withPrivate || AddressAllowed(ip, false) != c.withoutPriv {
			t.Errorf("%s: %v %v", c.ip, AddressAllowed(ip, true), AddressAllowed(ip, false))
		}
	}
	for _, bad := range []string{"ftp://x", "http://u:p@x", "http://x?a=1", "x"} {
		if CheckURL(bad) == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if JoinURL("http://x/", "/api") != "http://x/api" {
		t.Error("JoinURL")
	}
}
