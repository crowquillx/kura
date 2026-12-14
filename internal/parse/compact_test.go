package parse

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestCompactRoundTrip: for every name of the corpus, the compact form
// expands to the result it was made from, and is smaller than the full
// rendering.
func TestCompactRoundTrip(t *testing.T) {
	names := []string{
		"[SubsPlease] Sousou no Frieren - 01v2 (1080p) [ABCD1234].mkv",
		"Show (2020) [tvdbid-123]/Season 01/Show (2020) - S01E01E02 - 001-002 - Title [Bluray-1080p Remux][DTS-HD MA 5.1][x265 10bit]-Group.mkv",
		"[Group] Title S2 - 03.5 [BD 1920x1080 HEVC FLAC Dual Audio] [Multi-Subs].mkv",
		"Movie.2019.2160p.UHD.BluRay.REMUX.HDR.HEVC.TrueHD.7.1.Atmos-GRP.mkv",
		"",
	}
	for _, c := range loadCorpus(t) {
		names = append(names, c.Input)
	}
	var full, compact int
	for _, name := range names {
		want := ParsePath(name)
		want.Tokens = nil
		for _, known := range []string{name, "", "another name"} {
			text := want.Compact(known)
			if !json.Valid([]byte(text)) {
				t.Fatalf("%q: not JSON: %s", name, text)
			}
			got, err := Expand(text, known)
			if err != nil {
				t.Fatalf("%q: %v", name, err)
			}
			if known != name {
				// The raw name was kept, or there is none to keep.
				got.Raw = want.Raw
			}
			if !equalResults(got, want) {
				t.Errorf("%q (known %q):\n got  %+v\n want %+v\n text %s", name, known, got, want, text)
			}
		}
		b, _ := json.Marshal(want)
		full += len(b)
		compact += len(want.Compact(name))
	}
	if compact*2 > full {
		t.Errorf("compact form is %d bytes against %d: less than half was saved", compact, full)
	}
	t.Logf("%d names: %d bytes in full, %d compact (%.0f%%)", len(names), full, compact, 100*float64(compact)/float64(full))
	// An old row, stored in full, reads the same.
	old := ParsePath(names[0])
	old.Tokens = nil
	b, _ := json.Marshal(old)
	if got, err := Expand(string(b), "ignored"); err != nil || !equalResults(got, old) {
		t.Errorf("a full rendering: %+v %v", got, err)
	}
	if _, err := Expand("{", ""); err == nil {
		t.Error("broken JSON was accepted")
	}
}

// equalResults compares two results as a reader sees them: a nil list and
// an empty list are the same.
func equalResults(a, b Result) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	var ma, mb map[string]any
	_ = json.Unmarshal(ja, &ma)
	_ = json.Unmarshal(jb, &mb)
	norm := func(m map[string]any) {
		for k, v := range m {
			switch x := v.(type) {
			case nil:
				delete(m, k)
			case []any:
				if len(x) == 0 {
					delete(m, k)
				}
			case map[string]any:
				if len(x) == 0 {
					delete(m, k)
				}
			}
		}
	}
	norm(ma)
	norm(mb)
	return reflect.DeepEqual(ma, mb)
}
