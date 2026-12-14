package indexer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
)

// TitleSource supplies the titles an anime is searched by. The dataset
// titles are the only source today; a richer one (AniDB's title dump) can
// be plugged in here without touching the planner.
type TitleSource interface {
	Titles(aid int) []domain.Title
}

// IndexTitles is the TitleSource backed by the mapping index.
type IndexTitles struct{ Index *mapping.Index }

// Titles returns the dataset titles of an anime.
func (t IndexTitles) Titles(aid int) []domain.Title {
	rec, _ := t.Index.Anime(aid)
	return rec.Titles
}

// MergedTitles is a TitleSource that adds the titles of a richer source to
// the dataset ones: AniDB's own title list, for the anime whose metadata
// Kura has fetched. The base titles come first, so the main title of the
// datasets stays the first query.
type MergedTitles struct {
	Base  TitleSource
	Extra func(aid int) []domain.Title
}

// Titles returns the base titles followed by the extra ones it lacks.
func (m MergedTitles) Titles(aid int) []domain.Title {
	var out []domain.Title
	if m.Base != nil {
		out = append(out, m.Base.Titles(aid)...)
	}
	if m.Extra == nil {
		return out
	}
	seen := map[string]bool{}
	hasMain := false
	for _, t := range out {
		seen[strings.ToLower(t.Value)] = true
		hasMain = hasMain || t.Type == "main"
	}
	for _, t := range m.Extra(aid) {
		if k := strings.ToLower(t.Value); !seen[k] {
			seen[k] = true
			// One main title: the richer source's becomes an official one.
			if t.Type == "main" && hasMain {
				t.Type = "official"
			}
			out = append(out, t)
		}
	}
	return out
}

// PlanOptions bounds a search plan.
type PlanOptions struct {
	// MaxQueries caps the queries of one search (default 8).
	MaxQueries int
	// MaxTitles caps the titles used (default 2): the main title and one
	// alternate.
	MaxTitles int
	// BatchAbove is the number of wanted episodes above which batch
	// queries come before per-episode ones (default 2).
	BatchAbove int
	// Only limits the plan to the batch queries (OnlyBatch: the titles and
	// their batch forms) or to the per-episode ones (OnlyEpisodes). Empty
	// plans both.
	Only string
}

// Values of PlanOptions.Only.
const (
	OnlyBatch    = "batch"
	OnlyEpisodes = "episodes"
)

var trailingYear = regexp.MustCompile(`\s+(?:19|20)\d\d$`)

// seasonSuffix is a season named at the end of a title: "Season 2",
// "2nd Season", "S2". AniDB names many sequels so ("Vinland Saga Season
// 2"); release groups write "Vinland Saga S2" or "S02", and an index that
// matches every word finds neither by the AniDB title.
var seasonSuffix = regexp.MustCompile(`(?i)^(.*\S)\s+(?:season\s+(\d{1,2})|(\d{1,2})(?:st|nd|rd|th)\s+season|s(\d{1,2}))$`)

// SeasonStem splits a search title that ends in a season: the title before
// it and the season number. ok is false for any other title, and for
// season 1 or a stem shorter than two characters.
func SeasonStem(title string) (stem string, season int, ok bool) {
	m := seasonSuffix.FindStringSubmatch(title)
	if m == nil {
		return "", 0, false
	}
	for _, g := range m[2:] {
		if n, err := strconv.Atoi(g); err == nil {
			season = n
		}
	}
	if season < 2 || len(m[1]) < 2 {
		return "", 0, false
	}
	return m[1], season, true
}

// QueryTitle turns a title into search text: punctuation becomes spaces and
// a trailing year, which AniDB adds to tell remakes apart and release names
// do not carry, is dropped.
func QueryTitle(title string) string {
	var sb strings.Builder
	for _, r := range title {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'':
			sb.WriteRune(r)
		default:
			sb.WriteByte(' ')
		}
	}
	s := strings.Join(strings.Fields(sb.String()), " ")
	return trailingYear.ReplaceAllString(s, "")
}

