package quality

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dlclark/regexp2"
	"github.com/dlclark/regexp2/syntax"

	"github.com/crowquillx/kura/internal/testfakes"
)

func TestArrLiterals(t *testing.T) {
	cases := []struct {
		pattern string
		want    []string // nil: the pattern is always run
	}{
		{`\b(DemiHuman)\b`, []string{"demihuman"}},
		{`\[sam\]|-sam\b`, []string{"-sam", "[sam]"}},
		{`(?<!Not)-Vodes\b`, []string{"-vodes"}},
		{`\b(Rip[ .-]?Time)\b`, []string{"time"}},
		{`^anne[ ._-]+of[ ._-]+green.*-(EGEN)\b`, []string{"green"}},
		{`\bScrubs\b(?!.*-(BoOk|DEFiANCE)).*`, []string{"scrubs"}},

		// Whatever may be absent is not required.
		{`(Subs)?`, nil},
		{`(Subs)*`, nil},
		{`(Subs){0,3}?`, nil},
		{`k*`, nil},
		{`(?!Subs)`, nil},
		{`(?<!Subs)`, nil},
		{`Subs|\d+`, nil},
		{`Subs|`, nil},
		{`(No)?x265`, []string{"x265"}},
		{`(a)?(?(1)long|no)`, []string{"long", "no"}},
		{`(?(?=x)long|\d)`, nil},

		// What has to be there at least once is.
		{`(Subs)+`, []string{"subs"}},
		{`(Subs){2,}?`, []string{"subs"}},
		{`k{3}`, []string{"k"}},
		{`(?=.*Subs)`, []string{"subs"}},
		{`(?<=Subs)\d`, []string{"subs"}},
		{`(?>Subs)x?`, []string{"subs"}},
		{`(Subs)\1`, []string{"subs"}},

		// Classes are not read; the literals beside them are.
		{`[ab]`, nil},
		{`\w+\s.`, nil},
		{`[^k]long`, []string{"long"}},

		// Options and escapes are what the engine made of them.
		{`(?x) S u b s # Note`, []string{"subs"}},
		{`(?-i)SuBs`, []string{"subs"}},
		{`\x53\u0075bs`, []string{"subs"}},
		{`(?#Note)Subs`, []string{"subs"}},
		{`(?<open`, nil},
	}
	for _, tc := range cases {
		got := arrLiterals(tc.pattern, regexp2.IgnoreCase)
		slices.Sort(got)
		if !slices.Equal(got, tc.want) || (got == nil) != (tc.want == nil) {
			t.Errorf("%s: %q, want %q", tc.pattern, got, tc.want)
		}
	}
}

// TestArrLiteralsUnknownInstruction: a program that holds anything new is
// not analysed.
func TestArrLiteralsUnknownInstruction(t *testing.T) {
	for _, op := range []int{syntax.Prune, 43, syntax.Back | syntax.One} {
		if _, ok := arrProgram(&syntax.Code{Codes: []int{int(syntax.Lazybranch), 4, op, 0, syntax.Stop}}); ok {
			t.Errorf("instruction %d was accepted", op)
		}
	}
}

// TestArrLiteralsRepeatedZeroTimes: text that is repeated zero times is not
// required, as a pattern and as the instruction of a compiled program.
func TestArrLiteralsRepeatedZeroTimes(t *testing.T) {
	for _, p := range []string{`k{0}`, `(Subs){0}`, `(?:Subs){0,0}\d`} {
		if got := arrLiterals(p, regexp2.IgnoreCase); got != nil {
			t.Errorf("%s: %q is required", p, got)
		}
	}
	for count, want := range map[int]string{0: "", 1: "k", 3: "k"} {
		steps, ok := arrProgram(&syntax.Code{Codes: []int{int(syntax.Onerep), 'k', count, syntax.Stop}})
		if !ok || steps[0].literal != want {
			t.Errorf("k repeated %d times: literal %q, %v; want %q", count, steps[0].literal, ok, want)
		}
	}
}

