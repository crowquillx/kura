package openapi

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// The standard library has no YAML parser and a dependency needs an ADR, so
// this is not a parser. It is a line check of the subset of YAML the
// document is written in, strict enough to catch what broke strict parsers
// before: a plain (unquoted) scalar that contains ": ", which a lenient
// parser reads as text and a strict one as a nested mapping. It also
// refuses what would make such a check unsound: a line it does not
// recognise, a tab in the indentation, a " #" inside a plain scalar and a
// key repeated in one mapping. scripts/check-openapi.py parses the document
// with a real YAML parser; CI and scripts/check.sh run it.

var (
	yamlKey     = regexp.MustCompile(`^("[^"]*"|'[^']*'|[A-Za-z0-9_$/][A-Za-z0-9_.$/{}-]*):(?: +(.*))?$`)
	yamlBlock   = regexp.MustCompile(`^[|>][+-]?$`)
	yamlPlainOK = regexp.MustCompile(`^[^\s"'\[\]{}|>&*!%@` + "`" + `#,-][^\s]*( [^\s]+)*$|^-?[0-9][0-9.]*$`)
)

// lintYAML returns one message per defect, each starting with its line.
func lintYAML(doc string) []string {
	var out []string
	bad := func(n int, format string, args ...any) {
		out = append(out, fmt.Sprintf("line %d: %s", n+1, fmt.Sprintf(format, args...)))
	}
	// scalar checks a value that follows "key: " or "- ".
	scalar := func(n int, v string) {
		switch {
		case v == "":
		case v[0] == '"' || v[0] == '\'':
			if len(v) < 2 || v[len(v)-1] != v[0] || strings.Contains(v[1:len(v)-1], string(v[0])) {
				bad(n, "quoted scalar is not closed on its line or has text after it: %s", v)
			}
		case v[0] == '[' || v[0] == '{':
			open, shut := v[0], byte(']')
			if open == '{' {
				shut = '}'
			}
			if v[len(v)-1] != shut {
				bad(n, "flow collection is not closed on its line: %s", v)
			}
		case strings.Contains(v, ": ") || strings.HasSuffix(v, ":"):
			bad(n, "plain scalar contains \": \" (quote it or use a block scalar): %s", v)
		case strings.Contains(v, " #"):
			bad(n, "plain scalar contains \" #\", which starts a comment: %s", v)
		case !yamlPlainOK.MatchString(v):
			bad(n, "plain scalar starts with or contains a character that needs quoting: %s", v)
		}
	}
	type frame struct {
		indent int
		keys   map[string]bool
	}
	var stack []frame
	block := -1 // indentation of the key that owns the open block scalar
	for n, raw := range strings.Split(doc, "\n") {
		line := strings.TrimRight(raw, " \r")
		body := strings.TrimLeft(line, " ")
		indent := len(line) - len(body)
		if strings.HasPrefix(body, "\t") {
			bad(n, "tab in the indentation")
			continue
		}
		if block >= 0 {
			if body == "" || indent > block {
				continue
			}
			block = -1
		}
		if body == "" || strings.HasPrefix(body, "#") {
			continue
		}
		// "- " opens a sequence item; what follows is a scalar or the
		// first key of a mapping whose column is that of the text.
		item := false
		for strings.HasPrefix(body, "- ") || body == "-" {
			item = true
			rest := strings.TrimLeft(strings.TrimPrefix(body, "-"), " ")
			indent += len(body) - len(rest)
			body = rest
		}
		for len(stack) > 0 && (stack[len(stack)-1].indent > indent || item && stack[len(stack)-1].indent == indent) {
			stack = stack[:len(stack)-1]
		}
		m := yamlKey.FindStringSubmatch(body)
		if m == nil {
			if !item {
				bad(n, "not a key, a sequence item or a comment (a plain scalar continued on a second line?): %s", body)
				continue
			}
			scalar(n, body)
			continue
		}
		if len(stack) == 0 || stack[len(stack)-1].indent < indent {
			stack = append(stack, frame{indent, map[string]bool{}})
		}
		top := stack[len(stack)-1]
		if top.keys[m[1]] {
			bad(n, "key %s is repeated in its mapping", m[1])
		}
		top.keys[m[1]] = true
		if yamlBlock.MatchString(m[2]) {
			block = indent
			continue
		}
		scalar(n, m[2])
	}
	return out
}

func TestDocumentIsStrictYAML(t *testing.T) {
	for _, msg := range lintYAML(string(Document)) {
		t.Error(msg)
	}
}

// TestLintYAML: the check reports the defects it exists for and accepts the
// forms the document uses.
func TestLintYAML(t *testing.T) {
	cases := []struct {
		name, doc, want string // want is a part of the one message, "" for none
	}{
		{"the defect of 2026-11: a colon and a space in a plain scalar", "a:\n  description: Details: one per field\n", `contains ": "`},
		{"the same in a sequence item", "a:\n  - name: x\n    description: see: there\n", `contains ": "`},
		{"quoted, it is text", "a:\n  description: \"Details: one per field\"\n", ""},
		{"in a block scalar, it is text", "a:\n  description: |\n    Details: one per field\n\n    more: text # here\n  b: 1\n", ""},
		{"a block scalar under a sequence item", "a:\n  - description: >-\n      x: y\n    name: n\n", ""},
		{"a plain scalar continued on a second line", "a: one\n  two\n", "not a key"},
		{"a comment marker in a plain scalar", "a: one #two\n", `contains " #"`},
		{"a tab", "a:\n\tb: 1\n", "tab"},
		{"a repeated key", "a:\n  b: 1\n  c:\n    b: 2\n  b: 3\n", "repeated"},
		{"the same key in two sequence items", "a:\n  - b: 1\n  - b: 2\n", ""},
		{"a plain scalar that starts like a flow collection", "a: {id} of the thing\n", "not closed"},
		{"a plain scalar that starts with an indicator", "a: *all of them\n", "needs quoting"},
		{"an unclosed quote", "a: \"one\n", "not closed"},
		{"forms the document uses", "\"200\":\n  $ref: \"#/components/x\"\n/a/{id}:\n  tags: [a, b]\n  type: [string, \"null\"]\n  n: 3\n  e: -1\n  s: A sentence, with a comma.\n  list:\n    - one\n    - \"two: three\"\n", ""},
	}
	for _, c := range cases {
		got := lintYAML(c.doc)
		switch {
		case c.want == "" && len(got) != 0:
			t.Errorf("%s: unexpected %v", c.name, got)
		case c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want)):
			t.Errorf("%s: got %v, want one message with %q", c.name, got, c.want)
		}
	}
}
