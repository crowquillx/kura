package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/store/db"
)

// TestAcquisitionCLI: list shows every acquisition, remove ends one in any
// state and says what it did, and both refuse what makes no sense.
func TestAcquisitionCLI(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	k := cli{t, []string{"--data-dir", data}}
	if out := k.run(0, "acquisition", "list"); !strings.Contains(out, "STATE") {
		t.Fatalf("empty list: %q", out)
	}
	ctx := context.Background()
	rt, err := app.Open(ctx, app.Options{DataDir: data})
	if err != nil {
		t.Fatal(err)
	}
	now := rt.Store.Now()
	id, err := rt.Store.Q().InsertAcquisition(ctx, db.InsertAcquisitionParams{AnidbAid: 23, Ownership: acquire.External, State: acquire.StFailed, Protocol: acquire.ProtoManual,
		Title: "Cowboy.Bebop.S01.2160p.NF.WEB-DL.HDR.DDP5.1.Atmos.H.265-ABBiE", Candidates: "[]", Action: "manual", CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if out := k.run(0, "acquisition", "list", "--state", "failed"); !strings.Contains(out, "Cowboy.Bebop.S01.2160p") || !strings.Contains(out, "failed") {
		t.Fatalf("list: %q", out)
	}
	if out := k.run(0, "acquisition", "list", "--state", "available", "--json"); strings.TrimSpace(out) != "[]" {
		t.Fatalf("filtered list: %q", out)
	}
	for _, bad := range [][]string{{"remove"}, {"remove", "--id", "99"}, {"remove", "--id", "1", "--blocklist"}, {"list", "--state", "gone"}, {"frobnicate"}, {}} {
		k.run(1, append([]string{"acquisition"}, bad...)...)
	}
	out := k.run(0, "acquisition", "remove", "--id", "1", "--reason", "the live-action series")
	if !strings.Contains(out, "acquisition 1 removed (it was failed)") || !strings.Contains(out, "content at the backend: none") {
		t.Fatalf("remove: %q", out)
	}
	if out := k.run(0, "acquisition", "list", "--json"); !strings.Contains(out, `"state": "retired"`) || id != 1 {
		t.Fatalf("after the removal: %q", out)
	}
	k.run(1, "acquisition", "remove", "--id", "1")
}
