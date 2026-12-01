package library

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/domain"
)

// DefaultTitleOrder is the default of setting metadata.title_language_order:
// English, then romanised Japanese, then Japanese.
var DefaultTitleOrder = []string{"en", "x-jat", "ja"}

// Meta is what AniDB's HTTP API said about an anime, reduced to what the
// sidecar files state. Provenance and fetch time stay in the database.
type Meta struct {
	// Title is the title in the preferred language; "" means the anime's
	// stored main title.
	Title         string
	OriginalTitle string
	Plot          string
	// StartDate and EndDate are as AniDB writes them: a full date, a year
	// and a month, or a year.
	StartDate string
	EndDate   string
	// Tags are tag names, heaviest first.
	Tags     []string
	Episodes map[EpisodeKey]EpisodeMeta
	// Poster is the poster image and PosterExt its extension without the
	// dot; empty unless image download is on and the image is cached.
	Poster    []byte
	PosterExt string
}

// EpisodeKey addresses an episode inside one anime.
type EpisodeKey struct {
	Kind   domain.EpKind
	Number int
}

// EpisodeMeta is the metadata of one episode.
type EpisodeMeta struct {
	EID     int
	Title   string
	AirDate string
	Plot    string
	// Runtime is in minutes.
	Runtime int
}

func (m *Meta) episode(kind domain.EpKind, number int) (EpisodeMeta, bool) {
	if m == nil {
		return EpisodeMeta{}, false
	}
	e, ok := m.Episodes[EpisodeKey{kind, number}]
	return e, ok
}

// PreferredTitle picks a title by language preference: for each language
// in order, the official title in it, else the main title when it is in
// that language. With no match it is the main title, then fallback.
// Synonyms and short titles are never chosen.
func PreferredTitle(titles []domain.Title, order []string, fallback string) string {
	for _, lang := range order {
		for _, typ := range []string{"official", "main"} {
			for _, t := range titles {
				if t.Lang == lang && t.Type == typ && t.Value != "" {
					return t.Value
				}
			}
		}
	}
	for _, t := range titles {
		if t.Type == "main" && t.Value != "" {
			return t.Value
		}
	}
	return fallback
}

// PreferredEpisodeTitle picks an episode title by language preference,
// then English, then romanised Japanese, then whatever comes first.
func PreferredEpisodeTitle(titles map[string]string, order []string) string {
	for _, lang := range append(append([]string(nil), order...), "en", "x-jat") {
		if v := titles[lang]; v != "" {
			return v
		}
	}
	best := ""
	for lang, v := range titles {
		if v != "" && (best == "" || lang < best) {
			best = lang
		}
	}
	return titles[best]
}

