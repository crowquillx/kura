package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestParsePrefixes(t *testing.T) {
	got, err := parsePrefixes(" 10.0.0.0/8, 192.168.1.7 ,fd00::/8,")
	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.168.1.7/32"), netip.MustParsePrefix("fd00::/8")}
	if err != nil || len(got) != len(want) {
		t.Fatalf("%v %v", got, err)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("prefix %d = %s, want %s", i, got[i], want[i])
		}
	}
	if _, err := parsePrefixes("proxy.example"); err == nil {
		t.Error("a host name was accepted as a trusted proxy")
	}
}

// testServer is a `kura serve` that startServe started.
type testServer struct {
	addr, dataDir string
	out, errOut   *lockedBuffer
	cancel        context.CancelFunc
	exit          chan int
}

// startServe runs `kura serve` on a free port with a new data directory and
// returns once the healthcheck subcommand, which must fail before the start,
// reports it healthy.
func startServe(t *testing.T, extraArgs ...string) testServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	if code := healthcheck([]string{"--addr", addr}, io.Discard); code != 1 {
		t.Fatalf("healthcheck against a closed port: exit %d", code)
	}

	dataDir := filepath.Join(t.TempDir(), "data")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out, errOut := &lockedBuffer{}, &lockedBuffer{}
	exit := make(chan int, 1)
	go func() {
		exit <- run(ctx, append([]string{"--data-dir", dataDir, "--log-format", "json", "serve", "--listen", addr, "--no-scheduler"}, extraArgs...), out, errOut)
	}()
	deadline := time.Now().Add(15 * time.Second)
	for healthcheck([]string{"--addr", addr}, io.Discard) != 0 {
		select {
		case code := <-exit:
			t.Fatalf("serve exited with %d: %s", code, errOut.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server did not become healthy: %s", errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	return testServer{addr, dataDir, out, errOut, cancel, exit}
}

// TestServe starts the real server on a free port, checks it through the
// healthcheck subcommand and plain HTTP, and stops it with a cancelled
// context, as SIGTERM does.
func TestServe(t *testing.T) {
	srv := startServe(t, "--allowed-host", "kura.test")
	addr, dataDir, errOut := srv.addr, srv.dataDir, srv.errOut
	// A wildcard address is checked through loopback.
	_, port, _ := net.SplitHostPort(addr)
	if code := healthcheck([]string{"--addr", "0.0.0.0:" + port}, io.Discard); code != 0 {
		t.Errorf("healthcheck with a wildcard address: exit %d", code)
	}

	// Global flags may come before the command, and no database is opened.
	absent := filepath.Join(t.TempDir(), "absent")
	if out := (cli{t, []string{"--data-dir", absent}}).run(0, "healthcheck", "--addr", addr); out != "" {
		t.Errorf("healthcheck after a global flag printed %q", out)
	}
	if _, err := os.Stat(absent); !os.IsNotExist(err) {
		t.Errorf("healthcheck created the data directory: %v", err)
	}

	get := func(path string) (int, string, http.Header) {
		res, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body), res.Header
	}
	code, body, _ := get("/api/v1/health")
	var health struct {
		Status   string
		Datasets struct{ Loaded bool }
	}
	if err := json.Unmarshal([]byte(body), &health); err != nil || code != 200 || health.Status != "ok" || health.Datasets.Loaded {
		t.Fatalf("health: %d %s", code, body)
	}
	if code, body, _ := get("/api/v1/setup/status"); code != 200 || !strings.Contains(body, `"needs_setup":true`) {
		t.Errorf("setup status: %d %s", code, body)
	}
	if code, _, _ := get("/api/v1/dashboard"); code != 401 {
		t.Errorf("dashboard without a credential: %d", code)
	}
	// The entry page: the built interface when web/dist holds one, the
	// placeholder otherwise.
	if code, body, h := get("/"); code != 200 || !(strings.Contains(body, "not built") || strings.Contains(body, `<div id="root">`)) || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("entry page: %d %s", code, body)
	}

	// Host allow-list: the listen address, loopback names and --allowed-host
	// are answered; anything else gets 421.
	withHost := func(host string) int {
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/v1/health", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for host, want := range map[string]int{"kura.test:8484": 200, "localhost": 200, "rebind.attacker.example": 421, "192.0.2.77": 421} {
		if got := withHost(host); got != want {
			t.Errorf("Host %q: %d, want %d", host, got, want)
		}
	}

	// No user exists: a one-time setup token is in the log and in a file
	// only its owner can read.
	tokenPath := filepath.Join(dataDir, "setup-token")
	raw, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatalf("setup token file: %v", err)
	}
	token := strings.TrimSpace(string(raw))
	if info, err := os.Stat(tokenPath); err != nil || info.Mode().Perm() != 0o600 || len(token) < 20 {
		t.Fatalf("setup token file: mode %v, %d characters, %v", info.Mode().Perm(), len(token), err)
	}
	if !strings.Contains(errOut.String(), `"setup_code":"`+token+`"`) {
		t.Error("the setup token is not in the start-up log")
	}
	post := func(body string, headers map[string]string) (int, string) {
		req, _ := http.NewRequest("POST", "http://"+addr+"/api/v1/setup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	const creds = `{"username":"owner","password":"a long enough passphrase"}`
	// As if passed on by a reverse proxy: not from this machine.
	if code, body := post(creds, map[string]string{"X-Forwarded-For": "203.0.113.9"}); code != 403 || !strings.Contains(body, "setup_token_required") {
		t.Errorf("remote setup without the token: %d %s", code, body)
	}
	if code, body := post(creds, map[string]string{"X-Forwarded-For": "203.0.113.9", "X-Setup-Token": token}); code != 201 {
		t.Errorf("remote setup with the token: %d %s", code, body)
	}
	if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
		t.Errorf("the setup token file outlived setup: %v", err)
	}
	if code, body, _ := get("/api/v1/openapi.yaml"); code != 200 || !strings.HasPrefix(body, "openapi: 3.1") {
		t.Errorf("openapi: %d %.40s", code, body)
	}

	srv.cancel()
	select {
	case code := <-srv.exit:
		if code != 0 {
			t.Fatalf("serve exited with %d: %s", code, errOut.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("serve did not stop")
	}
	logs := errOut.String()
	if strings.Contains(logs, `"route":"GET /api/v1/health"`) {
		t.Error("passing health checks are logged at the default level")
	}
	for _, want := range []string{`"msg":"kura is listening"`, `"msg":"shutting down"`, `"route":"GET /api/v1/setup/status"`, `"request_id"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log lacks %s", want)
		}
	}
	if _, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		t.Error("the port is still open after shutdown")
	}
}

// TestServeAddressInUse: a second server that cannot listen leaves the
// first one's setup token alone and starts no work.
func TestServeAddressInUse(t *testing.T) {
	srv := startServe(t)
	tokenPath := filepath.Join(srv.dataDir, setupTokenFile)
	before, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if out := (cli{t, []string{"--data-dir", srv.dataDir}}).run(1, "serve", "--listen", srv.addr, "--no-scheduler"); !strings.Contains(out, "address already in use") {
		t.Errorf("a second server: %s", out)
	}
	if after, err := os.ReadFile(tokenPath); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the second server replaced the setup token: %v", err)
	}
	srv.cancel()
	if code := <-srv.exit; code != 0 {
		t.Errorf("serve exited with %d", code)
	}
}

func TestAllowedHosts(t *testing.T) {
	for _, c := range []struct {
		listen string
		extra  []string
		hosts  string
		anyIP  bool
	}{
		{"127.0.0.1:8484", nil, "127.0.0.1", false},
		{"192.0.2.10:8484", []string{"kura.example"}, "kura.example,192.0.2.10", false},
		{"0.0.0.0:8484", []string{"nas"}, "nas", true},
		{":8484", nil, "", true},
		{"[::]:8484", nil, "", true},
		{"[2001:db8::5]:8484", nil, "2001:db8::5", false},
	} {
		hosts, anyIP := allowedHosts(c.listen, c.extra)
		if strings.Join(hosts, ",") != c.hosts || anyIP != c.anyIP {
			t.Errorf("allowedHosts(%q, %v) = %v, %v; want %q, %v", c.listen, c.extra, hosts, anyIP, c.hosts, c.anyIP)
		}
	}
	var l listFlag
	_ = l.Set("a, b")
	_ = l.Set("")
	_ = l.Set("c")
	if strings.Join(l, "|") != "a|b|c" {
		t.Errorf("listFlag: %v", l)
	}
}

// TestSetupTokenFile: a fresh token on every start while no user exists, in
// a file with mode 0600; no token and no file once a user exists.
func TestSetupTokenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, setupTokenFile)
	// A stale file with loose permissions is replaced, not reused.
	if err := os.WriteFile(path, []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := prepareSetupToken(dir, 0)
	if err != nil || len(first) < 20 {
		t.Fatalf("token %q: %v", first, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info, err)
	}
	if raw, _ := os.ReadFile(path); strings.TrimSpace(string(raw)) != first {
		t.Errorf("file holds %q, want the token", raw)
	}
	second, err := prepareSetupToken(dir, 0)
	if err != nil || second == first {
		t.Fatalf("the token must change on every start: %q then %q (%v)", first, second, err)
	}
	if token, err := prepareSetupToken(dir, 1); err != nil || token != "" {
		t.Fatalf("with a user: %q %v", token, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the file must be removed once a user exists: %v", err)
	}
}

// TestVersion: `kura version` and `kura --version` print the three build
// values and open nothing: the data directory does not exist afterwards.
func TestVersion(t *testing.T) {
	oldV, oldC, oldD := version, commit, date
	version, commit, date = "1.2.3", "abc1234", "2026-12-01T00:00:00Z"
	defer func() { version, commit, date = oldV, oldC, oldD }()
	dataDir := filepath.Join(t.TempDir(), "absent")
	for _, args := range [][]string{{"version"}, {"--version"}, {"--data-dir", dataDir, "version"}} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), append([]string{"--data-dir", dataDir}, args...), &out, &errOut); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, errOut.String())
		}
		if got, want := out.String(), "kura 1.2.3 (commit abc1234, built 2026-12-01T00:00:00Z)\n"; got != want {
			t.Errorf("%v: %q, want %q", args, got, want)
		}
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Errorf("the data directory was created: %v", err)
	}
}