func arrSteps(t testing.TB, pattern string, opt regexp2.RegexOptions) map[int]arrStep {
	t.Helper()
	tree, err := syntax.Parse(pattern, syntax.RegexOptions(opt))
	if err != nil {
		t.Fatal(err)
	}
	code, err := syntax.Write(tree)
	if err != nil {
		t.Fatal(err)
	}
	steps, ok := arrProgram(code)
	if !ok {
		t.Fatalf("%.80s: not analysed", pattern)
	}
	return steps
}

// everyLength is the rule arrLongestCover must keep: try every length from
// the longest literal down, and take the first that covers every path.
func everyLength(steps map[int]arrStep) []string {
	longest := 0
	for _, s := range steps {
		longest = max(longest, len(s.literal))
	}
	for n := longest; n > 0; n-- {
		if set := arrCover(steps, n); set != nil {
			return set
		}
	}
	return nil
}

// TestArrLiteralsBoundedWork: a large pattern is walked a few times, however
// long its literals are and however many lengths they have, and one that is
// too large is not analysed. It counts walks, not time.
func TestArrLiteralsBoundedWork(t *testing.T) {
	long := strings.Repeat("a", 5000)
	steps := arrSteps(t, "(?:"+long+")?"+strings.Repeat(`\d\s`, 2000)+"x", regexp2.IgnoreCase)
	if set, walks := arrLongestCover(steps); walks > 2 || !slices.Contains(set, "x") || !slices.Contains(set, long) {
		t.Errorf("literals of two lengths: %d walks, %d literals", walks, len(set))
	}
	var many strings.Builder // 100 optional literals of 100 lengths
	for n := range 100 {
		many.WriteString("(?:" + long[:n+2] + ")?")
	}
	steps = arrSteps(t, many.String()+"x", regexp2.IgnoreCase)
	if set, walks := arrLongestCover(steps); walks > 7 || !slices.Equal(set, everyLength(steps)) || len(set) != 101 {
		t.Errorf("literals of 101 lengths: %d walks, %d literals", walks, len(set))
	}
	if got := arrLiterals(strings.Repeat(`\d`, maxArrProgram)+"x", regexp2.IgnoreCase); got != nil {
		t.Errorf("a program above the limit was analysed: %q", got)
	}
}

// ruledOut checks the literals of one pattern against the engine: a title
// they rule out must not match. A match that runs out of time says nothing.
func ruledOut(t testing.TB, re *regexp2.Regexp, literals []string, title string) (skipped, matched bool) {
	t.Helper()
	skipped = literals != nil && !containsAny(arrFold(title), literals)
	matched, err := re.MatchString(title)
	if err != nil {
		return skipped, false
	}
	if skipped && matched {
		t.Fatalf("pattern %q matches %q, which holds none of %q", re, title, literals)
	}
	return skipped, matched
}

// caseVariants are spellings of a text a case-insensitive engine may or may
// not take for the same: the Kelvin sign, the long s and the Turkish i.
func caseVariants(s string) []string {
	return []string{s, strings.ToUpper(s),
		strings.NewReplacer("k", "\u212a", "s", "\u017f", "i", "\u0130").Replace(s),
		strings.NewReplacer("k", "\u212a").Replace(s), strings.NewReplacer("i", "\u0130").Replace(s), strings.NewReplacer("i", "\u0131").Replace(s),
		strings.NewReplacer("σ", "ς").Replace(s)}
}

