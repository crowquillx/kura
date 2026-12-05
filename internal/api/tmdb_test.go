package api

import (
	"strings"
	"testing"
)

// The TMDB key is write-only: stored, reported as set, never returned, and
// removed by clear_api_key.
func TestTMDBSettings(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	const key = "0123456789abcdef0123456789abcdef"
	if r := h.want(h.do("GET", "/settings/tmdb", nil), 200); r.Body["api_key_set"] != false || r.Body["enabled"] != true {
		t.Fatalf("default: %s", r.Raw)
	}
	r := h.want(h.do("PUT", "/settings/tmdb", M{"enabled": true, "api_key": key}), 200)
	if r.Body["api_key_set"] != true || strings.Contains(string(r.Raw), key) {
		t.Fatalf("after storing a key: %s", r.Raw)
	}
	// Switching off keeps the key.
	if r := h.want(h.do("PUT", "/settings/tmdb", M{"enabled": false}), 200); r.Body["api_key_set"] != true || r.Body["enabled"] != false {
		t.Errorf("switched off: %s", r.Raw)
	}
	if r := h.do("PUT", "/settings/tmdb", M{"api_key": "two words"}); r.Status != 422 {
		t.Errorf("a key with a space: %d", r.Status)
	}
	if r := h.do("PUT", "/settings/tmdb", M{"api_key": key, "clear_api_key": true}); r.Status != 422 {
		t.Errorf("clearing and setting at once: %d", r.Status)
	}
	if r := h.do("PUT", "/settings/tmdb", M{"unknown": 1}); r.Status != 400 && r.Status != 422 {
		t.Errorf("an unknown field: %d", r.Status)
	}
	if r := h.want(h.do("PUT", "/settings/tmdb", M{"enabled": true, "clear_api_key": true}), 200); r.Body["api_key_set"] != false {
		t.Errorf("cleared: %s", r.Raw)
	}
	all := h.want(h.do("GET", "/settings", nil), 200)
	if strings.Contains(string(all.Raw), key) {
		t.Error("GET /settings returned the key")
	}
}
