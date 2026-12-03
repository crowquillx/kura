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

func byPath(rep AcquiredReport) map[string]AcquiredAsset {
	out := map[string]AcquiredAsset{}
	for _, a := range rep.Assets {
		out[path.Base(a.Path)] = a
	}
	return out
}

// TestImportAcquiredObfuscatedPackBySize: obfuscated files of a pack take the
// names of the catalogue's files of the same exact size, one-to-one only.
func TestImportAcquiredObfuscatedPackBySize(t *testing.T) {
	const dir = mountRoot + "/__all__/[Group] Naruto (001-004) (480p)"
	catalogue := func(n int) string { return fmt.Sprintf("[Group] Naruto - %03d (480p) [ABCD123%d].mkv", n, n) }
	sizes := map[int64][]string{
		1001: {catalogue(1)},
		1002: {catalogue(2)},
		1003: {catalogue(3)},
		1004: {catalogue(4), "[Other] Naruto - 004 (480p).mkv"}, // one size, two names
	}
	type want struct {
		status string
		refs   []domain.EpisodeRef
	}
	cases := []struct {
		name  string
		files map[string]int64
		want  map[string]want
		asked []int64 // sizes BySize was asked about
	}{
		{name: "unique sizes are matched",
			files: map[string]int64{obfFile(1): 1001, obfFile(2): 1002, obfFile(3): 1003},
			want: map[string]want{obfFile(1): {identify.StatusAuto, naruto(1)}, obfFile(2): {identify.StatusAuto, naruto(2)},
				obfFile(3): {identify.StatusAuto, naruto(3)}},
			asked: []int64{1001, 1002, 1003}},
		{name: "two files of one size match nothing",
			files: map[string]int64{obfFile(1): 1001, obfFile(2): 1002, obfFile(3): 1002},
			want: map[string]want{obfFile(1): {identify.StatusAuto, naruto(1)}, obfFile(2): {identify.StatusReview, nil},
				obfFile(3): {identify.StatusReview, nil}},
			asked: []int64{1001}},
		{name: "one size with two catalogue names matches nothing",
			files: map[string]int64{obfFile(1): 1001, obfFile(4): 1004},
			want:  map[string]want{obfFile(1): {identify.StatusAuto, naruto(1)}, obfFile(4): {identify.StatusReview, nil}},
			asked: []int64{1001, 1004}},
		{name: "a readable name keeps the name-and-size rule",
			files: map[string]int64{"[Group] Naruto - 002 (480p).mkv": 1002, obfFile(1): 1001},
			want: map[string]want{"[Group] Naruto - 002 (480p).mkv": {identify.StatusAuto, naruto(2)},
				obfFile(1): {identify.StatusAuto, naruto(1)}},
			asked: []int64{1001}},
		{name: "a readable file of the same size blocks the match",
			files: map[string]int64{"[Group] Naruto - 002 (480p).mkv": 1002, obfFile(2): 1002},
			want: map[string]want{"[Group] Naruto - 002 (480p).mkv": {identify.StatusAuto, naruto(2)},
				obfFile(2): {identify.StatusReview, nil}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := newEnv(t)
			var asked []int64
			in := AcquiredInput{Context: &identify.Context{AID: 239, Wanted: naruto(1, 2, 3, 4)},
				Manifest: func(name string, size int64) []identify.ManifestEntry { return nil },
				BySize: func(size int64) []identify.ManifestEntry {
					asked = append(asked, size)
					var out []identify.ManifestEntry
					for _, n := range sizes[size] {
						out = append(out, identify.ManifestEntry{Provider: "seadex", Name: "Naruto/" + n, Size: size, AIDs: []int{239}})
					}
					// An index lists the same file again, with its hash.
					if size == 1001 {
						out = append(out, identify.ManifestEntry{Provider: "animetosho", Name: catalogue(1), Size: size, ED2K: "00112233445566778899AABBCCDDEEFF"})
					}
					return out
				}}
			got := byPath(v.acquired(dir, c.files, in))
			for name, w := range c.want {
				a := got[name]
				if a.Status != w.status || !reflect.DeepEqual(a.Refs, w.refs) {
					t.Errorf("%s: status %q reason %q refs %v, want %q %v", name, a.Status, a.Reason, a.Refs, w.status, w.refs)
				}
				h := DecodeHints(v.asset(name).IdentHints)
				matched := len(h.Manifest) > 0 && h.Manifest[0].MatchedBy == identify.MatchedBySize
				if isObf := strings.HasSuffix(name, ".mkv") && !strings.HasPrefix(name, "["); isObf && matched != (w.status == identify.StatusAuto) {
					t.Errorf("%s: stored manifest %+v", name, h.Manifest)
				}
				if w.status == identify.StatusAuto && strings.HasPrefix(name, "[") && matched {
					t.Errorf("%s: a readable name got a size match", name)
				}
			}
			if c.asked != nil {
				slices.Sort(asked)
				if !reflect.DeepEqual(asked, c.asked) {
					t.Errorf("BySize asked about %v, want %v", asked, c.asked)
				}
			}
			// The hash from the index is stored for the AniDB file lookup;
			// the claim is not verified by it.
			if a, ok := c.want[obfFile(1)]; ok && a.status == identify.StatusAuto {
				av := v.asset(obfFile(1))
				h := DecodeHints(av.IdentHints)
				if len(h.Manifest) != 2 || h.Manifest[1].ED2K == "" || av.Ident.Tier != string(domain.TierInferred) || av.Ident.Confidence != identify.ConfManifestSize {
					t.Errorf("file 1: tier %q confidence %.2f hints %+v", av.Ident.Tier, av.Ident.Confidence, h.Manifest)
				}
			}
			// Re-identification from the stored hints changes nothing.
			st, err := v.e.Reidentify(v.ctx)
			v.must(err)
			if st.Created != 0 {
				t.Errorf("re-identification created %d identifications: %+v", st.Created, st)
			}
		})
	}
}
