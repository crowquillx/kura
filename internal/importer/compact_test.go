package importer

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/parse"
)

func TestCompactProvenance(t *testing.T) {
	link := "Naruto (2002) [tvdbid-78857]/Season 01/Naruto (2002) - S01E01 - 001 - Enter [DVD v4]-JySzE.mkv"
	name := "Naruto.Complete.480p-JySzE/Naruto.001.v4.480p.DVD-JySzE.mkv"
	in := []string{"link:" + link, "name:" + name, "link:" + link, "release:" + name, "size", "search", "animetosho", "folder:x", "rule:folder:" + name, ""}
	var origins []string
	out := make([]string, len(in))
	for i, p := range in {
		out[i] = compactProvenance(p, &origins)
	}
	if len(origins) != 3 || origins[0] != link || origins[1] != name || origins[2] != "folder:"+name {
		t.Fatalf("origins: %q", origins)
	}
	if out[0] != out[2] || out[0] == in[0] || len(out[0]) > 8 || out[4] != "size" || out[7] != "folder:x" || out[9] != "" {
		t.Errorf("compact forms: %q", out)
	}
	stored, _ := json.Marshal(origins)
	for i, p := range in {
		if got := ExpandProvenance(out[i], string(stored)); got != p {
			t.Errorf("provenance %d: %q expands to %q", i, p, got)
		}
	}
	// A row written before the change holds the text and an empty list.
	if got := ExpandProvenance("link:"+link, "[]"); got != "link:"+link {
		t.Errorf("an old row: %q", got)
	}
	// A reference that points at nothing loses its origin, not the kind.
	if got := ExpandProvenance(out[0], "[]"); got != "link:" {
		t.Errorf("a dangling reference: %q", got)
	}
}

