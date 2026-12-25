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
	// LogoURL is a transparent title logo (a "clearlogo").
	LogoURL string
	// SeasonPosterURL is the poster of the season the anime is at a
	// provider that has season posters, when that season is the anime's
	// alone; SpecialsPosterURL is the poster of that series' specials.
	SeasonPosterURL   string
	SpecialsPosterURL string
	Episodes          map[EpisodeKey]EpisodeFacts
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
// (nil when AniDB is not configured or was not fetched) and comes first;
// layers follow in the order given. It is MergeOrdered with nothing ahead
// of AniDB.
func Merge(base *Meta, order []string, layers ...Facts) *Meta {
	return MergeOrdered(base, order, nil, layers)
}

// MergeOrdered combines the sources of one anime into a Meta, field by
// field: the first source that has a value for a field supplies it, and a
// source that has none leaves the field to the next one. The sources are
// read in this order: before, then base, then after. base is the stored
// AniDB metadata (nil when AniDB is not configured or was not fetched); the
// application puts the other sources ahead of it or behind it as the
// setting metadata.source_order says, and the dataset title last. order is
// the title language preference. The result records in Sources where each
// field came from. MergeOrdered returns nil when no source says anything.
//
// Tags come from AniDB only, whatever the order: no other source has them.
func MergeOrdered(base *Meta, order []string, before, after []Facts) *Meta {
	m := Meta{Episodes: map[EpisodeKey]EpisodeMeta{}, Sources: map[string]string{}}
	any := base != nil
	str := func(field string, dst *string, v, source string) {
		if *dst == "" && v != "" {
			*dst, m.Sources[field] = v, source
		}
	}
	posterURL := func(u string) {
		if u == "" {
			return
		}
		for _, have := range m.PosterURLs {
			if have == u {
				return
			}
		}
		m.PosterURLs = append(m.PosterURLs, u)
	}
	apply := func(l Facts) {
		if l.Source == "" {
			return
		}
		any = true
		str("title", &m.Title, pickTitle(l.Titles, order), l.Source)
		str("original_title", &m.OriginalTitle, strings.TrimSpace(l.Titles["ja"]), l.Source)
		str("plot", &m.Plot, l.Plot, l.Source)
		str("start_date", &m.StartDate, l.StartDate, l.Source)
		str("end_date", &m.EndDate, l.EndDate, l.Source)
		str("status", &m.Status, l.Status, l.Source)
		if len(m.Poster) == 0 {
			// A poster already in hand (AniDB's, ahead of this source) is
			// not replaced; the URL is still recorded below it.
			str("poster", &m.PosterURL, l.PosterURL, l.Source)
		} else if m.PosterURL == "" {
			m.PosterURL = l.PosterURL
		}
		posterURL(l.PosterURL)
		str("fanart", &m.FanartURL, l.FanartURL, l.Source)
		str("banner", &m.BannerURL, l.BannerURL, l.Source)
		str("logo", &m.LogoURL, l.LogoURL, l.Source)
		str("season_poster", &m.SeasonPosterURL, l.SeasonPosterURL, l.Source)
		str("specials_poster", &m.SpecialsPosterURL, l.SpecialsPosterURL, l.Source)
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
	for _, l := range before {
		apply(l)
	}
	if base != nil {
		const src = "anidb"
		str("title", &m.Title, base.Title, src)
		str("original_title", &m.OriginalTitle, base.OriginalTitle, src)
		str("plot", &m.Plot, base.Plot, src)
		str("start_date", &m.StartDate, base.StartDate, src)
		str("end_date", &m.EndDate, base.EndDate, src)
		str("status", &m.Status, base.Status, src)
		m.Tags = base.Tags
		if len(m.Genres) == 0 && len(base.Genres) > 0 {
			m.Genres, m.Sources["genres"] = base.Genres, src
		}
		if len(m.Studios) == 0 && len(base.Studios) > 0 {
			m.Studios, m.Sources["studios"] = base.Studios, src
		}
		if m.Rating == 0 && base.Rating > 0 {
			m.Rating, m.RatingSource, m.Sources["rating"] = base.Rating, base.RatingSource, src
			if m.RatingSource == "" {
				m.RatingSource = src
			}
		}
		// The poster the application read from its AniDB image cache. It
		// is kept in any case, so that there is a poster while the one a
		// source ahead of AniDB names is not downloaded yet; Sources says
		// which of the two is meant to be shown.
		m.Poster, m.PosterExt = base.Poster, base.PosterExt
		if m.PosterURL == "" && (len(base.Poster) > 0 || base.PosterURL != "") {
			m.PosterURL, m.Sources["poster"] = base.PosterURL, src
		}
		posterURL(base.PosterURL)
		m.Fanart, m.Banner, m.Logo = base.Fanart, base.Banner, base.Logo
		str("fanart", &m.FanartURL, base.FanartURL, src)
		str("banner", &m.BannerURL, base.BannerURL, src)
		str("logo", &m.LogoURL, base.LogoURL, src)
		for k, b := range base.Episodes {
			e := m.Episodes[k]
			if e.Sources == nil {
				e.Sources = map[string]string{}
			}
			// The episode ID is AniDB's own.
			if b.EID != 0 {
				e.EID = b.EID
			}
			if e.Title == "" && b.Title != "" {
				e.Title, e.Sources["title"] = b.Title, src
			}
			if e.AirDate == "" && b.AirDate != "" {
				e.AirDate, e.Sources["air_date"] = b.AirDate, src
			}
			if e.Plot == "" && b.Plot != "" {
				e.Plot, e.Sources["plot"] = b.Plot, src
			}
			if e.Runtime == 0 && b.Runtime > 0 {
				e.Runtime, e.Sources["runtime"] = b.Runtime, src
			}
			if e.ThumbURL == "" && b.ThumbURL != "" {
				e.ThumbURL, e.Sources["thumb"] = b.ThumbURL, src
			}
			if len(e.Thumb.Data) == 0 {
				e.Thumb = b.Thumb
			}
			m.Episodes[k] = e
		}
	}
	for _, l := range after {
		apply(l)
	}
	if !any {
		return nil
	}
	return &m
}

var (
	htmlBreak  = regexp.MustCompile(`(?i)<br\s*/?>`)
	htmlTag    = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	blankLines = regexp.MustCompile(`\n{3,}`)
	sourceNote = regexp.MustCompile(`(?is)\n*\s*\(?(source|written by)\s*:[^\n]*$`)
	entities   = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#39;", "'", "&#039;", "'", "&apos;", "'", "&nbsp;", " ", "&mdash;", "—", "&ndash;", "–", "&hellip;", "…")
)

// StripHTML turns a description with HTML markup into plain text: <br>
// becomes a line break, every other tag is dropped, the five named
// entities are decoded, and a trailing "(Source: …)" line is removed.
//
// It runs on the overview of every episode, and most have no markup: each
// expression runs only on a text that holds a character it cannot match
// without.
func StripHTML(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if strings.Contains(s, "<") {
		s = htmlBreak.ReplaceAllString(s, "\n")
		s = htmlTag.ReplaceAllString(s, "")
	}
	s = entities.Replace(s)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	s = strings.Join(lines, "\n")
	if strings.Contains(s, "\n\n\n") {
		s = blankLines.ReplaceAllString(s, "\n\n")
	}
	// The colon of the note is on the last line: nothing but the rest of
	// that line follows it.
	if strings.Contains(s[strings.LastIndex(s, "\n")+1:], ":") {
		s = sourceNote.ReplaceAllString(s, "")
	}
	return strings.TrimSpace(s)
}
