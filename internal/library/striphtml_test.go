package library

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// stripHTMLPlain is StripHTML with every expression run on every text.
func stripHTMLPlain(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = htmlBreak.ReplaceAllString(s, "\n")
	s = htmlTag.ReplaceAllString(s, "")
	s = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#39;", "'", "&#039;", "'", "&apos;", "'", "&nbsp;", " ", "&mdash;", "—", "&ndash;", "–", "&hellip;", "…").Replace(s)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	s = blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
	s = sourceNote.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

var stripPieces = []string{"a", "word ", " ", "\n", "\n\n", "\r\n", "\r", "\t", "<br>", "<BR />", "<br\n/>", "<i>", "</i>", "<", ">", "</", "&lt;br&gt;", "&amp;", "&amp;lt;", "&nbsp;",
	"\u00a0", "\u2028", "Source", "SOURCE", "\u017fource", "source", "written by", "Written By", "written  by", ":", " :", ": ANN", "(", ")", "(Source: X)", "(Source:\nX)", "—", "\xff", "\x00", ".", "12:30"}

// The checks before the expressions change no result.
func TestStripHTMLIsUnchanged(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	noted := 0
	for range 200_000 {
		var b strings.Builder
		for range r.IntN(12) {
			b.WriteString(stripPieces[r.IntN(len(stripPieces))])
		}
		s := b.String()
		got, want := StripHTML(s), stripHTMLPlain(s)
		if got != want {
			t.Fatalf("StripHTML(%q) = %q, want %q", s, got, want)
		}
		if sourceNote.MatchString(s) {
			noted++
		}
	}
	if noted < 1000 {
		t.Errorf("only %d texts had a source note", noted)
	}
}

func FuzzStripHTML(f *testing.F) {
	for _, p := range stripPieces {
		f.Add("Text " + p + "\n\n\n" + p + "end")
	}
	f.Fuzz(func(t *testing.T, s string) {
		if got, want := StripHTML(s), stripHTMLPlain(s); got != want {
			t.Fatalf("StripHTML(%q) = %q, want %q", s, got, want)
		}
	})
}
