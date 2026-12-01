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

// TestServe starts the real server on a free port, checks it through the
// healthcheck subcommand and plain HTTP, and stops it with a cancelled
// context, as SIGTERM does.
func TestServe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	if code := healthcheck([]string{"--addr", addr}, devnull); code != 1 {
		t.Fatalf("healthcheck against a closed port: exit %d", code)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out, errOut := &lockedBuffer{}, &lockedBuffer{}
	exit := make(chan int, 1)
	go func() {
		exit <- run(ctx, []string{"--data-dir", filepath.Join(t.TempDir(), "data"), "--log-format", "json", "serve", "--listen", addr, "--no-scheduler"}, out, errOut)
	}()
	deadline := time.Now().Add(15 * time.Second)
	for healthcheck([]string{"--addr", addr}, devnull) != 0 {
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
	// A wildcard address is checked through loopback.
	_, port, _ := net.SplitHostPort(addr)
	if code := healthcheck([]string{"--addr", "0.0.0.0:" + port}, devnull); code != 0 {
		t.Errorf("healthcheck with a wildcard address: exit %d", code)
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
	if code, body, h := get("/"); code != 200 || !strings.Contains(body, "not built") || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("placeholder page: %d %s", code, body)
	}
	if code, body, _ := get("/api/v1/openapi.yaml"); code != 200 || !strings.HasPrefix(body, "openapi: 3.1") {
		t.Errorf("openapi: %d %.40s", code, body)
	}

	cancel()
	select {
	case code := <-exit:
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
