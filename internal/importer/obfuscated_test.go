package importer

import (
	"fmt"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
)

// A usenet release as Decypharr delivers it: the folder is the release name
// Kura gave as nzbname, the files inside have scrambled names.
const obfRelease = mountRoot + "/__all__/[Group] Naruto - 005 (480p)"

func obfFile(n int) string { return fmt.Sprintf("%032x.mkv", 0x5f4dcc3b5aa765d6+n) }

func naruto(nums ...int) []domain.EpisodeRef {
	var out []domain.EpisodeRef
	for _, n := range nums {
		out = append(out, domain.EpisodeRef{AID: 239, Kind: domain.KindRegular, Number: n})
	}
	return out
}

func (v *env) acquired(dir string, files map[string]int64, in AcquiredInput) AcquiredReport {
	v.t.Helper()
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names) // a fixed order: the report follows the input
	for _, n := range names {
		p := dir + "/" + n
		if _, err := v.mem.Lstat(v.ctx, p); err != nil {
			v.must(v.mem.AddFile(p, files[n]))
		}
		in.Files = append(in.Files, AcquiredFile{Path: p, Size: files[n]})
	}
	rep, err := v.e.ImportAcquired(v.ctx, in)
	v.must(err)
	if got := v.mem.Violations(); len(got) != 0 {
		v.t.Fatalf("content access: %v", got)
	}
	return rep
}

// TestImportAcquiredObfuscatedSingleFile: the only video file of a grab for
// one episode takes that episode when its name gives none, and a
// re-identification from the stored hints reaches the same claim.
func TestImportAcquiredObfuscatedSingleFile(t *testing.T) {
	cases := []struct {
		name   string
		files  map[string]int64
		wanted []domain.EpisodeRef
		status string
		refs   []domain.EpisodeRef
	}{
		{name: "one file, one episode", files: map[string]int64{obfFile(1): 400_000_000}, wanted: naruto(5), status: identify.StatusAuto, refs: naruto(5)},
		{name: "two files, one episode", files: map[string]int64{obfFile(1): 400_000_000, obfFile(2): 400_000_001}, wanted: naruto(5), status: identify.StatusReview},
		{name: "one file, two episodes", files: map[string]int64{obfFile(1): 400_000_000}, wanted: naruto(5, 6), status: identify.StatusReview},
		{name: "a readable name keeps its own number", files: map[string]int64{"[Group] Naruto - 007 (480p).mkv": 400_000_000}, wanted: naruto(5),
			status: identify.StatusAuto, refs: naruto(7)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := newEnv(t)
			rep := v.acquired(obfRelease, c.files, AcquiredInput{Context: &identify.Context{AID: 239, Wanted: c.wanted}})
			if len(rep.Assets) != len(c.files) {
				t.Fatalf("report %+v", rep)
			}
			for _, a := range rep.Assets {
				if a.Status != c.status || (c.refs != nil && !reflect.DeepEqual(a.Refs, c.refs)) {
					t.Fatalf("%s: status %q reason %q refs %v, want %q %v", a.Path, a.Status, a.Reason, a.Refs, c.status, c.refs)
				}
				if c.status == identify.StatusAuto && !strings.HasPrefix(path.Base(a.Path), "[") && a.Confidence != identify.ConfGrab {
					t.Errorf("confidence %.2f, want %.2f", a.Confidence, identify.ConfGrab)
				}
			}
			first := v.asset(path.Base(rep.Assets[0].Path))
			if h := DecodeHints(first.IdentHints); h.GrabFiles != len(c.files) {
				t.Errorf("stored hints %s", first.IdentHints)
			}
			if c.status != identify.StatusAuto {
				return
			}
			// The stored hints are enough: a re-identification of the
			// whole library reaches the same claim and stores nothing new.
			st, err := v.e.Reidentify(v.ctx)
			v.must(err)
			again := v.asset(path.Base(rep.Assets[0].Path))
			if st.Created != 0 || again.Ident.ID != first.Ident.ID || again.Ident.Status != identify.StatusAuto || !reflect.DeepEqual(again.Eps, first.Eps) {
				t.Fatalf("re-identification changed the claim: %+v %+v -> %+v", st, first.Ident, again.Ident)
			}
			// A stricter threshold reaches it too, as a review: the claim
			// rests on the stored hints and nothing else.
			v.must(v.st.SetSetting(v.ctx, SettingAutoThreshold, 0.99))
			if _, err := v.e.Reidentify(v.ctx); err != nil {
				t.Fatal(err)
			}
			if a := v.asset(path.Base(rep.Assets[0].Path)); a.Ident.Status != identify.StatusReview || a.Ident.Reason != identify.ReasonBelowThreshold {
				t.Errorf("under a stricter threshold: %+v", a.Ident)
			}
		})
	}
}
