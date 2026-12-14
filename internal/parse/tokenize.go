package parse

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// tok is the parser's working token. Offsets are bytes into the parsed name.
type tok struct {
	text       string // raw text
	norm       string // width-folded text
	low        string // lower-cased norm
	start, end int
	pre        string // folded delimiter text since the previous token or bracket
	group      int    // index into parser.groups, -1 outside brackets
	afterClose bool   // a bracket group closed between the previous token and this one
	used       bool   // claimed by a rule
	class      Class  // class given by the claiming rule
	def        *kwDef // keyword waiting for context (weak keywords, episode kinds)
	kw         *kwDef // the keyword the token was claimed for
}

// group is one top-level bracket group.
type group struct {
	open       rune // folded opening bracket
	start, end int  // byte span including both brackets
	first, n   int  // token range, set by reindex
	used       bool // claimed as a whole (ID tag, checksum, release group)
}

var bracketPairs = map[rune]rune{'[': ']', '(': ')', '{': '}', '【': '】', '「': '」', '『': '』'}

func isCloser(r rune) bool {
	switch r {
	case ']', ')', '}', '】', '」', '』':
		return true
	}
	return false
}

// foldRune maps full-width forms and dash or tilde variants to ASCII.
func foldRune(r rune) rune {
	switch {
	case r >= 0xFF01 && r <= 0xFF5E:
		return r - 0xFEE0
	case r == 0x3000 || r == 0x00A0:
		return ' '
	case r == 0x301C:
		return '~'
	case r == 0x2010 || r == 0x2011 || r == 0x2013 || r == 0x2014 || r == 0x2212:
		return '-'
	}
	return r
}

func foldString(s string) string {
	for _, r := range s {
		if foldRune(r) != r {
			return strings.Map(foldRune, s)
		}
	}
	return s
}

func isDelim(r rune) bool {
	switch r {
	case ' ', '_', '.', '-', '~', ',', '+', '|', '/', '\\', '"', '★', '☆':
		return true
	}
	return unicode.IsSpace(r) || unicode.IsControl(r)
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// runeScan holds the decoded, folded runes of a name with their byte offsets.
type runeScan struct {
	rs    []rune
	pos   []int // byte offset of each rune; pos[len(rs)] is len(s)
	match []int // rune index of the matching closer for an opener, else -1
}

func scanRunes(s string) runeScan {
	var sc runeScan
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		sc.rs = append(sc.rs, foldRune(r))
		sc.pos = append(sc.pos, i)
		i += size
	}
	sc.pos = append(sc.pos, len(s))
	sc.match = make([]int, len(sc.rs))
	stacks := map[rune][]int{}
	for i, r := range sc.rs {
		sc.match[i] = -1
		if _, ok := bracketPairs[r]; ok {
			stacks[r] = append(stacks[r], i)
			continue
		}
		if isCloser(r) {
			for o, c := range bracketPairs {
				if c != r {
					continue
				}
				if st := stacks[o]; len(st) > 0 {
					sc.match[st[len(st)-1]] = i
					stacks[o] = st[:len(st)-1]
				}
			}
		}
	}
	return sc
}

// isDotted reports whether the text outside brackets uses dots, and no spaces
// or underscores, as its word separator ("Naruto.103.v4.480p").
func (sc runeScan) isDotted() bool {
	dots, spaces := 0, 0
	for i := 0; i < len(sc.rs); i++ {
		if sc.match[i] >= 0 {
			i = sc.match[i]
			continue
		}
		switch sc.rs[i] {
		case '.':
			dots++
		case ' ', '_':
			spaces++
		}
	}
	return dots > 0 && spaces == 0
}

// audioPrefixes are codec names that may carry a channel layout directly
// ("FLAC2.0", "DDP5.1").
var audioPrefixes = map[string]string{
	"flac": "FLAC", "aac": "AAC", "dd": "AC3", "ddp": "EAC3", "dd+": "EAC3",
	"ac3": "AC3", "eac3": "EAC3", "dts": "DTS", "opus": "Opus",
	"truehd": "TrueHD", "lpcm": "LPCM", "pcm": "PCM", "mp3": "MP3",
}

// mergeDot decides whether a dot after the word w belongs to the word:
// "5.1", "11.5", "AAC2.0" and "H.264" stay single tokens.
func mergeDot(w, rest []rune, dotted bool) bool {
	d := 0
	for d < len(rest) && isDigit(rest[d]) {
		d++
	}
	if d == 0 || len(w) == 0 {
		return false
	}
	lw := strings.ToLower(string(w))
	if (lw == "h" || lw == "x") && d == 3 {
		switch string(rest[:3]) {
		case "264", "265", "266":
			return true
		}
	}
	if d < len(rest) && (unicode.IsLetter(rest[d]) || isDigit(rest[d])) {
		// "11.5v2" is still a fraction with a version.
		if !(rest[d] == 'v' && d+1 < len(rest) && isDigit(rest[d+1])) {
			return false
		}
	}
	if len(lw) == 2 && lw[0] == 'v' && isDigit(rune(lw[1])) && d == 1 {
		return true // "v2.5": a point release
	}
	if allDigits(lw) {
		if len(lw) == 1 && d <= 2 {
			return true
		}
		return !dotted && len(lw) <= 4 && d == 1 && rest[0] == '5'
	}
	if d == 1 && len(lw) >= 3 && isDigit(w[len(w)-1]) {
		_, ok := audioPrefixes[lw[:len(lw)-1]]
		return ok
	}
	return false
}

