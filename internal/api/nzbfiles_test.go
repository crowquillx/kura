package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/store/db"
)

// TestAcquisitionNZBFiles: the detail route returns the stored NZB file
// list in its order, the obfuscated flag and the last-resort flag.
func TestAcquisitionNZBFiles(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	q, now := h.rt.Store.Q(), h.rt.Store.Now()
	id, err := q.InsertAcquisition(h.ctx, db.InsertAcquisitionParams{AnidbAid: 239, Ownership: "managed", State: acquire.StSubmitted, Protocol: "usenet",
		JobID: "SABnzbd_nzo_0001", Title: "Pack", Candidates: "[]", Action: "grab", CreatedAt: now, UpdatedAt: now})
	h.must(err)
	h.must(q.SetAcquisitionNZB(h.ctx, db.SetAcquisitionNZBParams{ID: id, NzbObfuscated: 1,
		NzbFiles: `[{"name":"b8f7d6e5c4b3a2f1e0d9c8b7.mkv","size":20,"index":0},{"name":"a8f7d6e5c4b3a2f1e0d9c8b7.mkv","size":10,"index":2}]`}))
	h.must(q.SetAcquisitionLastResort(h.ctx, db.SetAcquisitionLastResortParams{LastResort: 1, ID: id}))
	r := h.want(h.do(http.MethodGet, fmt.Sprintf("/acquisitions/%d", id), nil), http.StatusOK)
	files, _ := r.Body["nzb_files"].([]any)
	if len(files) != 2 || r.Body["nzb_obfuscated"] != true || r.Body["last_resort"] != true {
		t.Fatalf("detail %s", r.Raw)
	}
	first, _ := files[0].(map[string]any)
	if first["name"] != "b8f7d6e5c4b3a2f1e0d9c8b7.mkv" || first["index"] != float64(0) || first["size"] != float64(20) {
		t.Fatalf("first file %v", first)
	}
	// An acquisition without an NZB has an empty list, not null.
	other, err := q.InsertAcquisition(h.ctx, db.InsertAcquisitionParams{AnidbAid: 239, Ownership: "managed", State: acquire.StPending, Protocol: "torrent",
		Title: "Torrent", Candidates: "[]", Action: "grab", CreatedAt: now, UpdatedAt: now})
	h.must(err)
	r = h.want(h.do(http.MethodGet, fmt.Sprintf("/acquisitions/%d", other), nil), http.StatusOK)
	if files, ok := r.Body["nzb_files"].([]any); !ok || len(files) != 0 || r.Body["last_resort"] != false {
		t.Fatalf("detail without an NZB %s", r.Raw)
	}
}
