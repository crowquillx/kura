package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/crowquillx/kura/internal/testfakes"
)

// TestArrCLI registers a Sonarr instance, creates a profile from its
// quality profile, explains two titles against it and syncs it again, all
// from the command line against a data directory no server holds.
func TestArrCLI(t *testing.T) {
	fake := testfakes.NewSonarr("cli-sonarr-key-123456")
	defer fake.Close()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	keyFile := filepath.Join(dir, "key")
	if err := os.WriteFile(keyFile, []byte(fake.APIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	kuraJSON := func(args ...string) {
		t.Helper()
		var v map[string]any
		cli{t, []string{"--data-dir", dataDir}}.runJSON(&v, append(args, "--json")...)
	}
	kura := func(wantCode int, args ...string) string {
		t.Helper()
		out := cli{t, []string{"--data-dir", dataDir}}.run(wantCode, args...)
		if strings.Contains(out, fake.APIKey) {
			t.Fatalf("kura %s printed the API key", strings.Join(args, " "))
		}
		return out
	}
	kura(1, "arr", "add", "--name", "sonarr", "--url", fake.Server.URL)
	if out := kura(0, "arr", "add", "--name", "sonarr", "--url", fake.Server.URL, "--api-key-file", keyFile, "--profile", "Anime Remux"); !strings.Contains(out, "registered") {
		t.Fatalf("add: %s", out)
	}
	kuraJSON("arr", "add", "--name", "sonarr", "--url", fake.Server.URL, "--profile", "Anime Remux")
	if out := kura(0, "arr", "list"); !strings.Contains(out, "(set)") || !strings.Contains(out, "Anime Remux") {
		t.Fatalf("list: %s", out)
	}
	if out := kura(0, "arr", "test", "--name", "sonarr"); !strings.Contains(out, "Sonarr 4.") || !strings.Contains(out, "Anime Remux") {
		t.Fatalf("test: %s", out)
	}
	if out := kura(0, "profile", "from-arr", "--source", "sonarr", "--name", "Anime", "--dry-run"); !strings.Contains(out, "nothing was stored") {
		t.Fatalf("dry run: %s", out)
	}
	out := kura(0, "profile", "from-arr", "--source", "sonarr", "--name", "Anime")
	if !strings.Contains(out, `created profile "Anime" from sonarr profile "Anime Remux" (id 7)`) || !strings.Contains(out, "32 formats") || strings.Contains(out, "note:") {
		t.Fatalf("from-arr: %s", out)
	}
	if out := kura(0, "profile", "list"); !strings.Contains(out, "arr") || !strings.Contains(out, "sonarr") {
		t.Fatalf("profile list: %s", out)
	}
	out = kura(0, "profile", "explain", "--profile", "Anime", "--title", "Black Clover E01-170 VOSTFR WEBRIP 720p HDTV")
	if !strings.Contains(out, "rejected: format_rejected") || !strings.Contains(out, `"VOSTFR"`) {
		t.Fatalf("explain: %s", out)
	}
	out = kura(0, "profile", "explain", "--profile", "Anime", "--title", "[sam] Kura no Shiro - 01 [BD Remux 1080p]", "--seadex", "best")
	if !strings.Contains(out, "accepted") || !strings.Contains(out, "format score: 33600") || !strings.Contains(out, "+28000  SeaDex (best) (from Kura's SeaDex mark)") {
		t.Fatalf("explain a SeaDex pick: %s", out)
	}
	fake.SetScore("AV1", -50000)
	if out := kura(0, "profile", "sync-arr", "--profile", "Anime", "--dry-run"); !strings.Contains(out, "score of AV1: -100000 -> -50000") {
		t.Fatalf("sync dry run: %s", out)
	}
	if out := kura(0, "profile", "sync-arr", "--profile", "Anime"); !strings.Contains(out, "score of AV1") || strings.Contains(out, "stored copy is current") {
		t.Fatalf("sync: %s", out)
	}
	if out := kura(0, "arr", "sync"); !strings.Contains(out, "the stored copy is current") {
		t.Fatalf("arr sync: %s", out)
	}
	kuraJSON("arr", "sync")
	if out := kura(0, "arr", "status"); !strings.Contains(out, "Anime") || !strings.Contains(out, "ok") {
		t.Fatalf("status: %s", out)
	}
	kura(1, "arr", "remove", "--name", "sonarr")
	kuraJSON("profile", "unlink-arr", "--profile", "Anime")

	// A profile unlinked while its sync is fetching is skipped, in the
	// document with --json.
	kura(0, "profile", "from-arr", "--source", "sonarr", "--name", "Second")
	serve := fake.Server.Config.Handler
	var once sync.Once
	fake.Server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			cli{t, []string{"--data-dir", dataDir}}.output(0, "profile", "unlink-arr", "--profile", "Second")
		})
		serve.ServeHTTP(w, r)
	})
	var res struct {
		Synced, Failed []any
		Skipped        []struct{ Profile, Reason string }
	}
	cli{t, []string{"--data-dir", dataDir}}.runJSON(&res, "arr", "sync", "--json")
	if len(res.Synced) != 0 || len(res.Failed) != 0 || len(res.Skipped) != 1 || res.Skipped[0].Profile != "Second" || res.Skipped[0].Reason == "" {
		t.Fatalf("arr sync of a profile unlinked meanwhile: %+v", res)
	}

	kuraJSON("arr", "remove", "--name", "sonarr")
	if out := kura(0, "settings", "get", "arr.sync_interval_hours"); strings.TrimSpace(out) != "24" {
		t.Fatalf("setting: %s", out)
	}
}

