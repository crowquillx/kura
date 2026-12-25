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
	"github.com/crowquillx/kura/internal/publish"
)

// DefaultTitleOrder is the default of setting metadata.title_language_order:
// English, then romanised Japanese, then Japanese.
var DefaultTitleOrder = []string{"en", "x-jat", "ja"}

// Image is one picture from Kura's image cache: its extension without the
// dot and either its bytes, or how to read them (Load) with the checksum and
// size they must have.
type Image struct {
	Data []byte
	Ext  string
	Load func() ([]byte, error)
	Sum  string // publish.SumContent of what Load returns
	Size int64
	// Unreadable marks an image the cache should hold and does not hold
	// intact. It is never written; a copy published earlier stays, and only
	// where there is none does Else take its place.
	Unreadable bool
	Else       *Image
}

func (i Image) ok() bool {
	return i.Ext != "" && (len(i.Data) > 0 || i.Load != nil || i.Unreadable)
}

// Or returns the image, or alt when there is none. Behind an unreadable
// image alt is what to publish where no copy of it is published.
func (i Image) Or(alt Image) Image {
	switch {
	case !i.ok():
		return alt
	case !i.Unreadable || !alt.ok():
		return i
	case i.Else != nil:
		alt = i.Else.Or(alt)
	}
	i.Else = &alt
	return i
}

// sidecar is the published file of an image; stem is its path without the
// extension.
func (i Image) sidecar(stem, key string) publish.Sidecar {
	f := publish.Sidecar{RelPath: stem + "." + i.Ext, Key: key, Content: i.Data, Load: i.Load, Sum: i.Sum, Size: i.Size, Keep: i.Unreadable}
	if i.Unreadable && i.Else != nil {
		e := i.Else.sidecar(stem, key)
		f.Else = &e
	}
	return f
}

// Meta is what Kura knows about an anime beyond its dataset record, reduced
// to what the sidecar files state. It is merged from AniDB (when
// configured), AniList and ani.zip by Merge; Sources says which source each
// field came from.
type Meta struct {
	// Title is the title in the preferred language; "" means the anime's
	// stored main title.
	Title         string
	OriginalTitle string
	Plot          string
	// StartDate and EndDate are a full date, a year and a month, or a year.
	StartDate string
	EndDate   string
	// Status is "Ended", "Continuing" or "Upcoming" when a source states
	// it; "" derives it from the dates.
	Status string
	// Tags are tag names, heaviest first. Genres are a source's own genre
	// list.
	Tags    []string
	Genres  []string
	Studios []string
	// Rating is on a scale of 0 to 10; 0 means unknown. RatingSource names
	// who gave it.
	Rating       float64
	RatingSource string
	Episodes     map[EpisodeKey]EpisodeMeta
	// Poster is the poster image and PosterExt its extension without the
	// dot; empty unless the image is in Kura's cache.
	Poster    []byte
	PosterExt string
	// PosterImage goes before Poster when the image cache has one.
	PosterImage Image
	Fanart      Image
	Banner      Image
	// Logo is a transparent title logo, published as clearlogo.<ext>.
	Logo Image
	// SeasonPoster is the poster of the anime's own season at TMDB, and
	// SpecialsPoster the poster of that series' specials. Either stands
	// in for Poster in a season folder when it is in the cache.
	SeasonPoster   Image
	SpecialsPoster Image
	// PosterURL, FanartURL, BannerURL and LogoURL are where the images
	// come from. The planner never reads them: the application fills
	// Poster, Fanart, Banner and Logo from its cache.
	PosterURL string
	FanartURL string
	BannerURL string
	LogoURL   string
	// SeasonPosterURL and SpecialsPosterURL are where SeasonPoster and
	// SpecialsPoster come from.
	SeasonPosterURL   string
	SpecialsPosterURL string
	// PosterURLs is every source's poster URL, in the order the sources
	// are read; PosterURL is the first of them. The application shows the
	// first one its cache holds, so a poster of a source further down
	// stands in while the preferred one is not downloaded.
	PosterURLs []string
	// Sources maps a field name ("title", "plot", "start_date", …) to the
	// source that supplied it: "anidb", "anilist", "ani.zip" or "dataset".
	Sources map[string]string
}

func (m *Meta) poster() Image {
	if m == nil {
		return Image{}
	}
	return m.PosterImage.Or(Image{Data: m.Poster, Ext: m.PosterExt})
}

