package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/testfakes"
)

const handoffNZB = `<?xml version="1.0" encoding="UTF-8"?>
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
 <head><meta type="name">[Kulot] Kura no Shiro - 04 [BD 1080p]</meta></head>
 <file poster="p" date="1700000000" subject="&quot;[Kulot] Kura no Shiro - 04 [BD 1080p].mkv&quot; yEnc (1/1)">
  <segments><segment bytes="1000000004" number="1">a@example.invalid</segment></segments>
 </file>
</nzb>`

// TestHandoffThroughTheAPI hands releases to Decypharr's fake directly: a
// magnet, a .torrent and an .nzb, each for the anime named, and follows
// them to the library.
func TestHandoffThroughTheAPI(t *testing.T) {
	mem := fsmeta.NewMemFS()
	if err := mem.AddDir(libRoot); err != nil {
		t.Fatal(err)
	}
	if err := mem.Mount(mountRoot, 7); err != nil {
		t.Fatal(err)
	}
	dec := testfakes.NewDecypharr(e2eToken, mem, "/downloads", mountRoot)
	t.Cleanup(dec.Close)
	h := newHarness(t, harnessOptions{mem: mem,
		datasets: func(rt *app.App) error {
			lists, animap, err := testfakes.WriteDatasets(t.TempDir())
			if err != nil {
				return err
			}
			if _, err := rt.Datasets().ImportFile(context.Background(), "anime-lists", lists); err != nil {
				return err
			}
			_, err = rt.Datasets().ImportFile(context.Background(), "animap", animap)
			return err
		}})
	h.rt.SetAcquireHook(nil, func(s *acquire.Settings) { s.PollInterval, s.Polls = 5*time.Millisecond, 3 })
	h.setupAndLogin()
	h.addRoots()
	aid := testfakes.AIDShiro
	settled := func(id any) func() bool {
		return func() bool {
			a := h.want(h.do("GET", fmt.Sprintf("/acquisitions/%v", id), nil), 200).Body
			return a["state"] == "available" && a["import_step"] == "settled"
		}
	}
	coverage := func(body map[string]any) string {
		var out []string
		list, _ := body["coverage"].([]any)
		for _, c := range list {
			m := c.(map[string]any)
			out = append(out, fmt.Sprintf("%v%v", m["kind"], m["number"]))
		}
		return strings.Join(out, ",")
	}

	// A name that reads as another anime: the sequel's first episode is
	// numbered 5 at TVDB. The dry run says so and claims nothing.
	ep5 := "[SubsPlease] Kura no Shiro - 05 (1080p) [ABCD1234].mkv"
	dry := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "magnet": "magnet:?xt=urn:btih:" + hx('5') + "&dn=" + strings.ReplaceAll(ep5, " ", "+"), "dry_run": true}), 200)
	if coverage(dry.Body) != "" || !strings.Contains(fmt.Sprint(dry.Body["warnings"]), fmt.Sprintf("reads as AniDB anime %d", testfakes.AIDShiroZoku)) {
		t.Fatalf("another anime's name: %s", dry.Raw)
	}

	// Without a backend nothing is handed over, and a dry run says why.
	ep1 := "[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD1234].mkv"
	magnet := "magnet:?xt=urn:btih:" + hx('f') + "&dn=" + strings.ReplaceAll(ep1, " ", "+") + "&tr=https%3A%2F%2Ftracker.invalid%2Fannounce"
	dry = h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "magnet": magnet, "dry_run": true}), 200)
	if coverage(dry.Body) != "R1" || dry.Body["coverage_from"] != "name" || dry.Body["info_hash"] != hx('f') || dry.Body["acquisition_id"] != nil ||
		!strings.Contains(fmt.Sprint(dry.Body["warnings"]), "No enabled backend") {
		t.Fatalf("dry run: %s", dry.Raw)
	}
	if r := h.do("POST", "/acquisitions/handoff", M{"aid": aid, "magnet": magnet}); r.Status != 409 || !strings.Contains(string(r.Raw), "no enabled backend") {
		t.Fatalf("without a backend: %d %s", r.Status, r.Raw)
	}
	h.want(h.do("POST", "/backends", M{"name": "decypharr", "kind": "decypharr-torrent", "base_url": dec.Server.URL, "secret": e2eToken, "download_dir": "/downloads"}), 201)
	h.want(h.do("POST", "/backends", M{"name": "decypharr usenet", "kind": "decypharr-usenet", "base_url": dec.Server.URL, "secret": e2eToken, "download_dir": "/downloads"}), 201)

	// A magnet link.
	dec.Torrent(hx('f'), ep1, true, testfakes.FakeFile{Name: ep1, Size: 700 << 20})
	r := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "magnet": magnet}), 201)
	magnetID := r.Body["acquisition_id"]
	if magnetID == nil || coverage(r.Body) != "R1" || fmt.Sprint(r.Body["backends"]) != "[decypharr]" {
		t.Fatalf("magnet: %s", r.Raw)
	}
	h.eventually("the magnet's acquisition to be imported", settled(magnetID))
	detail := h.want(h.do("GET", fmt.Sprintf("/acquisitions/%v", magnetID), nil), 200)
	if strings.Contains(string(detail.Raw), "magnet:") || strings.Contains(string(detail.Raw), "tracker.invalid") || len(detail.Body["assets"].([]any)) != 1 ||
		detail.Body["action"] != "manual" || !strings.Contains(string(detail.Raw), "handed over by a person") {
		t.Fatalf("detail: %s", detail.Raw)
	}
	// The same release again is refused.
	if r := h.do("POST", "/acquisitions/handoff", M{"aid": aid, "magnet": magnet}); r.Status != 409 || r.Body["error"].(map[string]any)["code"] != "handoff_refused" {
		t.Fatalf("again: %d %s", r.Status, r.Raw)
	}

	// A .torrent: a batch, uploaded to the backend as the file it is.
	batch := "[Kulot] Kura no Shiro (02-03) [BD 1080p]"
	var files []testfakes.FakeFile
	for n := 2; n <= 3; n++ {
		files = append(files, testfakes.FakeFile{Name: fmt.Sprintf("[Kulot] Kura no Shiro - %02d [BD 1080p].mkv", n), Size: int64(1_000_000_000 + n)})
	}
	torrent, hash := testfakes.TorrentFile(batch, files...)
	dec.Torrent(hash, batch, true, files...)
	dec.FileKeys[testfakes.FileKey(torrent)] = hash
	b64 := base64.StdEncoding.EncodeToString(torrent)
	dry = h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "torrent_base64": b64, "file_name": "batch.torrent", "dry_run": true}), 200)
	if coverage(dry.Body) != "R2,R3" || dry.Body["title"] != batch || dry.Body["file_count"] != float64(2) || len(dry.Body["files"].([]any)) != 2 || dry.Body["size"] != float64(2_000_000_005) {
		t.Fatalf("torrent dry run: %s", dry.Raw)
	}
	r = h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "torrent_base64": b64, "file_name": "batch.torrent"}), 201)
	h.eventually("the torrent's acquisition to be imported", settled(r.Body["acquisition_id"]))
	if dec.Uploads["torrent"] != 1 {
		t.Fatalf("the .torrent was not uploaded: %v", dec.Uploads)
	}

	// An .nzb file.
	nzbName := "[Kulot] Kura no Shiro - 04 [BD 1080p]"
	dec.NZB("nzb:04", nzbName, false, testfakes.FakeFile{Name: nzbName + ".mkv", Size: 1_000_000_004})
	dec.FileKeys[testfakes.FileKey([]byte(handoffNZB))] = "nzb:04"
	r = h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "nzb_base64": base64.StdEncoding.EncodeToString([]byte(handoffNZB)), "file_name": "x.nzb"}), 201)
	if coverage(r.Body) != "R4" || r.Body["protocol"] != "usenet" || fmt.Sprint(r.Body["backends"]) != "[decypharr usenet]" {
		t.Fatalf("nzb: %s", r.Raw)
	}
	h.eventually("the nzb's acquisition to be imported", settled(r.Body["acquisition_id"]))
	if dec.Uploads["nzb"] != 1 {
		t.Fatalf("the .nzb was not uploaded: %v", dec.Uploads)
	}

	an := h.want(h.do("GET", fmt.Sprintf("/anime/by-aid/%d", aid), nil), 200)
	if an.Body["episodes_have"] != float64(4) {
		t.Fatalf("the library holds %v episodes: %s", an.Body["episodes_have"], an.Raw)
	}

	// A name that says nothing: the person names the episodes, here of the
	// sequel.
	zoku := testfakes.AIDShiroZoku
	odd := "a file somebody renamed"
	zoku1 := "[Grp] Kura no Shiro Zoku - 01 (1080p).mkv"
	oddMagnet := "magnet:?xt=urn:btih:" + hx('9') + "&dn=" + strings.ReplaceAll(odd, " ", "+")
	dec.Torrent(hx('9'), odd, true, testfakes.FakeFile{Name: zoku1, Size: 700 << 20})
	r = h.do("POST", "/acquisitions/handoff", M{"aid": zoku, "magnet": oddMagnet})
	if r.Status != 422 || r.Body["error"].(map[string]any)["code"] != "need_episodes" {
		t.Fatalf("no episode: %d %s", r.Status, r.Raw)
	}
	r = h.want(h.do("POST", "/acquisitions/handoff", M{"aid": zoku, "magnet": oddMagnet, "episodes": []M{{"aid": zoku, "kind": "R", "number": 1}}}), 201)
	if coverage(r.Body) != "R1" || r.Body["coverage_from"] != "given" {
		t.Fatalf("given episodes: %s", r.Raw)
	}
	h.eventually("the renamed release to be imported", settled(r.Body["acquisition_id"]))
	if an := h.want(h.do("GET", fmt.Sprintf("/anime/by-aid/%d", zoku), nil), 200); an.Body["episodes_have"] != float64(1) {
		t.Fatalf("the sequel holds %v episodes: %s", an.Body["episodes_have"], an.Raw)
	}

	// Refusals.
	for _, c := range []struct {
		body   M
		status int
		code   string
	}{
		{M{"aid": aid}, 422, "validation_failed"},
		{M{"aid": aid, "magnet": magnet, "nzb_url": "https://nzb.invalid/x.nzb"}, 422, "validation_failed"},
		{M{"aid": aid, "torrent_base64": "not base64!"}, 422, "validation_failed"},
		{M{"aid": aid, "torrent_base64": base64.StdEncoding.EncodeToString([]byte("<html>"))}, 422, "validation_failed"},
		{M{"aid": aid, "magnet": "https://example.invalid/x"}, 409, "handoff_refused"},
		{M{"aid": aid, "nzb_url": "ftp://nzb.invalid/x.nzb"}, 409, "handoff_refused"},
		{M{"aid": 999999, "magnet": magnet}, 409, "handoff_refused"},
		{M{"aid": aid, "magnet": oddMagnet, "episodes": []M{{"aid": aid + 1, "kind": "R", "number": 1}}}, 409, "handoff_refused"},
	} {
		r := h.do("POST", "/acquisitions/handoff", c.body)
		code, _ := r.Body["error"].(map[string]any)["code"].(string)
		if r.Status != c.status || code != c.code {
			t.Errorf("%v: %d %s", c.body, r.Status, r.Raw)
		}
	}
}
