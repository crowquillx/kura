package importer

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/store/db"
)

const (
	hashedED2K = "0123456789ABCDEF0123456789ABCDEF"
	hashedSize = int64(400_000_000)
)

var hashedPath = obfRelease + "/" + obfFile(1)

// importHashed imports one file whose names do not say which episode it is,
// and for which a catalogue lists an ED2K.
func (v *env) importHashed() AcquiredAsset {
	v.t.Helper()
	rep := v.acquired(obfRelease, map[string]int64{obfFile(1): hashedSize}, AcquiredInput{Context: &identify.Context{AID: 239, Wanted: naruto(5, 6)},
		Manifest: func(name string, size int64) []identify.ManifestEntry {
			return []identify.ManifestEntry{{Provider: "animetosho", Name: name, Size: size, ED2K: hashedED2K}}
		}})
	if len(rep.Assets) != 1 {
		v.t.Fatalf("report %+v", rep)
	}
	return rep.Assets[0]
}

// findRecord stores what AniDB said about that ED2K and size: episode 5.
func (v *env) findRecord() {
	v.t.Helper()
	now := v.st.Now()
	_, err := v.st.Q().InsertAniDBFileLookup(v.ctx, db.InsertAniDBFileLookupParams{Ed2k: hashedED2K, Size: hashedSize, CreatedAt: now, UpdatedAt: now})
	v.must(err)
	match, err := json.Marshal(identify.ExternalMatch{Provider: "anidb-udp", FID: 9900001, ED2K: hashedED2K, Size: hashedSize, Refs: naruto(5)})
	v.must(err)
	v.must(v.st.Q().SetAniDBFileLookupFound(v.ctx, db.SetAniDBFileLookupFoundParams{Now: sql.NullString{String: now, Valid: true},
		Fid: sql.NullInt64{Int64: 9900001, Valid: true}, Record: "{}", Match: string(match), Ed2k: hashedED2K, Size: hashedSize}))
}

// TestFileRecordReachesEverySession: an operation on a few files loads the
// AniDB file records itself. One that does not would lose the evidence
// without an error, and the file would wait in review.
func TestFileRecordReachesEverySession(t *testing.T) {
	t.Run("without a record the names settle nothing", func(t *testing.T) {
		if a := newEnv(t).importHashed(); a.Status != identify.StatusReview {
			t.Fatalf("%+v: the cases below prove nothing", a)
		}
	})
	t.Run("ImportAcquired", func(t *testing.T) {
		v := newEnv(t)
		v.findRecord()
		if a := v.importHashed(); a.Status != identify.StatusAuto || !reflect.DeepEqual(a.Refs, naruto(5)) {
			t.Errorf("%+v, want episode 5 from the file record", a)
		}
	})
	t.Run("Preview", func(t *testing.T) {
		v := newEnv(t)
		v.importHashed()
		v.findRecord()
		out, err := v.e.Preview(v.ctx, []AcquiredFile{{Path: hashedPath, Size: hashedSize}})
		v.must(err)
		if len(out) != 1 || out[0].Result.Status != identify.StatusAuto || !reflect.DeepEqual(out[0].Result.Refs, naruto(5)) {
			t.Errorf("%+v, want episode 5 from the file record", out)
		}
	})
	t.Run("Reopen", func(t *testing.T) {
		v := newEnv(t)
		a := v.importHashed()
		v.must(v.e.Confirm(v.ctx, a.AssetID, naruto(7), ""))
		v.findRecord()
		v.must(v.e.Reopen(v.ctx, a.AssetID, ""))
		// The record settles the file, so it is held for the person.
		got := v.asset(obfFile(1))
		if got.Ident.Status != identify.StatusReview || got.Ident.Manual != 1 || got.Ident.Reason != ReasonReopened {
			t.Errorf("status %s, manual %d, reason %s: want what the file record says, held for the person", got.Ident.Status, got.Ident.Manual, got.Ident.Reason)
		}
	})
}

// TestImportAcquiredFolderConsensus: an acquired file that a library link
// contradicts is judged by the recorded files of its release folder.
func TestImportAcquiredFolderConsensus(t *testing.T) {
	v := newEnv(t)
	folderLibrary(v)
	v.must(v.st.SetSetting(v.ctx, SettingFolderMinFiles, 0)) // the scan leaves the conflict
	v.run()
	file := fmt.Sprintf(jyszeFile, 103)
	if got := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"); got.Ident.Reason != identify.ReasonPositionalConflict {
		t.Fatalf("after the scan: %+v", got.Ident)
	}
	v.must(v.st.SetSetting(v.ctx, SettingFolderMinFiles, 8))
	rep, err := v.e.ImportAcquired(v.ctx, AcquiredInput{Files: []AcquiredFile{{Path: file, Size: 1103}}})
	v.must(err)
	if a := rep.Assets[0]; a.Status != identify.StatusAuto || a.Reason != identify.ReasonFolderConsensus || !reflect.DeepEqual(a.Refs, naruto(103)) {
		t.Errorf("%+v, want episode 103 by the folder", a)
	}
}