// searchTitles orders an anime's titles for searching: the main title, then
// official English and romanised titles, then synonyms; short titles and
// titles in other scripts are left out.
func searchTitles(titles []domain.Title, limit int) []string {
	rank := func(t domain.Title) int {
		switch {
		case t.Type == "main":
			return 0
		case t.Type == "official" && t.Lang == "en":
			return 1
		case t.Type == "official" && (t.Lang == "x-jat" || t.Lang == ""):
			return 2
		case t.Type == "synonym" && (t.Lang == "en" || t.Lang == "x-jat" || t.Lang == ""):
			return 3
		case t.Type == "" && t.Lang == "":
			return 2
		}
		return -1
	}
	var out []string
	seen := map[string]bool{}
	for want := 0; want <= 3; want++ {
		for _, t := range titles {
			if rank(t) != want {
				continue
			}
			q := QueryTitle(t.Value)
			if k := strings.ToLower(q); len(q) >= 2 && !seen[k] {
				seen[k] = true
				out = append(out, q)
			}
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Plan lists the queries for one anime and a set of wanted episodes, in the
// order they should be sent, without duplicates and capped at MaxQueries.
//
// Per title it produces: the bare title (on a Nyaa-like index that finds
// singles and batches alike), batch forms ("Title Batch", "Title BD", and
// "Title Sxx" when the anime has a provider season), and per wanted episode
// the AniDB-relative number, the series-absolute number and SxxEyy, the
// last two taken from mapping.Index.ToProvider. With few wanted episodes
// the per-episode queries come first; with many, the batch ones do.
func Plan(aid int, titles TitleSource, wanted []domain.EpisodeRef, ix *mapping.Index, opt PlanOptions) []Query {
	if opt.MaxQueries <= 0 {
		opt.MaxQueries = 8
	}
	if opt.MaxTitles <= 0 {
		opt.MaxTitles = 2
	}
	if opt.BatchAbove <= 0 {
		opt.BatchAbove = 2
	}
	names := searchTitles(titles.Titles(aid), opt.MaxTitles)
	if len(names) == 0 || len(wanted) == 0 {
		return nil
	}
	var episode, batch []Query
	for _, name := range names {
		batch = append(batch, Query{Text: name, Type: "search", Why: "title"})
	}
	main := names[0]
	season := 0
	for _, ref := range wanted {
		if ref.AID != aid {
			continue
		}
		rec, _ := ix.Anime(aid)
		switch ref.Kind {
		case domain.KindRegular:
			width := 2
			if rec.Last[domain.KindRegular] > 99 {
				width = 3
			}
			episode = append(episode, Query{Text: fmt.Sprintf("%s %0*d", main, width, ref.Number), Type: "search", Why: "episode"})
			for _, t := range ix.ToProvider(ref, "tvdb", mapping.OrderingAbsolute) {
				if len(t.Episodes) > 0 && t.Episodes[0].Number != ref.Number {
					episode = append(episode, Query{Text: fmt.Sprintf("%s %03d", main, t.Episodes[0].Number), Type: "search", Why: "absolute"})
				}
			}
			for _, t := range ix.ToProvider(ref, "tvdb", mapping.OrderingAired) {
				if len(t.Episodes) == 0 || t.Episodes[0].Season < 1 {
					continue
				}
				pe := t.Episodes[0]
				if season == 0 {
					season = pe.Season
				}
				episode = append(episode, Query{Text: fmt.Sprintf("%s S%02dE%02d", main, pe.Season, pe.Number), Type: "tvsearch",
					Season: pe.Season, Episode: pe.Number, Why: "season_episode"})
				break
			}
		case domain.KindSpecial:
			episode = append(episode, Query{Text: fmt.Sprintf("%s Special %d", main, ref.Number), Type: "search", Why: "special"},
				Query{Text: main + " OVA", Type: "search", Why: "special"})
		}
	}
	// A title that ends in its season is searched the way releases write
	// it, right after the titles: "Stem S2" and "Stem S02".
	if stem, n, ok := SeasonStem(main); ok {
		forms := []Query{{Text: fmt.Sprintf("%s S%d", stem, n), Type: "search", Why: "season_title"},
			{Text: fmt.Sprintf("%s S%02d", stem, n), Type: "search", Why: "season_title"}}
		batch = append(batch[:len(names):len(names)], forms...)
		if season == 0 {
			season = n
		}
	}
	batch = append(batch, Query{Text: main + " Batch", Type: "search", Why: "batch"}, Query{Text: main + " BD", Type: "search", Why: "batch"})
	if _, _, ok := SeasonStem(main); season > 0 && !ok {
		batch = append(batch, Query{Text: fmt.Sprintf("%s S%02d", main, season), Type: "search", Why: "batch"})
	}
	var ordered []Query
	switch {
	case opt.Only == OnlyBatch:
		ordered = batch
	case opt.Only == OnlyEpisodes:
		ordered = episode
	case len(wanted) > opt.BatchAbove:
		ordered = append(append([]Query{}, batch...), episode...)
	default:
		// The bare title is still worth one of the first slots: it is the
		// query most likely to be answered from the cache.
		ordered = append([]Query{batch[0]}, append(episode, batch[1:]...)...)
	}
	var out []Query
	seen := map[string]bool{}
	for _, q := range ordered {
		k := strings.ToLower(q.Text)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, q)
		if len(out) == opt.MaxQueries {
			break
		}
	}
	return out
}
