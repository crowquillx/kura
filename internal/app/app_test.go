package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/store/storetest"
	"github.com/crowquillx/kura/internal/worker"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func open(t *testing.T) *App {
	t.Helper()
	a, err := Open(context.Background(), Options{DataDir: storetest.Dir(t), NotifyDebounce: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func importFixtures(t *testing.T, a *App) {
	t.Helper()
	for source, file := range map[string]string{"anime-lists": "anime-lists.xml", "animap": "animap.json"} {
		if _, err := a.Datasets().ImportFile(context.Background(), source, filepath.Join("..", "mapping", "testdata", file)); err != nil {
			t.Fatal(err)
		}
	}
}

// TestIndexSwap: readers keep a consistent index while a reload replaces it,
// and an override shows up only after the swap.
func TestIndexSwap(t *testing.T) {
	a := open(t)
	ctx := context.Background()
	if _, _, err := a.Data(ctx); err != datasets.ErrNoActive {
		t.Fatalf("Data without datasets: %v", err)
	}
	if st := a.DataStatus(); st.Loaded || st.Error == "" {
		t.Fatalf("status without datasets: %+v", st)
	}
	importFixtures(t, a)
	if err := a.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	before, titles, err := a.Data(ctx)
	if err != nil || titles == nil {
		t.Fatal(err)
	}
	if _, err := a.Store.Q().InsertMappingOverride(ctx, db.InsertMappingOverrideParams{Action: "suppress", AnidbAid: 239, Kind: "R", SrcStart: 1, SrcEnd: 5,
		Provider: "tvdb", Segments: "[]", Reason: "test", CreatedAt: a.Store.Now()}); err != nil {
		t.Fatal(err)
	}
	// Not reloaded yet: the old generation is still served.
	if cur, _, _ := a.Data(ctx); cur != before {
		t.Fatal("the index changed without a reload")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			d, _, err := a.Data(ctx)
			if err != nil || d.Index == nil || d.Effective == nil {
				t.Errorf("reader saw a broken generation: %v", err)
				return
			}
		}
	}()
	if err := a.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	after, _, _ := a.Data(ctx)
	if after == before || after.Version == before.Version {
		t.Fatal("the reload did not produce a new generation")
	}
	if st := a.DataStatus(); !st.Loaded || st.Version != after.Version || len(st.Sources) != 2 {
		t.Fatalf("status: %+v", st)
	}
}

// TestUpdateReloadsAfterRepair: an update that puts back a damaged dataset
// file also loads it when the last reload had failed on it.
func TestUpdateReloadsAfterRepair(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(filepath.Join("..", "mapping", "testdata"))))
	defer srv.Close()
	a, err := Open(ctx, Options{DataDir: storetest.Dir(t), ConfigureDatasets: func(m *datasets.Manager) {
		m.Client, m.URLs = srv.Client(), map[string]string{"anime-lists": srv.URL + "/anime-lists.xml"}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	importFixtures(t, a)
	if err := a.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	stored, err := filepath.Glob(filepath.Join(a.DataDir, "datasets", "anime-lists", "*"))
	if err != nil || len(stored) != 1 {
		t.Fatal(stored, err)
	}
	if err := os.WriteFile(stored[0], []byte("damaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(ctx); err == nil || !a.DataStatus().Loaded {
		t.Fatalf("reload of a damaged file: %v, %+v", err, a.DataStatus())
	}
	payload, _ := json.Marshal(datasetsPayload{Sources: []string{"anime-lists"}})
	if _, err := a.runDatasets(ctx, worker.Job{Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if st := a.DataStatus(); !st.Loaded || st.Error != "" {
		t.Errorf("after the repair: %+v", st)
	}
	if n, err := a.Store.Q().LatestJobByDedupeKey(ctx, RerunDedupeKey(importer.Scope{})); err != nil || n.State != "queued" {
		t.Errorf("no re-identification: %+v %v", n, err)
	}
}

func TestSettings(t *testing.T) {
	a := open(t)
	ctx := context.Background()
	if a.SettingInt(ctx, SettingScanInterval) != 15 || a.SettingBool(ctx, SettingPublishAuto) || !a.SettingBool(ctx, SettingAllowPrivate) || a.SettingBool(ctx, SettingMetricsPublic) {
		t.Fatal("defaults are wrong")
	}
	invalid, err := a.SetSettings(ctx, map[string]json.RawMessage{SettingScanInterval: raw(0), "media_server": raw(map[string]any{"api_key": "x"})})
	if err != nil || len(invalid) != 1 || invalid["media_server"] == "" {
		t.Fatalf("the media-server key must not be settable as a plain setting: %v %v", invalid, err)
	}
	if a.SettingInt(ctx, SettingScanInterval) != 15 {
		t.Fatal("a partly invalid change was stored")
	}
	if invalid, err := a.SetSettings(ctx, map[string]json.RawMessage{SettingScanInterval: raw(0), SettingPublishAuto: raw(true)}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	if a.SettingInt(ctx, SettingScanInterval) != 0 || !a.SettingBool(ctx, SettingPublishAuto) {
		t.Fatal("settings were not stored")
	}
	all, err := a.Settings(ctx)
	if err != nil || len(all) != len(SettingDefs) {
		t.Fatal(all, err)
	}

	// The media-server key survives an update that does not send it.
	if err := a.SetMediaServer(ctx, mediaserver.Config{Enabled: true, Kind: "silo", BaseURL: "http://silo.internal:8090", APIKey: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetMediaServer(ctx, mediaserver.Config{Enabled: true, Kind: "silo", BaseURL: "http://silo.internal:8091"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := a.MediaServer(ctx)
	if cfg.APIKey != "first" || cfg.BaseURL != "http://silo.internal:8091" {
		t.Fatalf("media server: %+v", cfg)
	}
	if err := a.SetMediaServer(ctx, mediaserver.Config{Enabled: true, Kind: "silo", BaseURL: "ftp://x"}); err == nil {
		t.Fatal("ftp URL accepted")
	}
	// The event log names the keys that changed, never a value.
	dump, _ := a.Store.Dump(ctx, "events")
	if !strings.Contains(dump, "settings.changed") || strings.Contains(dump, "first") {
		t.Fatalf("events: %s", dump)
	}
}

// TestScanDirs: a changed directory that still exists is reported as it is;
// one that was removed is replaced by its nearest existing ancestor, never
// above the presentation root.
func TestScanDirs(t *testing.T) {
	a := open(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Kept [anidb-1]", "Season 01"), 0o755); err != nil {
		t.Fatal(err)
	}
	res := publish.Result{ChangedDirs: []publish.ChangedDir{
		{Rel: "Kept [anidb-1]/Season 01", Abs: filepath.Join(root, "Kept [anidb-1]", "Season 01")},
		{Rel: "Kept [anidb-1]/Season 00", Abs: filepath.Join(root, "Kept [anidb-1]", "Season 00")}, // removed season
		{Rel: "Gone [anidb-2]", Abs: filepath.Join(root, "Gone [anidb-2]")},                        // removed show
		{Rel: ".", Abs: root},
	}}
	got := a.ScanDirs(context.Background(), root, res)
	sort.Strings(got)
	want := []string{root, filepath.Join(root, "Kept [anidb-1]"), filepath.Join(root, "Kept [anidb-1]", "Season 01")}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ScanDirs = %v\nwant %v", got, want)
	}
}

func TestSchedules(t *testing.T) {
	a := open(t)
	ctx := context.Background()
	if err := a.UpsertRoot(ctx, "lib", "library", "/library", "", "", false); err != nil {
		t.Fatal(err)
	}
	if err := a.UpsertRoot(ctx, "mnt", "mount", "/mnt/x", "", "", false); err != nil {
		t.Fatal(err)
	}
	// The scheduled backup has its own test (TestScheduledBackupRetention).
	if invalid, err := a.SetSettings(ctx, map[string]json.RawMessage{SettingBackupSchedule: json.RawMessage("0")}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	// Without datasets only retention and the dataset update are scheduled.
	plan, err := a.Schedules(ctx)
	if err != nil || len(plan) != 2 || plan[0].Kind != KindPrune || plan[0].Every != PruneInterval || plan[1].Kind != KindDatasetsUpdate || plan[1].Every != 24*time.Hour {
		t.Fatalf("without datasets: %+v %v", plan, err)
	}
	importFixtures(t, a)
	if err := a.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	plan, _ = a.Schedules(ctx)
	plan = plan[1:]
	if len(plan) != 2 || plan[1].Kind != KindScanRoot || plan[1].Every != 15*time.Minute || plan[1].DedupeKey != "scan_root:1" {
		t.Fatalf("with datasets: %+v", plan)
	}
	// The manual scan uses the same dedupe key, so the two never overlap.
	root, _ := a.Store.Q().GetStorageRootByName(ctx, "lib")
	id, created, err := a.EnqueueScan(ctx, root)
	if err != nil || !created {
		t.Fatal(err)
	}
	if j, _ := a.Store.Q().GetJob(ctx, id); j.DedupeKey != plan[1].DedupeKey {
		t.Errorf("manual scan key %q, scheduled %q", j.DedupeKey, plan[1].DedupeKey)
	}
	if _, created, _ := a.EnqueueScan(ctx, root); created {
		t.Error("a second scan of the same root was queued")
	}
	mnt, _ := a.Store.Q().GetStorageRootByName(ctx, "mnt")
	if _, _, err := a.EnqueueScan(ctx, mnt); err == nil {
		t.Error("a mount root was queued for a scan")
	}
	if _, err := a.SetSettings(ctx, map[string]json.RawMessage{SettingScanInterval: raw(0), SettingDatasetsInterval: raw(0)}); err != nil {
		t.Fatal(err)
	}
	if plan, _ = a.Schedules(ctx); len(plan) != 1 || plan[0].Kind != KindPrune {
		t.Fatalf("interval 0 must disable scheduling of scans and updates: %+v", plan)
	}
	if _, err := a.SetSettings(ctx, map[string]json.RawMessage{SettingRetentionJobs: raw(0), SettingRetentionEvents: raw(0)}); err != nil {
		t.Fatal(err)
	}
	if plan, _ = a.Schedules(ctx); len(plan) != 0 {
		t.Fatalf("retention 0 must disable the prune schedule: %+v", plan)
	}
}

// One interactive search too many pushes out the oldest, never a newer one.
func TestKeepSearchDropsTheOldest(t *testing.T) {
	a := open(t)
	var ids []string
	for n := 0; n < 3*maxKeptSearches; n++ {
		ids = append(ids, a.KeepSearch(1, acquire.SearchResult{}, acquire.Library{}))
	}
	for n, id := range ids {
		_, err := a.KeptSearch(id)
		if kept := n >= len(ids)-maxKeptSearches; kept != (err == nil) {
			t.Fatalf("search %d of %d: %v", n+1, len(ids), err)
		}
	}
}