// fanart is the show's backdrop. A banner never stands in for it: a strip
// of 1900 by 400 pixels makes a poor backdrop, and Silo reads banner.<ext>
// as a banner of its own.
func (m *Meta) fanart() Image {
	if m == nil {
		return Image{}
	}
	return m.Fanart
}

func (m *Meta) banner() Image {
	if m == nil {
		return Image{}
	}
	return m.Banner
}

// seasonPoster is the poster of the season folder this anime fills: its
// own season poster when there is one, else its poster.
func (m *Meta) seasonPoster() Image {
	if m == nil {
		return Image{}
	}
	return m.SeasonPoster.Or(m.poster())
}

// specialsPoster is the poster of a Season 00 this anime leads: the
// specials poster when there is one, else its poster.
func (m *Meta) specialsPoster() Image {
	if m == nil {
		return Image{}
	}
	return m.SpecialsPoster.Or(m.poster())
}

// logo is the show's title logo. Silo reads clearlogo.<ext> (or
// logo.<ext>) beside tvshow.nfo as the series logo.
func (m *Meta) logo() Image {
	if m == nil {
		return Image{}
	}
	return m.Logo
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
	// Thumb is the episode's still from the image cache; ThumbURL is where
	// it comes from.
	Thumb    Image
	ThumbURL string
	// Sources maps "title", "air_date", "plot", "runtime" and "thumb" to
	// the source that supplied the value.
	Sources map[string]string
}

// worthAnNFO reports whether there is anything to say about the episode
// beyond its numbers, which the file name states already.
func (e EpisodeMeta) worthAnNFO() bool {
	return e.Title != "" || e.Plot != "" || e.AirDate != "" || e.Runtime > 0 || e.EID > 0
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
	if m.Status != "" {
		return m.Status
	}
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
	}
	// The release date is the best known one (ReleaseDate), so that Silo's
	// year and release-date sorts have a value as soon as any source, an
	// episode's air date included, knows one.
	released, _ := ReleaseDate(&a)
	if year == 0 {
		year = yearOf(released)
	}
	w.el("title", title)
	if orig == "" {
		orig = a.Title
	}
	w.el("originaltitle", orig)
	w.el("sorttitle", SortTitle(title))
	if m := a.Meta; m != nil {
		w.opt("plot", m.Plot)
	}
	if year > 0 {
		w.el("year", strconv.Itoa(year))
	}
	if isoDate.MatchString(released) {
		w.el("premiered", released)
	}
	if m := a.Meta; m != nil {
		if !now.IsZero() {
			w.opt("status", status(m, now))
		}
		for i, t := range m.Tags {
			if i == MaxNFOTags {
				break
			}
			w.el("tag", t)
		}
		w.showFacts(m)
	}
	// A provisional anime has no AniDB ID to state; the element appears
	// when the anime is bound to one.
	if a.AID > 0 {
		fmt.Fprintf(&w.b, "  <uniqueid type=\"anidb\" default=\"true\">%d</uniqueid>\n", a.AID)
	}
	return w.close("tvshow")
}

