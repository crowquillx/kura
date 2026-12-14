package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/crowquillx/kura/internal/backup"
)

// TestBackupsThroughTheAPI: a backup is queued, listed and downloaded; the
// download is a valid archive without the key; and nothing but an archive
// Kura wrote is served.
func TestBackupsThroughTheAPI(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)

	list := h.want(h.do("GET", "/backups", nil), 200)
	if list.Body["total"] != float64(0) || list.Body["schedule_hours"] != float64(24) || list.Body["keep"] != float64(7) || list.Body["secrets"] != "ok" || list.Body["with_key"] != false {
		t.Fatalf("empty list: %s", list.Raw)
	}
	job := h.runJob("/backups", nil)
	if job["kind"] != "backup" || job["state"] != "succeeded" {
		t.Fatalf("backup job: %v", job)
	}
	list = h.want(h.do("GET", "/backups", nil), 200)
	if list.Body["total"] != float64(1) {
		t.Fatalf("list: %s", list.Raw)
	}
	item := items(list)[0]
	name := item["name"].(string)
	if item["size"].(float64) <= 0 || item["download_url"] != Prefix+"/backups/"+name {
		t.Fatalf("item: %v", item)
	}
	req, _ := http.NewRequest("GET", h.ts.URL+Prefix+"/backups/"+name, nil)
	resp, err := h.client.Do(req)
	h.must(err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	h.must(err)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/x-tar" || float64(len(body)) != item["size"].(float64) {
		t.Fatalf("download: %d %s, %d bytes", resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
	}
	m, err := backup.Extract(bytes.NewReader(body), filepath.Join(t.TempDir(), "stage"))
	if err != nil || m.WithKey || len(m.Files) < 3 || m.Files[0].Path != backup.DatabaseName {
		t.Fatalf("the downloaded archive: %+v %v", m, err)
	}
	for _, f := range m.Files {
		if f.Path == backup.KeyName {
			t.Error("the key file is in an archive made through the API")
		}
	}
	// Nothing else is served.
	for _, bad := range []string{"kura.db", "secret.key", "..%2Fkura.db", "kura-20260101T000000Z.tar", "x"} {
		if r := h.do("GET", "/backups/"+bad, nil); r.Status != 404 {
			t.Errorf("GET /backups/%s: %d", bad, r.Status)
		}
	}
	// Without a credential: nothing.
	anon, err := http.Get(h.ts.URL + Prefix + "/backups/" + name)
	h.must(err)
	anon.Body.Close()
	if anon.StatusCode != 401 {
		t.Errorf("an anonymous download: %d", anon.StatusCode)
	}
	if d := h.want(h.do("GET", "/dashboard", nil), 200); d.Body["secrets"] != "ok" {
		t.Errorf("dashboard secrets: %v", d.Body["secrets"])
	}
}
