package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestAPIKeyCLI runs `kura apikey` beside a running server on the same data
// directory, before any account exists: a key works at once, a scoped key is
// held to its scope, the key is printed on standard output only, and a
// revoked key stops working without a restart.
func TestAPIKeyCLI(t *testing.T) {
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dataDir := filepath.Join(t.TempDir(), "data")
	serveOut, serveErr := &lockedBuffer{}, &lockedBuffer{}
	exit := make(chan int, 1)
	go func() {
		exit <- run(ctx, []string{"--data-dir", dataDir, "--log-format", "json", "serve", "--listen", addr, "--no-scheduler"}, serveOut, serveErr)
	}()
	deadline := time.Now().Add(15 * time.Second)
	for healthcheck([]string{"--addr", addr}, devnull) != 0 {
		select {
		case code := <-exit:
			t.Fatalf("serve exited with %d: %s", code, serveErr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server did not become healthy: %s", serveErr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// kura runs one command against the data directory the server holds
	// open, and returns standard output and standard error apart.
	var cliLogs strings.Builder
	kura := func(wantCode int, args ...string) (string, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := run(context.Background(), append([]string{"--data-dir", dataDir, "--log-format", "json"}, args...), &out, &errOut)
		if code != wantCode {
			t.Fatalf("kura %s: exit %d, want %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, wantCode, out.String(), errOut.String())
		}
		cliLogs.WriteString(errOut.String())
		return out.String(), errOut.String()
	}
	call := func(key, path string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/v1"+path, nil)
		req.Header.Set("X-Api-Key", key)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}

	kura(1, "apikey")
	kura(1, "apikey", "create")
	if _, errOut := kura(1, "apikey", "create", "--name", "x", "--scope", "write:everything"); !strings.Contains(errOut, "unknown API key scope") {
		t.Errorf("an unknown scope: %s", errOut)
	}
	kura(1, "apikey", "revoke", "--id", "99")

	// Standard output holds the key and nothing else.
	out, errOut := kura(0, "apikey", "create", "--name", "plugin", "--scope", "read:mapping")
	scoped := strings.TrimSpace(out)
	if !strings.HasPrefix(scoped, "kura_") || len(scoped) != len("kura_")+43 || strings.ContainsAny(scoped, " \n") {
		t.Fatalf("create printed %q", out)
	}
	if !strings.Contains(errOut, "read:mapping") || strings.Contains(errOut, scoped) {
		t.Errorf("create wrote to standard error: %s", errOut)
	}
	var made struct {
		ID     int64
		Key    string
		Scopes []string
		System bool
	}
	out, _ = kura(0, "apikey", "create", "--name", "script", "--json")
	if err := json.Unmarshal([]byte(out), &made); err != nil || !strings.HasPrefix(made.Key, "kura_") || len(made.Scopes) != 0 || !made.System {
		t.Fatalf("create --json: %s %v", out, err)
	}
	full := made.Key

	// The running server accepts both at once, and holds the scoped key to
	// its scope.
	for _, c := range []struct {
		name, key, path string
		status          int
		want            string
	}{
		{"scoped key, health", scoped, "/health", 200, ""},
		// Past the scope check and into the handler, which has no dataset.
		{"scoped key, mapping lookup", scoped, "/mapping/lookup?anidb=239", 409, "datasets_not_loaded"},
		{"scoped key, dashboard", scoped, "/dashboard", 403, "insufficient_scope"},
		{"scoped key, key list", scoped, "/auth/api-keys", 403, "insufficient_scope"},
		{"full key, dashboard", full, "/dashboard", 200, ""},
		{"full key, me", full, "/auth/me", 200, `"username":"system"`},
		{"no such key", scoped + "x", "/health", 401, "invalid_api_key"},
	} {
		if code, body := call(c.key, c.path); code != c.status || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s, want %d %s", c.name, code, body, c.status, c.want)
		}
	}

	// The list names both and shows no key; only the prefix.
	list, _ := kura(0, "apikey", "list")
	for _, want := range []string{"plugin", "script", "system", "read:mapping", "full access", "2 API keys", scoped[:11]} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q:\n%s", want, list)
		}
	}
	var listed []struct {
		ID        int64
		Name      string
		RevokedAt *string `json:"revoked_at"`
	}
	out, _ = kura(0, "apikey", "list", "--json")
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed) != 2 || listed[0].Name != "plugin" {
		t.Fatalf("list --json: %s %v", out, err)
	}

	// Revocation reaches the running server at once.
	if out, _ := kura(0, "apikey", "revoke", "--id", strconv.FormatInt(listed[0].ID, 10)); !strings.Contains(out, "revoked") {
		t.Errorf("revoke: %s", out)
	}
	if code, body := call(scoped, "/health"); code != 401 || !strings.Contains(body, "invalid_api_key") {
		t.Errorf("a revoked key: %d %s", code, body)
	}
	if code, _ := call(full, "/dashboard"); code != 200 {
		t.Errorf("the other key after a revocation: %d", code)
	}
	kura(1, "apikey", "revoke", "--id", strconv.FormatInt(listed[0].ID, 10))
	if list, _ := kura(0, "apikey", "list"); !strings.Contains(list, "revoked ") {
		t.Errorf("list after a revocation:\n%s", list)
	}

	cancel()
	select {
	case code := <-exit:
		if code != 0 {
			t.Errorf("serve exited with %d: %s", code, serveErr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("serve did not stop")
	}
	// No key is in any log, in the list, or in the database.
	for name, text := range map[string]string{"server log": serveErr.String() + serveOut.String(), "command log": cliLogs.String(), "list": list} {
		for _, key := range []string{scoped, full} {
			if strings.Contains(text, key) || strings.Contains(text, key[len("kura_"):]) {
				t.Errorf("the %s holds an API key", name)
			}
		}
	}
	for _, name := range []string{"kura.db", "kura.db-wal"} {
		raw, err := os.ReadFile(filepath.Join(dataDir, name)) //kura:allow-content-io reads Kura's own database in a test; never media
		if err != nil {
			continue
		}
		for _, key := range []string{scoped, full} {
			if bytes.Contains(raw, []byte(key[len("kura_")+6:])) {
				t.Errorf("%s holds an API key in clear", name)
			}
		}
	}
}