var (
	anidbLink = regexp.MustCompile(`https?://anidb\.net/\S+ \[([^\]]*)\]`)
	isoDate   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// CleanDescription turns an AniDB description into plain text: its inline
// links, written "http://anidb.net/ch123 [Name]", become the name, and its
// markup for italics is dropped.
func CleanDescription(s string) string {
	s = anidbLink.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("[i]", "", "[/i]", "", "[b]", "", "[/b]", "", "\r\n", "\n").Replace(s)
	return strings.TrimSpace(s)
}

type nfoWriter struct{ b bytes.Buffer }

func (w *nfoWriter) open(root string) {
	w.b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n<" + root + ">\n")
}

func (w *nfoWriter) el(name, value string) {
	w.b.WriteString("  <" + name + ">")
	_ = xml.EscapeText(&w.b, []byte(value))
	w.b.WriteString("</" + name + ">\n")
}

func (w *nfoWriter) opt(name, value string) {
	if value != "" {
		w.el(name, value)
	}
}

func (w *nfoWriter) close(root string) []byte {
	w.b.WriteString("</" + root + ">\n")
	return w.b.Bytes()
}

func yearOf(date string) int {
	if len(date) >= 4 {
		if y, err := strconv.Atoi(date[:4]); err == nil && y > 1900 {
			return y
		}
	}
	return 0
}

// status derives the show status from AniDB's dates, in the words Silo's
// showstatus.Normalize knows: "Ended", "Continuing", "Upcoming". "" when
// the dates do not say.
func status(m *Meta, now time.Time) string {
	today := now.UTC().Format("2006-01-02")
	switch {
	case isoDate.MatchString(m.EndDate) && m.EndDate < today:
		return "Ended"
	case isoDate.MatchString(m.StartDate) && m.StartDate > today:
		return "Upcoming"
	case isoDate.MatchString(m.StartDate):
		return "Continuing"
	}
	return ""
}

// MaxNFOTags is the number of tags a tvshow.nfo carries.
const MaxNFOTags = 12

// TVShowNFO renders the tvshow.nfo of a show as of now.
//
// It carries the title, the original title, the year and the AniDB ID,
// and, once the anime's AniDB metadata was fetched, the plot, the premiere
// date, the status and the heaviest tags. It deliberately carries no tvdb,
// tmdb or imdb ID: Silo merges shows across libraries on those, and
// several AniDB anime share one TVDB series. Silo's reader keeps only tmdb,
// tvdb and imdb <uniqueid> types, so the anidb one is ignored there and
// remains for other tools. Tags are written as <tag>, not as <genre>:
// AniDB's tags are not genres, and mapping them needs a curated list Kura
// does not have.
func TVShowNFO(a Anime) []byte { return tvShowNFO(a, time.Time{}) }

func tvShowNFO(a Anime, now time.Time) []byte {
	var w nfoWriter
	w.open("tvshow")
	title, orig, year := a.Title, a.OriginalTitle, a.Year
	if m := a.Meta; m != nil {
		if m.Title != "" {
			title = m.Title
		}
		if m.OriginalTitle != "" {
			orig = m.OriginalTitle
		}
		if year == 0 {
			year = yearOf(m.StartDate)
		}
	}
	w.el("title", title)
	if orig == "" {
		orig = a.Title
	}
	w.el("originaltitle", orig)
	if m := a.Meta; m != nil {
		w.opt("plot", m.Plot)
	}
	if year > 0 {
		w.el("year", strconv.Itoa(year))
	}
	if m := a.Meta; m != nil {
		if isoDate.MatchString(m.StartDate) {
			w.el("premiered", m.StartDate)
		}
		if !now.IsZero() {
			w.opt("status", status(m, now))
		}
		for i, t := range m.Tags {
			if i == MaxNFOTags {
				break
			}
			w.el("tag", t)
		}
	}
	// A provisional anime has no AniDB ID to state; the element appears
	// when the anime is bound to one.
	if a.AID > 0 {
		fmt.Fprintf(&w.b, "  <uniqueid type=\"anidb\" default=\"true\">%d</uniqueid>\n", a.AID)
	}
	return w.close("tvshow")
}

// SeasonNFO renders the season.nfo of a season folder. Silo's reader
// honours <title> (or <seasonname>), <plot>, <seasonnumber> and
// <premiered>. Season 0 is named "Specials"; season 1 carries the anime's
// premiere date and no title, so Silo's own "Season 1" stands.
func SeasonNFO(season int, m *Meta) []byte {
	var w nfoWriter
	w.open("season")
	if season == 0 {
		w.el("title", "Specials")
	}
	w.el("seasonnumber", strconv.Itoa(season))
	if season == 1 && m != nil && isoDate.MatchString(m.StartDate) {
		w.el("premiered", m.StartDate)
	}
	return w.close("season")
}

// EpisodeNFO renders the .nfo of one published episode link: title,
// season and episode as the link's name states them, air date, plot,
// runtime in minutes and the AniDB episode ID. Silo checks the declared
// season and episode against the file name and prefers the file name, so
// they are written to agree with it.
func EpisodeNFO(season, number int, e EpisodeMeta) []byte {
	var w nfoWriter
	w.open("episodedetails")
	w.opt("title", e.Title)
	w.el("season", strconv.Itoa(season))
	w.el("episode", strconv.Itoa(number))
	if isoDate.MatchString(e.AirDate) {
		w.el("aired", e.AirDate)
	}
	w.opt("plot", e.Plot)
	if e.Runtime > 0 {
		w.el("runtime", strconv.Itoa(e.Runtime))
	}
	if e.EID > 0 {
		fmt.Fprintf(&w.b, "  <uniqueid type=\"anidb\" default=\"true\">%d</uniqueid>\n", e.EID)
	}
	return w.close("episodedetails")
}
