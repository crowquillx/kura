package main

import (
	"testing"

	"github.com/crowquillx/kura/internal/app"
)

// No test of this package reaches AniList, ani.zip or an image host: the
// metadata services are "none" for the whole test binary.
func init() { metadataServices = func() app.MetadataServices { return app.MetadataServices{} } }

// TestOfflineSwitch: KURA_OFFLINE=1 starts the binary with every metadata
// service off, for the Playwright suite that runs the built server.
func TestOfflineSwitch(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true, "true": true, " YES ": true, "on": true, "no": false} {
		t.Setenv("KURA_OFFLINE", v)
		if got := offline(); got != want {
			t.Errorf("KURA_OFFLINE=%q: %v, want %v", v, got, want)
		}
	}
}
