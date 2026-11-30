package parse

import (
	"strings"
	"unicode"
)

// NormalizeTitle reduces a title to a key for matching. Two titles that
// differ only in case, punctuation, spacing, accents, character width or the
// spelling of "&" give the same key. The steps, in order:
//
//  1. Full-width Latin, digits and punctuation become half-width.
//  2. Letters are lower-cased.
//  3. Common Latin diacritics are removed ("ō" becomes "o", "ß" becomes "ss").
//  4. "&" becomes the word "and".
//  5. Apostrophes are dropped ("Don't" becomes "dont").
//  6. Every other character that is not a letter, digit or combining mark of
//     any script becomes a space.
//  7. Runs of spaces collapse to one and the ends are trimmed.
//
// Nothing else is rewritten. In particular season wording is left as it is:
// "2nd Season" stays "2nd season" and is not turned into "season 2" or "s2".
// CJK text is kept; kana and kanji are not transliterated.
func NormalizeTitle(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	space := true // suppress leading spaces
	put := func(out string) {
		sb.WriteString(out)
		space = false
	}
	for _, r := range s {
		r = unicode.ToLower(foldRune(r))
		switch {
		case r == '&':
			if !space {
				sb.WriteByte(' ')
			}
			sb.WriteString("and ")
			space = true
		case r == '\'' || r == '’' || r == '‘' || r == '`' || r == '´':
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if base, ok := diacritics[r]; ok {
				put(base)
			} else {
				sb.WriteRune(r)
				space = false
			}
		case unicode.IsMark(r):
			// A combining accent after a Latin letter is an accent to drop;
			// elsewhere (kana voicing marks) it is part of the letter.
			if r >= 0x0300 && r <= 0x036F {
				continue
			}
			sb.WriteRune(r)
			space = false
		default:
			if !space {
				sb.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimRight(sb.String(), " ")
}

// diacritics maps lower-case accented Latin letters to their base letters.
var diacritics = func() map[rune]string {
	m := map[rune]string{'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'đ': "d", 'ł': "l", 'ı': "i", 'þ': "th", 'ð': "d"}
	for base, accented := range map[string]string{
		"a": "àáâãäåāăą", "c": "çćĉċč", "d": "ď", "e": "èéêëēĕėęě", "g": "ĝğġģ",
		"h": "ĥ", "i": "ìíîïĩīĭį", "j": "ĵ", "k": "ķ", "l": "ĺļľ", "n": "ñńņň",
		"o": "òóôõöōŏő", "r": "ŕŗř", "s": "śŝşšș", "t": "ţťț", "u": "ùúûüũūŭůűų",
		"w": "ŵ", "y": "ýÿŷ", "z": "źżž",
	} {
		for _, r := range accented {
			m[r] = base
		}
	}
	return m
}()