// tokenize splits s into word tokens and top-level bracket groups. Brackets
// that never close, and brackets nested inside a group, act as delimiters.
func tokenize(s string) (toks []tok, groups []group, dotted bool) {
	sc := scanRunes(s)
	dotted = sc.isDotted()
	n := len(sc.rs)
	cur, groupEnd := -1, -1
	word := -1
	var pre []rune
	afterClose := false
	flush := func(end int) {
		if word < 0 {
			return
		}
		text := s[sc.pos[word]:sc.pos[end]]
		norm := foldString(text)
		toks = append(toks, tok{
			text: text, norm: norm, low: strings.ToLower(norm),
			start: sc.pos[word], end: sc.pos[end],
			pre: string(pre), group: cur, afterClose: afterClose,
		})
		word, pre, afterClose = -1, pre[:0], false
	}
	for i := 0; i < n; i++ {
		r := sc.rs[i]
		if cur < 0 && sc.match[i] >= 0 {
			flush(i)
			groups = append(groups, group{open: r, start: sc.pos[i]})
			cur, groupEnd = len(groups)-1, sc.match[i]
			pre, afterClose = pre[:0], false
			continue
		}
		if cur >= 0 && i == groupEnd {
			flush(i)
			groups[cur].end = sc.pos[i+1]
			cur, groupEnd = -1, -1
			pre, afterClose = pre[:0], true
			continue
		}
		if _, open := bracketPairs[r]; open || isCloser(r) {
			flush(i)
			pre = append(pre, r)
			continue
		}
		if isDelim(r) {
			if word >= 0 {
				stop := n
				if cur >= 0 {
					stop = groupEnd
				}
				if r == '.' && mergeDot(sc.rs[word:i], sc.rs[i+1:stop], dotted) {
					continue
				}
				if r == '+' {
					if lw := strings.ToLower(string(sc.rs[word:i])); lw == "hdr10" || lw == "dd" {
						continue
					}
				}
			}
			flush(i)
			pre = append(pre, r)
			continue
		}
		if word < 0 {
			word = i
		}
	}
	flush(n)
	return splitWebDL(toks), groups, dotted
}

// splitWebDL repairs "WEB-DLHindi", where a language was glued to "WEB-DL".
func splitWebDL(toks []tok) []tok {
	for i := 1; i < len(toks); i++ {
		t := toks[i]
		if toks[i-1].low != "web" || t.pre != "-" || len(t.norm) < 4 || !strings.HasPrefix(t.norm, "DL") {
			continue
		}
		if c := t.norm[2]; c < 'A' || c > 'Z' {
			continue
		}
		if t.text != t.norm {
			continue // offsets below assume the raw text is plain ASCII
		}
		head, tail := t, t
		head.text, head.norm, head.low, head.end = t.text[:2], "DL", "dl", t.start+2
		tail.text, tail.norm, tail.low, tail.start = t.text[2:], t.norm[2:], t.low[2:], t.start+2
		tail.pre, tail.afterClose = "", false
		out := make([]tok, 0, len(toks)+1)
		out = append(out, toks[:i]...)
		out = append(out, head, tail)
		out = append(out, toks[i+1:]...)
		toks = out
		i++
	}
	return toks
}

// trimSep strips the characters that count as spacing around a separator.
func trimSep(pre string) string { return strings.Trim(pre, " _.\t") }

func isSpaceByte(b byte) bool { return b == ' ' || b == '_' || b == '.' || b == '\t' }

// isDashSep reports whether pre is a spaced dash such as " - " or "_-_".
// A dash glued to the previous word also counts when a spaced dash follows
// it ("-Another World- - 01").
func isDashSep(pre string) bool {
	if len(pre) < 3 || !isSpaceByte(pre[len(pre)-1]) {
		return false
	}
	t := trimSep(pre)
	if t == "" || strings.Trim(t, "- _.") != "" {
		return false
	}
	return isSpaceByte(pre[0]) || strings.ContainsAny(t, " _.")
}

// isRangeSep reports whether pre joins two numbers of a range: "-" with no
// spaces, or a tilde with optional spaces.
func isRangeSep(pre string) bool {
	return pre == "-" || trimSep(pre) == "~"
}

// isSoftSep reports whether pre is plain spacing (space, underscore, dot).
func isSoftSep(pre string) bool {
	return pre != "" && trimSep(pre) == ""
}

// hasCJK reports whether s contains Han, kana or Hangul.
func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return true
		}
	}
	return false
}

func hasLatin(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Latin, r) {
			return true
		}
	}
	return false
}
