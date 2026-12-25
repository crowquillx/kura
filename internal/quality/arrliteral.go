package quality

import (
	"slices"
	"strings"
	"unicode"

	"github.com/dlclark/regexp2"
	"github.com/dlclark/regexp2/syntax"
)

// This file finds out, before a pattern is run, that it cannot match a
// title: most patterns of custom formats are group names, and running all of
// them on every release is most of the time a search spends on scoring.
//
// The literals are read from the program regexp2 compiled, not from the
// pattern: classes, escapes, inline options and case folding are then what
// the engine made of them, with no second parser to disagree with it.
//
// Why it is sound. The engine reaches an instruction only along a path of
// the program's control flow on which every instruction succeeded; giving up
// a choice resumes at another edge of the instruction that made it. A
// literal instruction (One, Multi, Onerep) succeeds only when its text is in
// the title, whatever the direction, also inside a lookaround. So when every
// path to the end of the program passes one of a set of literals, a title
// that holds none of the set cannot match. Alternatives, optional groups and
// loops that may run zero times are edges past their literals. The body of a
// negative lookaround ends in Backjump, which leads nowhere, so nothing in
// it is ever required. Counts are not looked at, which only adds paths.

// arrLiterals returns strings of which every match of the pattern contains at
// least one, in a title folded with arrFold. It returns nil when there is no
// such set or the program holds an instruction it does not know: the pattern
// must be run then.
func arrLiterals(pattern string, opt regexp2.RegexOptions) []string {
	// regexp2 keeps its program to itself; its compiler is exported.
	tree, err := syntax.Parse(pattern, syntax.RegexOptions(opt))
	if err != nil {
		return nil
	}
	code, err := syntax.Write(tree)
	if err != nil {
		return nil
	}
	if len(code.Codes) > maxArrProgram {
		return nil
	}
	steps, ok := arrProgram(code)
	if !ok {
		return nil
	}
	set, _ := arrLongestCover(steps)
	return set
}

// maxArrProgram is the length of a program, in codes, above which it is not
// analysed: the pattern is run on every title then. The programs of real
// custom formats are far below it.
const maxArrProgram = 20_000

// arrLongestCover returns the literals that say the most: those of at least
// the greatest length at which they still cover every path. If the literals
// of some length cover every path, so do those of any smaller one, so the
// lengths that occur are searched by halving. walks is the number of times
// the program was walked.
func arrLongestCover(steps map[int]arrStep) (set []string, walks int) {
	var lengths []int
	for _, s := range steps {
		if s.literal != "" {
			lengths = append(lengths, len(s.literal))
		}
	}
	slices.Sort(lengths)
	lengths = slices.Compact(lengths)
	for low, high := 0, len(lengths); low < high; {
		mid := (low + high) / 2
		walks++
		if found := arrCover(steps, lengths[mid]); found != nil {
			set, low = found, mid+1
		} else {
			high = mid
		}
	}
	return set, walks
}

// arrStep is one instruction: the literal it needs, if any, and where the
// engine can go once it succeeded.
type arrStep struct {
	literal string
	next    []int
	// match: a match is complete here.
	match bool
}

// arrProgram reads a program into steps by position. ok is false for a
// program with anything in it that is not known here.
func arrProgram(code *syntax.Code) (steps map[int]arrStep, ok bool) {
	steps = map[int]arrStep{}
	c := code.Codes
	for pos := 0; pos < len(c); {
		op := syntax.InstOp(c[pos])
		foldsText := op&syntax.Ci != 0
		size, jump, falls := 1, false, true
		var s arrStep
		switch op &^ (syntax.Rtl | syntax.Ci) {
		case syntax.One, syntax.Multi, syntax.Onerep:
			size = 2
			var text []rune
			switch op &^ (syntax.Rtl | syntax.Ci) {
			case syntax.One:
				text = []rune{rune(c[pos+1])}
			case syntax.Multi:
				text = code.Strings[c[pos+1]]
			default:
				size = 3
				if c[pos+2] > 0 {
					text = []rune{rune(c[pos+1])}
				}
			}
			s.literal = string(text)
			if !foldsText {
				// Compared with the title as it is. Equal text is equal
				// when both sides are folded.
				s.literal = arrFold(s.literal)
			}
		case syntax.Notone, syntax.Set, syntax.Ref, syntax.Testref, syntax.Nullcount, syntax.Setcount:
			size = 2
		case syntax.Notonerep, syntax.Setrep, syntax.Oneloop, syntax.Notoneloop, syntax.Setloop,
			syntax.Onelazy, syntax.Notonelazy, syntax.Setlazy:
			size = 3
		case syntax.Bol, syntax.Eol, syntax.Boundary, syntax.Nonboundary, syntax.ECMABoundary, syntax.NonECMABoundary,
			syntax.Beginning, syntax.Start, syntax.EndZ, syntax.End,
			syntax.Nullmark, syntax.Setmark, syntax.Getmark, syntax.Setjump, syntax.Forejump:
		case syntax.Lazybranch, syntax.Branchmark, syntax.Lazybranchmark:
			size, jump = 2, true
		case syntax.Branchcount, syntax.Lazybranchcount:
			size, jump = 3, true
		case syntax.Goto:
			size, jump, falls = 2, true, false
		case syntax.Nothing, syntax.Backjump:
			falls = false
		case syntax.Capturemark:
			size = 3
			s.match = c[pos+1] == 0 // group 0 is the match itself
		case syntax.Stop:
			falls = false
		default:
			return nil, false
		}
		if pos+size > len(c) {
			return nil, false
		}
		if jump {
			s.next = append(s.next, c[pos+1])
		}
		if falls {
			s.next = append(s.next, pos+size)
		}
		steps[pos] = s
		pos += size
	}
	return steps, true
}

// arrCover returns the literals of at least n bytes that are met first on the
// paths from the start of the program, or nil when a path reaches a match
// without one.
func arrCover(steps map[int]arrStep, n int) []string {
	var set []string
	seen := map[int]bool{}
	// The program begins with the branch that is taken when nothing matched;
	// the pattern itself follows it.
	todo := []int{2}
	for len(todo) > 0 {
		pos := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[pos] {
			continue
		}
		seen[pos] = true
		s, ok := steps[pos]
		if !ok || s.match {
			return nil
		}
		if len(s.literal) >= n {
			set = append(set, s.literal)
			continue
		}
		todo = append(todo, s.next...)
	}
	return set
}

// arrFold folds a text the way regexp2 folds a title for a case-insensitive
// instruction: rune by rune with unicode.ToLower, and invalid UTF-8 as
// U+FFFD. It is not a full case folding and must not be one: the Kelvin sign
// becomes k and the Turkish capital dotted I an i, but the long s stays.
func arrFold(s string) string { return strings.Map(unicode.ToLower, s) }

// containsAny reports whether a folded title holds one of the literals.
func containsAny(folded string, literals []string) bool {
	for _, l := range literals {
		if strings.Contains(folded, l) {
			return true
		}
	}
	return false
}