// SeasonNFO renders the season.nfo of a season folder of anime a (nil for
// the specials of a franchise show). Silo's reader honours <title> (or
// <seasonname>), <plot>, <seasonnumber> and <premiered> or <aired>; it
// reads no <year> there. Season 0 is named "Specials"; season 1 carries
// the anime's premiere date (ReleaseDate, when it is a full date) and no
// title, so Silo's own "Season 1" stands.
func SeasonNFO(season int, a *Anime) []byte {
	var w nfoWriter
	w.open("season")
	if season == 0 {
		w.el("title", "Specials")
	}
	w.el("seasonnumber", strconv.Itoa(season))
	if season == 1 && a != nil {
		if d, _ := ReleaseDate(a); isoDate.MatchString(d) {
			w.el("premiered", d)
		}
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

// SortTitle is the title a show sorts under: the title without a leading
// English article.
func SortTitle(title string) string {
	for _, article := range []string{"The ", "A ", "An "} {
		if len(title) > len(article) && strings.EqualFold(title[:len(article)], article) {
			return title[len(article):]
		}
	}
	return title
}

// showFacts writes the genres, the studios and the rating of a show.
// Silo's reader takes <genre> and <studio> as lists, and a rating from
// <ratings><rating name max><value>.
func (w *nfoWriter) showFacts(m *Meta) {
	for _, g := range m.Genres {
		w.el("genre", g)
	}
	for _, st := range m.Studios {
		w.el("studio", st)
	}
	if m.Rating > 0 {
		name := m.RatingSource
		if name == "" {
			name = "kura"
		}
		w.b.WriteString("  <ratings>\n    <rating name=\"")
		_ = xml.EscapeText(&w.b, []byte(name))
		fmt.Fprintf(&w.b, "\" max=\"10\" default=\"true\">\n      <value>%.1f</value>\n    </rating>\n  </ratings>\n", m.Rating)
	}
}

// FranchiseNFO renders the tvshow.nfo of a franchise show: the stored
// title and year of the show, and the facts of its members. The plot, the
// original title, the studios and the rating are the first member's; the
// premiere date is the earliest full release date of any member
// (ReleaseDate); the year is the stored one, or when none is stored (a show
// published before any date was known) the year of the earliest member's
// release, so that Silo's year sort has one; the status is "Continuing" while any
// member is, "Upcoming" when none has aired, else "Ended"; the genres are
// every member's. It carries a <uniqueid> only for the IDs handed to it,
// which is none unless the show's ID mode asks for one (ADR 0022): a
// franchise is not one AniDB anime, and Silo's reader keeps only tmdb, tvdb
// and imdb IDs.
func FranchiseNFO(title string, year int, members []*Anime, now time.Time, ids ...UniqueID) []byte {
	var w nfoWriter
	w.open("tvshow")
	w.el("title", title)
	var lead *Meta
	for _, a := range members {
		if a.Meta != nil {
			lead = a.Meta
			break
		}
	}
	orig := ""
	if len(members) > 0 {
		orig = members[0].OriginalTitle
	}
	if lead != nil && lead.OriginalTitle != "" && members[0].Meta == lead {
		orig = lead.OriginalTitle
	}
	if orig == "" {
		orig = title
	}
	w.el("originaltitle", orig)
	w.el("sorttitle", SortTitle(title))
	if lead != nil {
		w.opt("plot", lead.Plot)
	}
	premiered, earliest := "", ""
	for _, a := range members {
		d, _ := ReleaseDate(a)
		if d != "" && (earliest == "" || d < earliest) {
			earliest = d
		}
		if isoDate.MatchString(d) && (premiered == "" || d < premiered) {
			premiered = d
		}
	}
	if year == 0 {
		year = yearOf(earliest)
	}
	if year > 0 {
		w.el("year", strconv.Itoa(year))
	}
	states := map[string]int{}
	var genres, tags []string
	seen := map[string]bool{}
	known := 0
	for _, a := range members {
		m := a.Meta
		if m == nil {
			continue
		}
		known++
		states[status(m, now)]++
		for _, g := range m.Genres {
			if !seen["g:"+g] {
				seen["g:"+g] = true
				genres = append(genres, g)
			}
		}
		for _, t := range m.Tags {
			if !seen["t:"+t] && len(tags) < MaxNFOTags {
				seen["t:"+t] = true
				tags = append(tags, t)
			}
		}
	}
	w.opt("premiered", premiered)
	if !now.IsZero() && known > 0 {
		switch {
		case states["Continuing"] > 0:
			w.el("status", "Continuing")
		case states["Ended"] > 0:
			w.el("status", "Ended")
		case states["Upcoming"] > 0:
			w.el("status", "Upcoming")
		}
	}
	for _, t := range tags {
		w.el("tag", t)
	}
	if lead != nil {
		all := *lead
		all.Genres = genres
		w.showFacts(&all)
	}
	for i, id := range ids {
		w.b.WriteString("  <uniqueid type=\"")
		_ = xml.EscapeText(&w.b, []byte(id.Type))
		w.b.WriteString("\"")
		if i == 0 {
			w.b.WriteString(" default=\"true\"")
		}
		w.b.WriteString(">")
		_ = xml.EscapeText(&w.b, []byte(id.Value))
		w.b.WriteString("</uniqueid>\n")
	}
	return w.close("tvshow")
}

// MemberSeasonNFO renders the season.nfo of one member of a franchise
// show: the member's own title as the season title, its description and
// its premiere date (ReleaseDate, when it is a full date).
func MemberSeasonNFO(season int, a *Anime) []byte {
	var w nfoWriter
	w.open("season")
	w.el("title", MemberTitle(a))
	w.el("seasonnumber", strconv.Itoa(season))
	if m := a.Meta; m != nil {
		w.opt("plot", m.Plot)
	}
	if d, _ := ReleaseDate(a); isoDate.MatchString(d) {
		w.el("premiered", d)
	}
	return w.close("season")
}
