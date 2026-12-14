package api

import (
	"fmt"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/store"
)

// TestSystemTasksThroughTheAPI: the task list follows the scheduler's plan,
// says why a task is off, and "Run now" queues under the scheduler's own
// key, so the next scheduled run counts from it.
func TestSystemTasksThroughTheAPI(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	libID, _ := h.addRoots()
	scanKey := fmt.Sprintf("scan_root:%d", int64(libID))

	tasks := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, it := range items(h.want(h.do("GET", "/system/tasks", nil), 200)) {
			assertRequired(t, "SystemTask", it)
			out[it["key"].(string)] = it
		}
		return out
	}
	got := tasks()
	for key, scheduled := range map[string]bool{"datasets_update": true, "backup": true, scanKey: true, "rss_sync": false, "wanted_sweep": false} {
		task, ok := got[key]
		if !ok {
			t.Fatalf("task %s missing: %v", key, got)
		}
		if task["scheduled"] != scheduled {
			t.Errorf("%s scheduled %v, want %v", key, task["scheduled"], scheduled)
		}
		if scheduled && (task["every_seconds"].(float64) <= 0 || task["next_run_at"] == nil || task["off_reason"] != "") {
			t.Errorf("%s: %v", key, task)
		}
		if !scheduled && (task["off_reason"] == "" || task["next_run_at"] != nil || task["runnable"] != false) {
			t.Errorf("%s: %v", key, task)
		}
	}
	if got[scanKey]["name"] != "Library scan: reference" {
		t.Errorf("scan name %v", got[scanKey]["name"])
	}

	// A task that does not apply now is refused; an unknown key is not found.
	if r := h.want(h.do("POST", "/system/tasks/rss_sync/run", nil), 409); r.Body["error"].(map[string]any)["code"] != "task_off" {
		t.Errorf("rss_sync: %s", r.Raw)
	}
	h.want(h.do("POST", "/system/tasks/no_such_task/run", nil), 404)

	// Run now: the scan is queued under the scheduler's key, and the next
	// scheduled run counts from it.
	run := h.want(h.do("POST", "/system/tasks/"+scanKey+"/run", nil), 202)
	if run.Body["created"] != true {
		t.Fatalf("scan run: %s", run.Raw)
	}
	job := h.waitJob(run.Body["job_id"].(float64))
	if job["state"] != "succeeded" || job["dedupe_key"] != scanKey {
		t.Fatalf("scan job: %v", job)
	}
	scan := tasks()[scanKey]
	last, _ := scan["last_job"].(map[string]any)
	if last == nil || last["id"] != run.Body["job_id"] {
		t.Fatalf("last job of the scan: %v", scan)
	}
	created, _ := store.ParseTime(last["created_at"].(string))
	next, err := store.ParseTime(scan["next_run_at"].(string))
	if err != nil || !next.Equal(created.Add(time.Duration(scan["every_seconds"].(float64))*time.Second)) {
		t.Errorf("next run %v, created %v, every %v", scan["next_run_at"], created, scan["every_seconds"])
	}

	// A backup whose schedule is off can still be run by hand.
	h.want(h.do("PATCH", "/settings", M{"backup.schedule_hours": 0}), 200)
	backup := tasks()["backup"]
	if backup["scheduled"] != false || backup["runnable"] != true || backup["off_reason"] == "" {
		t.Fatalf("backup with its schedule off: %v", backup)
	}
	h.runJob("/system/tasks/backup/run", nil)
	if b := tasks()["backup"]; b["last_job"] == nil || b["next_run_at"] != nil {
		t.Errorf("backup after a run by hand: %v", b)
	}
}

// TestDashboardSetupCounts: what automatic downloads need is counted, so
// the interface can prompt for setup.
func TestDashboardSetupCounts(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	d := h.want(h.do("GET", "/dashboard", nil), 200).Body
	setup, _ := d["setup"].(map[string]any)
	for _, k := range []string{"indexers", "backends", "monitors", "quality_profiles"} {
		if setup[k] != float64(0) {
			t.Errorf("setup.%s = %v, want 0 (%v)", k, setup[k], setup)
		}
	}
	h.defaultProfile()
	if d := h.want(h.do("GET", "/dashboard", nil), 200).Body; d["setup"].(map[string]any)["quality_profiles"] != float64(1) {
		t.Errorf("after a profile: %v", d["setup"])
	}
}