// TestArrLiteralsAgainstSonarrFormats runs every pattern of the Sonarr
// fixture on every release name in the repository's test data, and on names
// made to hold the pattern's literals in all spellings.
func TestArrLiteralsAgainstSonarrFormats(t *testing.T) {
	var formats []struct {
		Specifications []struct {
			Fields []struct {
				Value any `json:"value"`
			} `json:"fields"`
		} `json:"specifications"`
	}
	body, err := os.ReadFile("../testfakes/testdata/sonarr/customformat.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &formats); err != nil {
		t.Fatal(err)
	}
	var patterns []string
	for _, f := range formats {
		for _, s := range f.Specifications {
			for _, v := range s.Fields {
				if p, ok := v.Value.(string); ok && !slices.Contains(patterns, p) {
					patterns = append(patterns, p)
				}
			}
		}
	}
	var corpus []struct {
		Input string `json:"input"`
	}
	if body, err = os.ReadFile("../parse/testdata/corpus.json"); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &corpus); err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, c := range corpus {
		titles = append(titles, c.Input)
	}
	for _, r := range testfakes.LiveReleases() {
		titles = append(titles, r.Title)
	}
	if len(patterns) < 200 || len(titles) < 300 {
		t.Fatalf("%d patterns and %d titles: the fixtures are not what they were", len(patterns), len(titles))
	}

	var ran, skips, matches, always int
	for _, p := range patterns {
		re, err := regexp2.Compile(p, regexp2.IgnoreCase)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		re.MatchTimeout = time.Second
		literals := arrLiterals(p, regexp2.IgnoreCase)
		if literals == nil {
			always++
		}
		try := func(title string) {
			skipped, matched := ruledOut(t, re, literals, title)
			ran++
			if skipped {
				skips++
			}
			if matched {
				matches++
			}
		}
		for _, title := range titles {
			try(title)
		}
		// The pattern itself without its syntax is close to what it matches.
		plain := strings.NewReplacer(`\b`, "", `\`, "", "(", "", ")", "", "?", "", "^", "", "$", "").Replace(p)
		for _, l := range append(strings.Split(plain, "|"), literals...) {
			for _, v := range caseVariants(strings.ToLower(l)) {
				for _, title := range []string{v, "[" + v + "] Show - 01 (1080p)", "Show - 01 [BD 1080p]-" + v, "Show " + v + " 01", v[:len(v)/2] + "x" + v[len(v)/2:]} {
					try(title)
				}
			}
		}
	}
	t.Logf("%d patterns (%d always run), %d matches tried: %d ruled out, %d matched", len(patterns), always, ran, skips, matches)
	if matches < 1000 || always > 10 || skips < ran/2 {
		t.Errorf("%d tried, %d ruled out, %d matched, %d patterns always run: the comparison proves little", ran, skips, matches, always)
	}
}

// patternGen writes random patterns with every construct the engine has,
// over an alphabet small enough for random titles to match.
type patternGen struct{ *rand.Rand }

var genAlphabet = []rune("abkKsSiIxσςΣ-1 \u212a\u017f\u0130\u0131")

func (g patternGen) text(n int) string {
	var sb strings.Builder
	for range n {
		sb.WriteRune(genAlphabet[g.IntN(len(genAlphabet))])
	}
	return sb.String()
}

func (g patternGen) pattern(depth int) string {
	pick := func(of ...string) string { return of[g.IntN(len(of))] }
	if depth == 0 || g.IntN(4) == 0 {
		if g.IntN(2) == 0 {
			return g.text(1 + g.IntN(3))
		}
		return pick(".", `\w`, `\W`, `\d`, `\s`, "[ab]", "[^a]", "[a-k]", "[a-z-[k]]", "[K]", `\p{Lu}`, "^", "$", `\b`, `\B`, `\A`, `\z`, `\Z`, `\G`, "", `\x6b`, `\u212a`, "[^k]")
	}
	a, b := g.pattern(depth-1), g.pattern(depth-1)
	switch g.IntN(9) {
	case 0, 1:
		return a + b
	case 2:
		return "(?:" + a + "|" + b + ")"
	case 3, 4:
		return pick("(?:", "(", "(?<n>", "(?>") + a + ")" + pick("", "?", "*", "+", "??", "*?", "+?", "{0}", "{2}", "{0,2}", "{1,2}?", "{2,}") + b
	case 5:
		return pick("(?=", "(?!", "(?<=", "(?<!") + a + ")" + b
	case 6:
		return pick("(?i)", "(?-i)", "(?i:", "(?-i:", "(?s:", "(?m:", "(?x: ", "(?n:") + a
	case 7:
		return "(" + a + ")" + b + pick(`\1`, `\1?`, `(?(1)`+a+"|"+b+")", `(?(1)`+a+")")
	}
	return pick("(?(?="+a+")"+b+"|"+a+")", "(?<o>"+a+")(?<c-o>"+b+")", "(?<o>"+a+")(?<-o>"+b+")", g.text(1)+pick("?", "*", "+", "{0}", "{2}", "{0,1}")+b)
}

var genOptions = []regexp2.RegexOptions{regexp2.IgnoreCase, regexp2.None, regexp2.IgnoreCase | regexp2.RightToLeft, regexp2.RightToLeft,
	regexp2.IgnoreCase | regexp2.Multiline, regexp2.IgnoreCase | regexp2.ExplicitCapture, regexp2.IgnoreCase | regexp2.ECMAScript, regexp2.IgnoreCase | regexp2.RE2}

// TestArrLiteralsRandom compares the literals of random patterns with the
// engine. The patterns are the same in every run.
func TestArrLiteralsRandom(t *testing.T) {
	g := patternGen{rand.New(rand.NewPCG(1, 2))}
	var compiled, skips, matches int
	for range 20000 {
		p := g.pattern(1 + g.IntN(4))
		if n := strings.Count(p, "(") - strings.Count(p, ")"); n > 0 {
			p += strings.Repeat(")", n)
		}
		opt := genOptions[g.IntN(len(genOptions))]
		re, err := regexp2.Compile(p, opt)
		if err != nil {
			continue
		}
		compiled++
		re.MatchTimeout = 100 * time.Millisecond
		literals := arrLiterals(p, opt)
		if want := everyLength(arrSteps(t, p, opt)); !slices.Equal(literals, want) {
			t.Fatalf("pattern %q: %q, want %q", p, literals, want)
		}
		for range 10 {
			skipped, matched := ruledOut(t, re, literals, g.text(g.IntN(8)))
			if skipped {
				skips++
			}
			if matched {
				matches++
			}
		}
	}
	t.Logf("%d patterns: %d titles ruled out, %d matched", compiled, skips, matches)
	if compiled < 10000 || skips < 10000 || matches < 10000 {
		t.Errorf("%d patterns, %d titles ruled out, %d matched: the comparison proves little", compiled, skips, matches)
	}
}

func FuzzArrLiterals(f *testing.F) {
	f.Add(`\[sam\]|-sam\b`, "[sam] Show - 01 (1080p)", uint8(0))
	f.Add(`(?<!Not)-Vodes\b`, "Show - 01-VODES", uint8(0))
	f.Add(`(?i)^(?!.*dual).*\b(KS)\b`, "Show \u212a\u017f", uint8(0))
	f.Add(`(a)?(?(1)long|no)`, "along", uint8(2))
	f.Add(`(?-i)K(?i:I)`, "K\u0130", uint8(1))
	f.Add(`(?<o>\()+x(?<-o>\))+(?(o)(?!))`, "((x))", uint8(0))
	f.Fuzz(func(t *testing.T, pattern, title string, option uint8) {
		if len(pattern) > 200 || len(title) > 200 {
			return
		}
		opt := genOptions[int(option)%len(genOptions)]
		re, err := regexp2.Compile(pattern, opt)
		if err != nil {
			return
		}
		re.MatchTimeout = 20 * time.Millisecond
		literals := arrLiterals(pattern, opt)
		for _, v := range append(caseVariants(title), title+pattern, title+strings.Join(literals, title)) {
			ruledOut(t, re, literals, v)
		}
	})
}

// TestArrRuledOutBeforeTimeout: a title that cannot match is answered, not
// timed out, however slow the pattern would be on it. One that might match
// still runs out of time and rejects the release (TestArrRegexTimeout).
func TestArrRuledOutBeforeTimeout(t *testing.T) {
	old := ArrRegexTimeout
	ArrRegexTimeout = 20 * time.Millisecond
	defer func() { ArrRegexTimeout = old }()
	a := Arr{Formats: []ArrFormat{
		{Name: "Slow", Specifications: []ArrSpec{titleSpec(`^(a+)+xyz$`, true, false)}},
		{Name: "Not slow", Specifications: []ArrSpec{titleSpec(`^(a+)+xyz$`, true, true)}},
	}}
	run := strings.Repeat("a", 64)
	if matched, timedOut := a.Match(ArrInput{Titles: []string{run + "!"}}); len(timedOut) != 0 || len(matched) != 1 || matched[0].Name != "Not slow" {
		t.Errorf("without the literal: matched %v, timed out %v", matched, timedOut)
	}
	if matched, timedOut := a.Match(ArrInput{Titles: []string{run + "!xyz!"}}); len(timedOut) != 2 {
		t.Errorf("with the literal: matched %v, timed out %v", matched, timedOut)
	}
}