// TestStoredFormsAreCompactAndComplete: what a scan stores of a parse and
// of the evidence is the compact form, and it reads back in full.
func TestStoredFormsAreCompactAndComplete(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	a := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	var release, originsJSON string
	v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT release FROM media_assets WHERE id = ?`, a.ID).Scan(&release))
	v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT origins FROM identifications WHERE id = ?`, a.Ident.ID).Scan(&originsJSON))
	if strings.Contains(release, `"raw"`) || strings.Contains(release, "null") || strings.Contains(release, `"year":0`) || len(release) > 600 {
		t.Errorf("stored release parse is not compact: %s", release)
	}
	name := "Naruto.Complete.480p-JySzE/Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	got, err := parse.Expand(release, strings.TrimPrefix(a.RelPath, "__all__/"))
	want := parse.ParsePath(strings.TrimPrefix(a.RelPath, "__all__/"))
	if err != nil || got.Raw != want.Raw || got.ReleaseGroup != want.ReleaseGroup || got.Resolution != want.Resolution || got.Version != want.Version || len(got.Episodes) != len(want.Episodes) {
		t.Errorf("stored release parse reads back as %+v, want %+v (%v); name %s", got, want, err, name)
	}
	srcs, err := v.st.Q().ListAssetSourcesOfAsset(v.ctx, a.ID)
	v.must(err)
	var parsed string
	v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT parsed FROM asset_sources WHERE id = ?`, srcs[0].ID).Scan(&parsed))
	if strings.Contains(parsed, `"raw"`) || strings.Contains(parsed, "null") {
		t.Errorf("stored link parse is not compact: %s", parsed)
	}
	if link, err := parse.Expand(parsed, srcs[0].LinkPath); err != nil || link.Raw != srcs[0].LinkPath || !link.HasSeason || link.Season != 1 {
		t.Errorf("stored link parse reads back as %+v (%v)", link, err)
	}
	// Evidence: no row repeats a path; every provenance expands to one.
	ev, err := v.st.Q().ListEvidence(v.ctx, a.Ident.ID)
	v.must(err)
	var origins []string
	v.must(json.Unmarshal([]byte(originsJSON), &origins))
	if len(origins) != 2 {
		t.Fatalf("origins: %s", originsJSON)
	}
	links, names := 0, 0
	for _, e := range ev {
		if len(e.Provenance) > 40 {
			t.Errorf("evidence %s holds its origin in full: %q", e.Kind, e.Provenance)
		}
		switch full := ExpandProvenance(e.Provenance, originsJSON); {
		case full == "link:"+srcs[0].LinkPath:
			links++
		case strings.HasSuffix(full, ":"+strings.TrimPrefix(a.RelPath, "__all__/")):
			names++
		default:
			t.Errorf("evidence %s: provenance %q", e.Kind, full)
		}
	}
	if links == 0 || names == 0 {
		t.Errorf("evidence by origin: %d from the link, %d from the name", links, names)
	}
}

// TestEventCap: a run writes at most the configured number of events of a
// per-file kind and says how many it did not write; decisions that need a
// person are always written.
func TestEventCap(t *testing.T) {
	v := newEnv(t)
	v.must(v.st.SetSetting(v.ctx, SettingEventCap, 3))
	for n := 1; n <= 8; n++ {
		v.link(fmt.Sprintf("%s/Season 01/Naruto (2002) - S01E%02d - %03d - Title [DVD]-Grp.mkv", show, n, n), fmt.Sprintf("%s/Naruto.%03d.480p.DVD-Grp.mkv", release, n), int64(1000+n))
	}
	// One file whose link and name disagree: it goes to review.
	v.link(show+"/Season 01/Naruto (2002) - S01E09 - 009 - Title [DVD]-Grp.mkv", release+"/Naruto.109.480p.DVD-Grp.mkv", 1109)
	rep := v.run()
	if rep.AssetsNew != 9 || rep.Identify.ByStatus["auto"] != 8 || rep.Identify.ByStatus["review"] != 1 {
		t.Fatalf("report: %+v", rep)
	}
	count := func(kind string) (n int) {
		v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT COUNT(*) FROM events WHERE kind = ?`, kind).Scan(&n))
		return n
	}
	if got := count("asset.discovered"); got != 3 {
		t.Errorf("asset.discovered events: %d", got)
	}
	var review int
	v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT COUNT(*) FROM events WHERE kind = 'identification.decided' AND json_extract(payload, '$.status') = 'review'`).Scan(&review))
	if got := count("identification.decided"); got != 3+1 || review != 1 {
		t.Errorf("identification.decided events: %d, of them for review %d", got, review)
	}
	var payload string
	v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT payload FROM events WHERE kind = 'scan.events_capped'`).Scan(&payload))
	var capped struct {
		Scope    string         `json:"scope"`
		Cap      int            `json:"cap"`
		Withheld map[string]int `json:"withheld"`
	}
	v.must(json.Unmarshal([]byte(payload), &capped))
	if capped.Cap != 3 || capped.Withheld["asset.discovered"] != 6 || capped.Withheld["identification.decided"] != 5 || !strings.HasPrefix(capped.Scope, "scan:") {
		t.Errorf("summary: %s", payload)
	}
	// The facts are in the tables whatever the log holds.
	var assets, idents int
	v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT COUNT(*) FROM media_assets WHERE first_seen_at <> ''`).Scan(&assets))
	v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT COUNT(*) FROM identifications WHERE current = 1`).Scan(&idents))
	if assets != 9 || idents != 9 {
		t.Errorf("rows: %d assets, %d identifications", assets, idents)
	}
	// 0 writes everything.
	v2 := newEnv(t)
	v2.must(v2.st.SetSetting(v2.ctx, SettingEventCap, 0))
	for n := 1; n <= 8; n++ {
		v2.link(fmt.Sprintf("%s/Season 01/Naruto (2002) - S01E%02d - %03d - Title [DVD]-Grp.mkv", show, n, n), fmt.Sprintf("%s/Naruto.%03d.480p.DVD-Grp.mkv", release, n), int64(1000+n))
	}
	v2.run()
	var all, summaries int
	v2.must(v2.st.ReadDB().QueryRowContext(v2.ctx, `SELECT COUNT(*) FROM events WHERE kind = 'asset.discovered'`).Scan(&all))
	v2.must(v2.st.ReadDB().QueryRowContext(v2.ctx, `SELECT COUNT(*) FROM events WHERE kind = 'scan.events_capped'`).Scan(&summaries))
	if all != 8 || summaries != 0 {
		t.Errorf("without a cap: %d events, %d summaries", all, summaries)
	}
}
