package identify

import (
	"regexp"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/parse"
)

// TitleIndex maps normalised titles to AniDB anime. It is built once from
// dataset records and is read-only afterwards.
type TitleIndex struct {
	exact    map[string][]int
	stripped map[string][]int
}

// trailingWording matches, on a normalised title, a trailing year or season
// wording: "2017", "tv", "season 2", "2nd season", "s2", "part 2", "cour 2".
var trailingWording = regexp.MustCompile(`^(.+?) (?:(?:19|20)\d\d|tv|season \d{1,2}|\d{1,2}(?:st|nd|rd|th) season|s\d{1,2}|part \d{1,2}|cour \d{1,2})$`)

// StripWording removes trailing year and season wording from a normalised
// title, repeatedly. ok is false when nothing was removed.
func StripWording(norm string) (out string, ok bool) {
	out = norm
	for {
		m := trailingWording.FindStringSubmatch(out)
		if m == nil {
			return out, ok
		}
		out, ok = m[1], true
	}
}

// NewTitleIndex indexes every title of every record.
func NewTitleIndex(records []domain.AnimeRecord) *TitleIndex {
	return NewTitleIndexWith(records, nil)
}

// NewTitleIndexWith indexes every title of every record and, per anime,
// the extra titles of a richer source (AniDB's own title list, once the
// anime's metadata was fetched): the main title, official titles in every
// language and synonyms. Short titles of the extra source are left out:
// two or three letters match too much to name an anime by themselves.
func NewTitleIndexWith(records []domain.AnimeRecord, extra map[int][]domain.Title) *TitleIndex {
	ix := &TitleIndex{exact: map[string][]int{}, stripped: map[string][]int{}}
	add := func(aid int, value string) {
		n := parse.NormalizeTitle(value)
		if n == "" {
			return
		}
		ix.exact[n] = append(ix.exact[n], aid)
		if s, ok := StripWording(n); ok {
			ix.stripped[s] = append(ix.stripped[s], aid)
		}
	}
	for _, r := range records {
		for _, t := range r.Titles {
			add(r.AID, t.Value)
		}
	}
	for aid, titles := range extra {
		for _, t := range titles {
			if t.Type != "short" {
				add(aid, t.Value)
			}
		}
	}
	for _, m := range []map[string][]int{ix.exact, ix.stripped} {
		for k, l := range m {
			m[k] = uniqueInts(l)
		}
	}
	return ix
}

// TitleMatch is the result of a title lookup.
type TitleMatch struct {
	Normalised string
	// Stage is "exact" (the normalised title is a dataset title), "stripped"
	// (it matched only after removing trailing year or season wording from
	// the query), or "" when nothing matched.
	Stage string
	AIDs  []int
}

// Lookup matches a title: first the exact normalised form, then the form
// with trailing year or season wording removed. In both stages a dataset
// title that equals the query once its own trailing wording is removed also
// counts, so "Black Clover" finds both "Black Clover" and "Black Clover
// (2017)" instead of silently preferring one.
func (ix *TitleIndex) Lookup(title string) TitleMatch {
	m := TitleMatch{Normalised: parse.NormalizeTitle(title)}
	if ix == nil || m.Normalised == "" {
		return m
	}
	if l := ix.exact[m.Normalised]; len(l) > 0 {
		m.Stage = "exact"
		m.AIDs = uniqueInts(append(append([]int(nil), l...), ix.stripped[m.Normalised]...))
		return m
	}
	q := m.Normalised
	if s, ok := StripWording(q); ok {
		q = s
	}
	l := append(append([]int(nil), ix.exact[q]...), ix.stripped[q]...)
	if len(l) > 0 {
		m.Stage = "stripped"
		m.AIDs = uniqueInts(l)
	}
	return m
}

func uniqueInts(l []int) []int {
	sort.Ints(l)
	out := l[:0]
	for i, v := range l {
		if i == 0 || v != l[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// ScopeTitleGroup builds the scope value of a "title_group" match rule.
func ScopeTitleGroup(title, group string) string {
	return parse.NormalizeTitle(title) + "|" + strings.ToLower(strings.TrimSpace(group))
}
