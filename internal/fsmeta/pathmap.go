package fsmeta

import (
	"errors"
	"fmt"
	"path/filepath"
)

var (
	// ErrNoMapping reports a path under none of the mapped prefixes.
	ErrNoMapping = errors.New("fsmeta: no path mapping covers this path")
	// ErrEscapesRoot reports a path that uses ".." or whose translation would
	// leave the mapped root.
	ErrEscapesRoot = errors.New("fsmeta: path escapes its mapped root")
)

// Mapping maps the directory From in one namespace to To in another.
type Mapping struct {
	From string
	To   string
}

// PathMap translates absolute paths between two namespaces, for example
// between the paths a media server's container sees and the paths Kura sees.
// It is purely lexical and touches no filesystem.
type PathMap struct {
	pairs []Mapping
}

// NewPathMap validates the pairs. Every side must be a clean absolute path,
// and no From and no To may repeat, so both directions are unambiguous.
func NewPathMap(pairs ...Mapping) (*PathMap, error) {
	froms, tos := map[string]bool{}, map[string]bool{}
	for _, p := range pairs {
		for _, s := range []string{p.From, p.To} {
			if !filepath.IsAbs(s) || filepath.Clean(s) != s {
				return nil, fmt.Errorf("fsmeta: mapping side %q must be a clean absolute path", s)
			}
		}
		if froms[p.From] || tos[p.To] {
			return nil, fmt.Errorf("fsmeta: mapping %q -> %q repeats a prefix", p.From, p.To)
		}
		froms[p.From], tos[p.To] = true, true
	}
	return &PathMap{pairs: append([]Mapping(nil), pairs...)}, nil
}

// Forward translates a path under some From to the matching To. The longest
// matching prefix wins.
func (m *PathMap) Forward(path string) (string, error) { return m.translate(path, true) }

// Reverse translates a path under some To back to the matching From.
func (m *PathMap) Reverse(path string) (string, error) { return m.translate(path, false) }

func (m *PathMap) translate(path string, forward bool) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: %q", ErrNotAbsolute, path)
	}
	// The kernel resolves ".." after following links, so a lexical answer
	// could be wrong. Refuse instead of guessing.
	if hasDotDot(path) {
		return "", fmt.Errorf("%w: %q", ErrEscapesRoot, path)
	}
	path = filepath.Clean(path)
	var src, dst string
	found := false
	for _, p := range m.pairs {
		s, d := p.From, p.To
		if !forward {
			s, d = d, s
		}
		if within(path, s) && (!found || len(s) > len(src)) {
			src, dst, found = s, d, true
		}
	}
	if !found {
		return "", fmt.Errorf("%w: %q", ErrNoMapping, path)
	}
	rest := path[len(src):]
	if src == "/" {
		rest = path
	}
	out := filepath.Join(dst, rest)
	if !within(out, dst) {
		return "", fmt.Errorf("%w: %q", ErrEscapesRoot, path)
	}
	return out, nil
}
