package importer

import (
	"errors"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/store/db"
)

// TestManualImport previews files of a release folder without recording
// anything, then records them with the episodes a person chose as manual
// decisions, and refuses a file in a reference library.
func TestManualImport(t *testing.T) {
	v := newEnv(t)
	if _, err := v.st.Q().InsertStorageRoot(v.ctx, db.InsertStorageRootParams{Name: "shelf", Kind: RootReference, Path: "/shelf", MediaPath: "/shelf", CreatedAt: v.st.Now()}); err != nil {
		t.Fatal(err)
	}
	one := release + "/Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	two := release + "/Naruto.002.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	files := []AcquiredFile{{Path: one, Size: 1001}, {Path: two, Size: 1002}}

	before := v.dump()
	prev, err := v.e.Preview(v.ctx, files)
	v.must(err)
	if v.dump() != before {
		t.Fatal("a preview wrote to the store")
	}
	if len(prev) != 2 || prev[0].Root != "debrid" || !strings.HasPrefix(prev[0].Rel, "__all__/Naruto.v4") || prev[0].AssetID != 0 || prev[0].Current != "" {
		t.Fatalf("preview: %+v", prev)
	}
	if prev[0].Result.Status == "" || prev[0].Result.Summary == "" {
		t.Errorf("preview without a result: %+v", prev[0].Result)
	}

	got, err := v.e.ImportManual(v.ctx, []ManualFile{
		{Path: one, Size: 1001, Refs: []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 1}}},
		{Path: two, Size: 1002, Refs: []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 2}}},
	}, "imported by hand")
	v.must(err)
	if len(got) != 2 || !got[0].New || got[0].Path != one {
		t.Fatalf("import: %+v", got)
	}
	a := v.asset("Naruto.002.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if a.Ident.Status != "confirmed" || a.Ident.Manual != 1 || strings.Join(a.Eps, ",") != "2" || a.Size != 1002 || a.AcquisitionID.Valid {
		t.Fatalf("asset: %+v eps %v", a.MediaAsset, a.Eps)
	}

	// A second preview sees the recorded asset and the decision on it.
	prev, err = v.e.Preview(v.ctx, files[:1])
	v.must(err)
	if prev[0].AssetID == 0 || prev[0].Current != "confirmed" || !prev[0].Manual {
		t.Errorf("preview of a recorded file: %+v", prev[0])
	}
	// A scan keeps the decision.
	st, err := v.e.Reidentify(v.ctx)
	v.must(err)
	if st.ManualKept != 2 {
		t.Errorf("reidentify: %+v", st)
	}
	// Importing again changes the episodes and adds no asset.
	got, err = v.e.ImportManual(v.ctx, []ManualFile{{Path: two, Size: 1002, Refs: []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 3}}}}, "")
	v.must(err)
	if got[0].New || strings.Join(v.asset("Naruto.002.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv").Eps, ",") != "3" {
		t.Errorf("second import: %+v", got)
	}

	for name, c := range map[string]struct {
		files []ManualFile
		want  error
	}{
		"reference": {[]ManualFile{{Path: "/shelf/Show/ep.mkv", Size: 1, Refs: []domain.EpisodeRef{{AID: 239, Kind: "R", Number: 1}}}}, ErrReferenceTarget},
		"unmapped":  {[]ManualFile{{Path: "/elsewhere/ep.mkv", Size: 1, Refs: []domain.EpisodeRef{{AID: 239, Kind: "R", Number: 1}}}}, ErrUnmappedTarget},
	} {
		if _, err := v.e.ImportManual(v.ctx, c.files, ""); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := v.e.Preview(v.ctx, []AcquiredFile{{Path: "/shelf/Show/ep.mkv", Size: 1}}); !errors.Is(err, ErrReferenceTarget) {
		t.Errorf("preview in a reference library: %v", err)
	}
	if _, err := v.e.ImportManual(v.ctx, []ManualFile{{Path: one, Size: 1001}}, ""); err == nil {
		t.Error("a file without an episode was imported")
	}
	if got := v.mem.Violations(); len(got) != 0 {
		t.Fatalf("content access: %v", got)
	}
}
