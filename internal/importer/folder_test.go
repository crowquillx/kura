package importer

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const jyszeFile = release + "/Naruto.%03d.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"

// folderLibrary links files 1 to 20 of one release folder under their right
// episodes, and file 103 under episode 3 only: the shape of an external
// manager's mis-import.
func folderLibrary(v *env) {
	for n := 1; n <= 20; n++ {
		v.link(fmt.Sprintf("%s/Season 01/Naruto (2002) - S01E%02d - %03d - Right [DVD v4]-JySzE.mkv", show, n, n), fmt.Sprintf(jyszeFile, n), int64(1000+n))
	}
	v.link(show+"/Season 01/Naruto (2002) - S01E03 - 003 - Sasuke and Sakura Friends or Foes [DVD v4]-JySzE.mkv", fmt.Sprintf(jyszeFile, 103), 1103)
}

// TestFolderConsensusThroughImport: the file with only a wrong link is
// identified by its own name in the first import, once, with the link as a
// finding; a second import and a forced re-identification change nothing;
// switching the rule off sends the file back to review and closes the
// finding.
func TestFolderConsensusThroughImport(t *testing.T) {
	v := newEnv(t)
	folderLibrary(v)
	rep := v.run()
	if rep.Identify.ByStatus["auto"] != 21 || rep.Identify.ByStatus["review"] != 0 || rep.Identify.Considered != 21 || rep.Identify.Created != 21 || rep.Identify.Superseded != 0 {
		t.Fatalf("identify: %+v", rep.Identify)
	}
	a := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if a.Ident.Status != "auto" || a.Ident.Tier != "inferred" || a.Ident.Confidence != 0.85 || a.Ident.Reason != "folder_consensus" || strings.Join(a.Eps, ",") != "103" {
		t.Fatalf("file 103: %+v eps %v", a.Ident, a.Eps)
	}
	// Written once: no review row was stored and then replaced.
	var rows int
	v.must(v.st.ReadDB().QueryRowContext(v.ctx, `SELECT COUNT(*) FROM identifications WHERE asset_id = ?`, a.ID).Scan(&rows))
	if rows != 1 {
		t.Errorf("%d identification rows for file 103, want 1", rows)
	}
	ev, err := v.st.Q().ListEvidence(v.ctx, a.Ident.ID)
	v.must(err)
	found := false
	for _, e := range ev {
		if e.Kind == "folder_consensus" {
			found = true
			for _, want := range []string{`"identified":20`, `"with_library_links":21`, `"links_agree":20`, `"links_disagree":1`, `"files":21`} {
				if !strings.Contains(e.Detail, want) {
					t.Errorf("evidence lacks %s: %s", want, e.Detail)
				}
			}
		}
	}
	if !found {
		t.Error("no folder_consensus evidence was stored")
	}
	findings, err := v.st.Q().ListOpenSourceFindings(v.ctx)
	v.must(err)
	if len(findings) != 1 || findings[0].Kind != "wrong_link" || findings[0].AssetID != a.ID ||
		findings[0].Claimed != `[{"aid":239,"kind":"R","number":3}]` || findings[0].Actual != `[{"aid":239,"kind":"R","number":103}]` {
		t.Fatalf("findings: %+v", findings)
	}

	// Unchanged tree: nothing is written, by a scan or by a forced rerun.
	before := v.dump()
	v.now = v.now.Add(time.Hour)
	if rep2 := v.run(); rep2.Changed() || rep2.Events != 0 || rep2.Identify.Considered != 0 {
		t.Errorf("second run: %+v", rep2.Identify)
	}
	st, err := v.e.Reidentify(v.ctx)
	v.must(err)
	if st.Considered != 21 || st.Unchanged != 21 || st.Created != 0 {
		t.Errorf("reidentify: %+v", st)
	}
	if v.dump() != before {
		t.Error("an unchanged tree changed state")
	}

	// The rule is switched off: the claim is withdrawn.
	v.must(v.st.SetSetting(v.ctx, SettingFolderMinFiles, 0))
	st, err = v.e.Reidentify(v.ctx)
	v.must(err)
	a = v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if st.Created != 1 || a.Ident.Status != "review" || a.Ident.Reason != "positional_conflict" || len(a.Eps) != 0 {
		t.Fatalf("with the rule off: %+v, %+v", st, a.Ident)
	}
	if findings, _ := v.st.Q().ListOpenSourceFindings(v.ctx); len(findings) != 0 {
		t.Errorf("the finding stayed open: %+v", findings)
	}
	// A higher floor than the folder has leaves it in review; the default
	// brings the claim back, through the pass that looks at reviews on
	// record even when the scan itself has nothing to identify.
	v.must(v.st.SetSetting(v.ctx, SettingFolderMinFiles, 50))
	if rep := v.run(); rep.Identify.Created != 0 {
		t.Errorf("a floor of 50 files: %+v", rep.Identify)
	}
	v.must(v.st.SetSetting(v.ctx, SettingFolderMinFiles, 8))
	rep = v.run()
	a = v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if rep.Identify.Created != 1 || a.Ident.Reason != "folder_consensus" || strings.Join(a.Eps, ",") != "103" {
		t.Fatalf("back on: %+v, %+v", rep.Identify, a.Ident)
	}
	if vs := v.mem.Violations(); len(vs) > 0 {
		t.Errorf("content access: %v", vs)
	}
}

// TestFolderConsensusIsWithdrawn: when the files that carried the consensus
// leave the library, the claim that rested on them goes back to review.
func TestFolderConsensusIsWithdrawn(t *testing.T) {
	v := newEnv(t)
	folderLibrary(v)
	v.run()
	if a := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"); a.Ident.Reason != "folder_consensus" {
		t.Fatalf("file 103: %+v", a.Ident)
	}
	// Fifteen of the twenty agreeing files change their mind: their links
	// now point at the files under another episode, so the folder's files
	// no longer agree with their links.
	for n := 1; n <= 15; n++ {
		old := fmt.Sprintf("%s/%s/Season 01/Naruto (2002) - S01E%02d - %03d - Right [DVD v4]-JySzE.mkv", libRoot, show, n, n)
		v.must(v.mem.Remove(old))
		v.must(v.mem.AddSymlink(fmt.Sprintf("%s/%s/Season 01/Naruto (2002) - S01E%02d - %03d - Moved [DVD v4]-JySzE.mkv", libRoot, show, n+20, n+20), fmt.Sprintf(jyszeFile, n)))
	}
	v.now = v.now.Add(time.Hour)
	v.run()
	a := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if a.Ident.Status != "review" || a.Ident.Reason != "positional_conflict" {
		t.Fatalf("file 103 after the folder stopped agreeing: %+v", a.Ident)
	}
}
