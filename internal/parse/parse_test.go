package parse

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

type corpusCase struct {
	Input string         `json:"input"`
	Path  bool           `json:"path"` // parse with ParsePath instead of Parse
	Want  map[string]any `json:"want"`
}

func loadCorpus(t testing.TB) []corpusCase {
	t.Helper()
	data, err := os.ReadFile("testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []corpusCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func run(c corpusCase) Result {
	if c.Path {
		return ParsePath(c.Input)
	}
	return Parse(c.Input)
}

// asMap turns a Result into the generic JSON form the corpus is written in.
func asMap(t testing.TB, r Result) map[string]any {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// subset reports whether got matches want. Objects are compared only on the
// keys want names; arrays must have equal length; null, [] and {} are equal.
func subset(want, got any) bool {
	if empty(want) && empty(got) {
		return true
	}
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for k, wv := range w {
			if !subset(wv, g[k]) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !subset(w[i], g[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(want, got)
}

func TestCorpus(t *testing.T) {
	cases := loadCorpus(t)
	if len(cases) < 300 {
		t.Errorf("corpus has %d cases, want at least 300", len(cases))
	}
	known := asMap(t, Result{})
	seen := map[string]bool{}
	for i, c := range cases {
		if seen[c.Input] {
			t.Errorf("case %d: duplicate input %q", i, c.Input)
		}
		seen[c.Input] = true
		if len(c.Want) == 0 {
			t.Errorf("case %d (%q): asserts nothing", i, c.Input)
		}
		got := asMap(t, run(c))
		keys := make([]string, 0, len(c.Want))
		for k := range c.Want {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if _, ok := known[k]; !ok {
				t.Errorf("case %d (%q): unknown field %q", i, c.Input, k)
				continue
			}
			if !subset(c.Want[k], got[k]) {
				w, _ := json.Marshal(c.Want[k])
				g, _ := json.Marshal(got[k])
				t.Errorf("case %d: %q\n\t%s: want %s\n\t%*s  got %s", i, c.Input, k, w, len(k), "", g)
			}
		}
	}
}

// checkInvariants verifies properties that hold for every input.
func checkInvariants(t testing.TB, in string, r Result) {
	t.Helper()
	if r.Raw != in {
		t.Fatalf("%q: Raw = %q", in, r.Raw)
	}
	for _, tk := range r.Tokens {
		if tk.Start < 0 || tk.End > len(in) || tk.Start > tk.End {
			t.Fatalf("%q: token %+v out of range", in, tk)
		}
		if in[tk.Start:tk.End] != tk.Text {
			t.Fatalf("%q: token %+v does not match its span %q", in, tk, in[tk.Start:tk.End])
		}
		if tk.Rule == "" || tk.Class == "" {
			t.Fatalf("%q: token %+v lacks a rule or class", in, tk)
		}
	}
	for _, e := range append(append([]Episode{}, r.Episodes...), r.AltEpisodes...) {
		if e.End < e.Start || e.Marker == "" || e.Width < 1 {
			t.Fatalf("%q: bad episode %+v", in, e)
		}
	}
	if r.Ambiguous != (len(r.Ambiguities) > 0) {
		t.Fatalf("%q: Ambiguous flag disagrees with Ambiguities", in)
	}
}

func TestInvariantsAndDeterminism(t *testing.T) {
	for _, c := range loadCorpus(t) {
		a, b := run(c), run(c)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%q: two runs differ", c.Input)
		}
		checkInvariants(t, c.Input, a)
	}
}

func TestNormalizeTitle(t *testing.T) {
	for _, c := range [][2]string{
		{"Sousou no Frieren", "sousou no frieren"},
		{"  Re:ZERO -Starting Life in Another World-  ", "re zero starting life in another world"},
		{"Steins;Gate 0", "steins gate 0"},
		{"Dr. STONE", "dr stone"},
		{"Kaiju No. 8", "kaiju no 8"},
		{"22/7", "22 7"},
		{"Spy x Family", "spy x family"},
		{"SPY×FAMILY", "spy family"},
		{"Bocchi the Rock!", "bocchi the rock"},
		{"Kaguya-sama: Love Is War", "kaguya sama love is war"},
		{"Blue Lock 2nd Season", "blue lock 2nd season"},
		{"Blue Lock Season 2", "blue lock season 2"},
		{"Panty & Stocking with Garterbelt", "panty and stocking with garterbelt"},
		{"Panty and Stocking with Garterbelt", "panty and stocking with garterbelt"},
		{"Rock&Roll", "rock and roll"},
		{"Don't Toy with Me, Miss Nagatoro", "dont toy with me miss nagatoro"},
		{"Shōjo Kakumei Utena", "shojo kakumei utena"},
		{"Pokémon", "pokemon"},
		{"Ｆａｔｅ／ｓｔａｙ　ｎｉｇｈｔ", "fate stay night"},
		{"葬送のフリーレン", "葬送のフリーレン"},
		{"【推しの子】", "推しの子"},
		{"86 EIGHTY-SIX", "86 eighty six"},
		{"", ""},
		{"!!!", ""},
	} {
		if got := NormalizeTitle(c[0]); got != c[1] {
			t.Errorf("NormalizeTitle(%q) = %q, want %q", c[0], got, c[1])
		}
		if once := NormalizeTitle(c[0]); NormalizeTitle(once) != once {
			t.Errorf("NormalizeTitle is not idempotent on %q", c[0])
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, c := range loadCorpus(f) {
		f.Add(c.Input)
	}
	f.Add("[[[(((【「")
	f.Add("]]] - 01 - .mkv")
	f.Add("\xff\xfe[\x00] - 5.5v2 (")
	f.Fuzz(func(t *testing.T, in string) {
		start := time.Now()
		defer func() {
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("input of %d bytes took %v", len(in), d)
			}
		}()
		a := Parse(in)
		checkInvariants(t, in, a)
		if b := Parse(in); !reflect.DeepEqual(a, b) {
			t.Fatalf("%q: two runs differ", in)
		}
		p := ParsePath(in)
		checkInvariants(t, in, p)
		_ = NormalizeTitle(in)
	})
}

// brief renders the non-empty fields of a Result on one line.
func brief(r Result) string {
	data, _ := json.Marshal(r)
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	delete(m, "tokens")
	delete(m, "raw")
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if empty(v) || v == "" || v == false || v == float64(0) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		v, _ := json.Marshal(m[k])
		fmt.Fprintf(&sb, " %s=%s", k, v)
	}
	return sb.String()
}

// TestDump prints the parse of every line of the file named by
// KURA_PARSE_DUMP. Lines containing "/" go through ParsePath. It is a
// debugging aid and is skipped by default.
func TestDump(t *testing.T) {
	name := os.Getenv("KURA_PARSE_DUMP")
	if name == "" {
		t.Skip("set KURA_PARSE_DUMP to a file of names")
	}
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		var r Result
		if strings.Contains(line, "/") {
			r = ParsePath(line)
		} else {
			r = Parse(line)
		}
		fmt.Printf("%s\n   %s\n", line, brief(r))
	}
}

// TestLocal runs the parser over a private tab-separated file of
// "library link path<TAB>target path" lines named by KURA_PARSE_LOCAL and
// prints statistics. With KURA_PARSE_LOCAL_VERBOSE set it prints every parse.
func TestLocal(t *testing.T) {
	name := os.Getenv("KURA_PARSE_LOCAL")
	if name == "" {
		t.Skip("set KURA_PARSE_LOCAL to the links file")
	}
	verbose := os.Getenv("KURA_PARSE_LOCAL_VERBOSE") != ""
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var lines, noTitle, noEpisode, linkFail, disagree, neither int
	for sc.Scan() {
		link, target, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			continue
		}
		lines++
		if i := strings.Index(target, "/__all__/"); i >= 0 {
			target = target[i+len("/__all__/"):]
		}
		link = strings.TrimPrefix(link, "anime/")
		lr, tr := ParsePath(link), ParsePath(target)
		checkInvariants(t, link, lr)
		checkInvariants(t, target, tr)
		if verbose {
			fmt.Printf("L %s\n   %s\nT %s\n   %s\n", link, brief(lr), target, brief(tr))
		}
		if lr.Title == "" || len(lr.Episodes) == 0 || !lr.HasSeason {
			linkFail++
			fmt.Printf("LINK FAIL %s\n   %s\n", link, brief(lr))
		}
		bad := false
		if tr.Title == "" {
			noTitle++
			bad = true
		}
		if len(tr.Episodes) == 0 && tr.EpisodeKind == "" {
			noEpisode++
			bad = true
		}
		if bad {
			fmt.Printf("TARGET FAIL %s\n   %s\n", target, brief(tr))
			continue
		}
		if len(lr.Episodes) == 0 || len(tr.Episodes) == 0 {
			continue
		}
		le, te := lr.Episodes[0], tr.Episodes[0]
		if le.Start == te.Start && (!tr.HasSeason || tr.Season == lr.Season) {
			continue
		}
		disagree++
		// The link also carries an absolute number ("S02E01 - 036"). A target
		// that matches neither numbering is a wrong link, not a renumbering.
		abs := -1
		if len(lr.AltEpisodes) > 0 {
			abs = lr.AltEpisodes[0].Start
		}
		kind := "RENUMBERED"
		if te.Start != abs || tr.HasSeason {
			neither++
			kind = "NEITHER"
		}
		fmt.Printf("DISAGREE %s link S%02dE%02d abs=%d target season=%d/%v ep=%d(%s)\n   L %s\n   T %s\n",
			kind, lr.Season, le.Start, abs, tr.Season, tr.HasSeason, te.Start, te.Marker, link, target)
	}
	fmt.Printf("neither=%d\n", neither)
	fmt.Printf("lines=%d target_no_title=%d target_no_episode=%d link_fail=%d disagree=%d\n", lines, noTitle, noEpisode, linkFail, disagree)
}
