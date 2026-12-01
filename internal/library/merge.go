package library

import (
	"regexp"
	"strings"
)

// Facts is what one source says about an anime, before the sources are
// merged. Titles are keyed by language code ("en", "x-jat", "ja").
type Facts struct {
	// Source names the source: "anilist", "ani.zip" or "dataset".
	Source    string
	Titles    map[string]string
	Plot      string
	StartDate string
	EndDate   string
	Status    string
	Genres    []string
	Studios   []string
	Rating    float64
	PosterURL string
	FanartURL string
	BannerURL string
	Episodes  map[EpisodeKey]EpisodeFacts
}

// EpisodeFacts is what one source says about an episode.
type EpisodeFacts struct {
	EID      int
	Titles   map[string]string
	AirDate  string
	Plot     string
	Runtime  int
	ThumbURL string
}

// pickTitle chooses a title by language preference, then any title in the
// order en, x-jat, ja.
func pickTitle(titles map[string]string, order []string) string {
	for _, lang := range append(append([]string(nil), order...), "en", "x-jat", "ja") {
		if v := strings.TrimSpace(titles[lang]); v != "" {
			return v
		}
	}
	return ""
}

// Merge combines the sources of one anime into a Meta, field by field: the
// first source that has a value supplies it. base is the AniDB metadata
// (nil when AniDB is not configured or was not fetched) and always comes
// first; layers follow in the order given, which is AniList for the facts
// of the show, ani.zip for the episodes, and the dataset title last. The
// result records in Sources where each field came from. Merge returns nil
// when no source says anything.
func Merge(base *Meta, order []string, layers ...Facts) *Meta {
	var m Meta
	any := base != nil
	if base != nil {
		m = *base
		m.Episodes = make(map[EpisodeKey]EpisodeMeta, len(base.Episodes))
		for k, e := range base.Episodes {
			e.Sources = episodeSources(e, "anidb")
			m.Episodes[k] = e
		}
	} else {
		m.Episodes = map[EpisodeKey]EpisodeMeta{}
	}
	m.Sources = map[string]string{}
	mark := func(field string, has bool) {
		if has {
			m.Sources[field] = "anidb"
		}
	}
	mark("title", m.Title != "")
	mark("original_title", m.OriginalTitle != "")
	mark("plot", m.Plot != "")
	mark("start_date", m.StartDate != "")
	mark("end_date", m.EndDate != "")
	mark("status", m.Status != "")
	mark("genres", len(m.Genres) > 0)
	mark("studios", len(m.Studios) > 0)
	mark("rating", m.Rating > 0)
	mark("poster", m.PosterURL != "" || len(m.Poster) > 0)
	if m.Rating > 0 && m.RatingSource == "" {
		m.RatingSource = "anidb"
	}
	str := func(field string, dst *string, v, source string) {
		if *dst == "" && v != "" {
			*dst, m.Sources[field] = v, source
		}
	}
	for _, l := range layers {
		if l.Source == "" {
			continue
		}
		any = true
		str("title", &m.Title, pickTitle(l.Titles, order), l.Source)
		str("original_title", &m.OriginalTitle, strings.TrimSpace(l.Titles["ja"]), l.Source)
		str("plot", &m.Plot, l.Plot, l.Source)
		str("start_date", &m.StartDate, l.StartDate, l.Source)
		str("end_date", &m.EndDate, l.EndDate, l.Source)
		str("status", &m.Status, l.Status, l.Source)
		str("poster", &m.PosterURL, l.PosterURL, l.Source)
		str("fanart", &m.FanartURL, l.FanartURL, l.Source)
		str("banner", &m.BannerURL, l.BannerURL, l.Source)
		if len(m.Genres) == 0 && len(l.Genres) > 0 {
			m.Genres, m.Sources["genres"] = append([]string(nil), l.Genres...), l.Source
		}
		if len(m.Studios) == 0 && len(l.Studios) > 0 {
			m.Studios, m.Sources["studios"] = append([]string(nil), l.Studios...), l.Source
		}
		if m.Rating == 0 && l.Rating > 0 {
			m.Rating, m.RatingSource, m.Sources["rating"] = l.Rating, l.Source, l.Source
		}
		for k, f := range l.Episodes {
			e := m.Episodes[k]
			if e.Sources == nil {
				e.Sources = map[string]string{}
			}
			if e.EID == 0 {
				e.EID = f.EID
			}
			if t := pickTitle(f.Titles, order); e.Title == "" && t != "" {
				e.Title, e.Sources["title"] = t, l.Source
			}
			if e.AirDate == "" && f.AirDate != "" {
				e.AirDate, e.Sources["air_date"] = f.AirDate, l.Source
			}
			if e.Plot == "" && f.Plot != "" {
				e.Plot, e.Sources["plot"] = f.Plot, l.Source
			}
			if e.Runtime == 0 && f.Runtime > 0 {
				e.Runtime, e.Sources["runtime"] = f.Runtime, l.Source
			}
			if e.ThumbURL == "" && f.ThumbURL != "" {
				e.ThumbURL, e.Sources["thumb"] = f.ThumbURL, l.Source
			}
			m.Episodes[k] = e
		}
	}
	if !any {
		return nil
	}
	return &m
}

func episodeSources(e EpisodeMeta, source string) map[string]string {
	out := map[string]string{}
	if e.Title != "" {
		out["title"] = source
	}
	if e.AirDate != "" {
		out["air_date"] = source
	}
	if e.Plot != "" {
		out["plot"] = source
	}
	if e.Runtime > 0 {
		out["runtime"] = source
	}
	return out
}

var (
	htmlBreak  = regexp.MustCompile(`(?i)<br\s*/?>`)
	htmlTag    = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	blankLines = regexp.MustCompile(`\n{3,}`)
	sourceNote = regexp.MustCompile(`(?is)\n*\s*\(?(source|written by)\s*:[^\n]*$`)
)

// StripHTML turns a description with HTML markup into plain text: <br>
// becomes a line break, every other tag is dropped, the five named
// entities are decoded, and a trailing "(Source: …)" line is removed.
func StripHTML(s string) string {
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
