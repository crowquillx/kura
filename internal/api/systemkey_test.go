package api

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/store"
)

// TestSystemAPIKey covers a key owned by no user, as `kura apikey create`
// makes one: it works before any account exists, a scope holds it, it has
// no password to change, and the administrator who is created later sees
// and revokes it.
func TestSystemAPIKey(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	st := h.rt.Store
	if _, _, err := st.CreateAPIKey(h.ctx, 0, " ", nil); err != store.ErrAPIKeyName {
		t.Fatalf("an empty name: %v", err)
	}
	scopedKey, scoped, err := st.CreateAPIKey(h.ctx, 0, "plugin", []string{ScopeReadMapping})
	h.must(err)
	_, full, err := st.CreateAPIKey(h.ctx, 0, "script", nil)
	h.must(err)

	bare := &http.Client{Timeout: 10 * time.Second}
	call := func(key, method, path string, body any) response {
		return h.doWith(bare, method, path, body, withHeader(apiKeyHeader, key), noOrigin())
	}
	for _, c := range []struct {
		name, key, method, path string
		body                    any
		status                  int
		code                    string
	}{
		{"scoped key inside its scope", scoped, "GET", "/health", nil, 200, ""},
		{"scoped key inside its scope, authenticated route", scoped, "GET", "/mapping/lookup?aid=239&kind=R&number=103&provider=tvdb&ordering=aired", nil, 200, ""},
		{"scoped key outside its scope", scoped, "GET", "/dashboard", nil, 403, "insufficient_scope"},
		{"scoped key cannot make keys", scoped, "POST", "/auth/api-keys", M{"name": "more"}, 403, "insufficient_scope"},
		{"full key", full, "GET", "/dashboard", nil, 200, ""},
		{"full key has no password", full, "POST", "/auth/password", M{"current_password": adminPass, "new_password": "another long password"}, 403, "no_user"},
		{"a wrong key", full + "x", "GET", "/dashboard", nil, 401, "invalid_api_key"},
	} {
		if r := call(c.key, c.method, c.path, c.body); r.Status != c.status || (c.code != "" && r.errCode() != c.code) {
			t.Errorf("%s: %d %s, want %d %s", c.name, r.Status, r.Raw, c.status, c.code)
		}
	}
	me := h.want(call(full, "GET", "/auth/me", nil), 200)
	if user := me.Body["user"].(map[string]any); user["username"] != store.SystemUsername || me.Body["auth"] != "api_key" {
		t.Errorf("me with a system key: %s", me.Raw)
	}
	// A key made with a system key is a system key.
	if made := h.want(call(full, "POST", "/auth/api-keys", M{"name": "child"}), 201); made.Body["system"] != true {
		t.Errorf("a key made by a system key: %s", made.Raw)
	}

	// The administrator created afterwards sees the system keys beside
	// their own, and can revoke one. Revocation is immediate.
	h.setupAndLogin()
	own := h.want(h.do("POST", "/auth/api-keys", M{"name": "mine"}), 201)
	if own.Body["system"] != false {
		t.Errorf("a key made in a session: %s", own.Raw)
	}
	if list := h.want(h.do("GET", "/auth/api-keys", nil), 200); len(items(list)) != 4 || items(list)[0]["system"] != true || items(list)[0]["name"] != "plugin" {
		t.Fatalf("the administrator's list: %s", list.Raw)
	}
	// A system key lists the system keys, not a user's.
	if list := h.want(call(full, "GET", "/auth/api-keys", nil), 200); len(items(list)) != 3 {
		t.Errorf("a system key's list: %s", list.Raw)
	}
	if r := call(full, "DELETE", fmt.Sprintf("/auth/api-keys/%v", own.Body["id"]), nil); r.Status != 404 {
		t.Errorf("a system key revoked a user's key: %d %s", r.Status, r.Raw)
	}
	h.want(h.do("DELETE", fmt.Sprintf("/auth/api-keys/%d", scopedKey.ID), nil), 204)
	if r := call(scoped, "GET", "/health", nil); r.Status != 401 || r.errCode() != "invalid_api_key" {
		t.Errorf("a revoked system key: %d %s", r.Status, r.Raw)
	}
	if err := st.RevokeAnyAPIKey(h.ctx, scopedKey.ID); err != store.ErrAPIKeyNotFound {
		t.Errorf("revoking twice: %v", err)
	}
}