// TestArrImportCLI previews an import of the fake's synthetic series and
// applies the suggested rows.
func TestArrImportCLI(t *testing.T) {
	fake := testfakes.NewSonarr("cli-sonarr-key-123456")
	defer fake.Close()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	keyFile := filepath.Join(dir, "key")
	if err := os.WriteFile(keyFile, []byte(fake.APIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lists, animap, err := testfakes.WriteDatasets(dir)
	if err != nil {
		t.Fatal(err)
	}
	kura := cli{t, []string{"--data-dir", dataDir}}.run
	kura(0, "datasets", "import-file", "anime-lists", lists)
	kura(0, "datasets", "import-file", "animap", animap)
	kura(0, "arr", "add", "--name", "sonarr", "--url", fake.Server.URL, "--api-key-file", keyFile)
	kura(0, "profile", "from-arr", "--source", "sonarr", "--name", "Anime")

	kura(1, "arr", "import")
	kura(1, "arr", "import", "--name", "sonarr", "--mode", "selected")
	out := kura(0, "arr", "import", "--name", "sonarr")
	for _, want := range []string{"*11:800001", "*11:800002", "12:800003", "13:0", "unmapped", "3 of 4 series considered", "nothing was written"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "*12:800003") {
		t.Errorf("an unmonitored series is suggested:\n%s", out)
	}
	out = kura(0, "arr", "import", "--name", "sonarr", "--apply")
	if !strings.Contains(out, "2 monitors created") || !strings.Contains(out, "created: AniDB 800001") {
		t.Fatalf("apply: %s", out)
	}
	if out := kura(0, "arr", "import", "--name", "sonarr", "--apply", "--select", "11:800001,13:0"); !strings.Contains(out, "0 monitors created") || !strings.Contains(out, "skipped") {
		t.Fatalf("a second apply: %s", out)
	}
	if out := kura(0, "arr", "import", "--name", "sonarr"); !strings.Contains(out, "already_monitored") || strings.Contains(out, "*11:") {
		t.Fatalf("the preview after the apply: %s", out)
	}
	var none struct{ Created *int }
	if (cli{t, []string{"--data-dir", dataDir}}).runJSON(&none, "arr", "import", "--name", "sonarr", "--apply", "--json"); none.Created == nil || *none.Created != 0 {
		t.Fatalf("an apply without a suggested row: %+v", none)
	}
}
