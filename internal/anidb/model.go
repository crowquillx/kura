package anidb

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/domain"
)

// Anime is what the HTTP API says about one anime.
type Anime struct {
	AID          int            `json:"aid"`
	Restricted   bool           `json:"restricted"`
	Type         string         `json:"type"`
	EpisodeCount int            `json:"episode_count"`
	StartDate    string         `json:"start_date"` // as AniDB writes it: YYYY-MM-DD, YYYY-MM or YYYY
	EndDate      string         `json:"end_date"`
	Titles       []domain.Title `json:"titles"`
	Description  string         `json:"description"`
	Picture      string         `json:"picture"` // file name only
	Ratings      Ratings        `json:"ratings"`
	Related      []Related      `json:"related"`
	Tags         []Tag          `json:"tags"`
	Episodes     []Episode      `json:"episodes"`
	// Warnings lists what the parser left out: an episode with an unknown
	// type, a relation without an ID.
	Warnings []string `json:"warnings,omitempty"`
}

// Ratings are AniDB's three ratings with their vote counts.
type Ratings struct {
	Permanent      float64 `json:"permanent,omitempty"`
	PermanentVotes int     `json:"permanent_votes,omitempty"`
	Temporary      float64 `json:"temporary,omitempty"`
	TemporaryVotes int     `json:"temporary_votes,omitempty"`
	Review         float64 `json:"review,omitempty"`
	ReviewVotes    int     `json:"review_votes,omitempty"`
}

// Related is one relation as the anime's own record states it.
type Related struct {
	AID int `json:"aid"`
	// Type is the relation in lower case with underscores: "sequel",
	// "prequel", "side_story", "parent_story", "summary", "full_story",
	// "alternative_version", "alternative_setting", "same_setting",
	// "character", "other".
	Type  string `json:"type"`
	Title string `json:"title"`
}

// Tag is one tag: the name and AniDB's weight for it (0 to 600).
type Tag struct {
	Name   string `json:"name"`
	Weight int    `json:"weight"`
}

// EpisodeTitle is one title of an episode.
type EpisodeTitle struct {
	Lang  string `json:"lang"`
	Value string `json:"value"`
}

// Episode is one episode of the HTTP API's episode list.
type Episode struct {
	EID    int           `json:"eid"`
	Kind   domain.EpKind `json:"kind"`
	Number int           `json:"number"`
	// EpNo is the number as AniDB writes it: "7", "S2", "C1".
	EpNo    string         `json:"epno"`
	Length  int            `json:"length_minutes"`
	AirDate string         `json:"air_date"`
	Titles  []EpisodeTitle `json:"titles"`
	Summary string         `json:"summary,omitempty"`
}

var fullDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Finished reports whether the anime has ended: it states a full end date
// that lies before now. Anything else is treated as still airing, which
// means the shorter re-fetch age.
func (a *Anime) Finished(now time.Time) bool {
	if a == nil || !fullDate.MatchString(a.EndDate) {
		return false
	}
	end, err := time.Parse("2006-01-02", a.EndDate)
	return err == nil && end.Before(now.UTC().Truncate(24*time.Hour))
}

// kindOfType maps the epno type attribute (1 to 6) to an episode kind.
// docs/research/anidb-identification.md, section 1.3.
var kindOfType = map[string]domain.EpKind{
	"1": domain.KindRegular, "2": domain.KindSpecial, "3": domain.KindCredit,
	"4": domain.KindTrailer, "5": domain.KindParody, "6": domain.KindOther,
}

// ParseEpNo reads an AniDB episode number, "7", "07", "S2", "C1", "T3",
// "P1" or "O4", into a kind and a number. typ is the numeric type when the
// source states one ("" otherwise); a prefix and a type that disagree are
// an error.
func ParseEpNo(epno, typ string) (domain.EpKind, int, error) {
	s := strings.ToUpper(strings.TrimSpace(epno))
	kind := domain.KindRegular
	if s != "" && s[0] >= 'A' && s[0] <= 'Z' {
		kind = domain.EpKind(s[:1])
		s = s[1:]
		if !domain.ValidKind(kind) || kind == domain.KindRegular {
			return "", 0, fmt.Errorf("anidb: episode number %q has an unknown prefix", epno)
		}
	}
	if typ = strings.TrimSpace(typ); typ != "" {
		want, ok := kindOfType[typ]
		if !ok {
			return "", 0, fmt.Errorf("anidb: episode type %q is not one of 1 to 6", typ)
		}
		if want != kind {
			return "", 0, fmt.Errorf("anidb: episode number %q does not fit type %s", epno, typ)
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 1_000_000 {
		return "", 0, fmt.Errorf("anidb: episode number %q is not a positive number", epno)
	}
	return kind, n, nil
}

// RelationType normalises a relation name: "Side Story" is "side_story".
func RelationType(raw string) string {
	s := strings.ToLower(strings.Join(strings.Fields(raw), "_"))
	if s == "" {
		return "other"
	}
	return s
}

type xmlTitle struct {
	Lang  string `xml:"http://www.w3.org/XML/1998/namespace lang,attr"`
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

type xmlRating struct {
	Count string `xml:"count,attr"`
	Value string `xml:",chardata"`
}

type xmlAnime struct {
	XMLName      xml.Name   `xml:"anime"`
	ID           string     `xml:"id,attr"`
	Restricted   string     `xml:"restricted,attr"`
	Type         string     `xml:"type"`
	EpisodeCount string     `xml:"episodecount"`
	StartDate    string     `xml:"startdate"`
	EndDate      string     `xml:"enddate"`
	Titles       []xmlTitle `xml:"titles>title"`
	Related      []struct {
		ID    string `xml:"id,attr"`
		Type  string `xml:"type,attr"`
		Title string `xml:",chardata"`
	} `xml:"relatedanime>anime"`
	Description string `xml:"description"`
	Ratings     struct {
		Permanent xmlRating `xml:"permanent"`
		Temporary xmlRating `xml:"temporary"`
		Review    xmlRating `xml:"review"`
	} `xml:"ratings"`
	Picture string `xml:"picture"`
	Tags    []struct {
		Weight string `xml:"weight,attr"`
		Name   string `xml:"name"`
	} `xml:"tags>tag"`
	Episodes []struct {
		ID   string `xml:"id,attr"`
		EpNo struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"epno"`
		Length  string     `xml:"length"`
		AirDate string     `xml:"airdate"`
		Titles  []xmlTitle `xml:"title"`
		Summary string     `xml:"summary"`
	} `xml:"episodes>episode"`
}

// RemoteError is an <error> document of the HTTP API.
type RemoteError struct {
	Code string
	Text string
}

func (e *RemoteError) Error() string { return "anidb: the HTTP API answered with an error: " + e.Text }

// banned reports whether the error document is the ban notice.
func (e *RemoteError) banned() bool {
	return e.Code == "500" || strings.Contains(strings.ToLower(e.Text), "banned")
}

func (e *RemoteError) notFound() bool {
	t := strings.ToLower(e.Text)
	return strings.Contains(t, "not found") || strings.Contains(t, "no such anime")
}

// rootElement returns the name of the document's root element.
func rootElement(body []byte) (xml.StartElement, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.StartElement{}, fmt.Errorf("%w: the body is not XML", ErrProtocol)
		}
		if se, ok := tok.(xml.StartElement); ok {
			return se, nil
		}
	}
}

func atoiOr0(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func floatOr0(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f < 0 || f > 10 {
		return 0
	}
	return f
}

// ParseAnime reads the reply of request=anime. An <error> document is
// returned as a *RemoteError. The input is untrusted: what cannot be read
// becomes a warning, not a failure, except a document that names no anime.
func ParseAnime(body []byte) (*Anime, error) {
	root, err := rootElement(body)
	if err != nil {
		return nil, err
	}
	switch root.Name.Local {
	case "error":
		var e struct {
			Code string `xml:"code,attr"`
			Text string `xml:",chardata"`
		}
		if err := xml.Unmarshal(body, &e); err != nil {
			return nil, fmt.Errorf("%w: unreadable error document", ErrProtocol)
		}
		return nil, &RemoteError{Code: strings.TrimSpace(e.Code), Text: clip(strings.TrimSpace(e.Text), 200)}
	case "anime":
	default:
		return nil, fmt.Errorf("%w: root element <%s>", ErrProtocol, clip(root.Name.Local, 40))
	}
	var x xmlAnime
	if err := xml.Unmarshal(body, &x); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	a := &Anime{AID: atoiOr0(x.ID), Restricted: strings.EqualFold(strings.TrimSpace(x.Restricted), "true"),
		Type: strings.TrimSpace(x.Type), EpisodeCount: atoiOr0(x.EpisodeCount),
		StartDate: strings.TrimSpace(x.StartDate), EndDate: strings.TrimSpace(x.EndDate),
		Description: strings.TrimSpace(x.Description), Picture: strings.TrimSpace(x.Picture),
		Titles: []domain.Title{}, Related: []Related{}, Tags: []Tag{}, Episodes: []Episode{}}
	if a.AID <= 0 {
		return nil, fmt.Errorf("%w: the anime element has no id", ErrProtocol)
	}
	if !ValidPictureName(a.Picture) {
		if a.Picture != "" {
			a.Warnings = append(a.Warnings, "picture name is not a plain file name; ignored")
		}
		a.Picture = ""
	}
	seenTitle := map[domain.Title]bool{}
	for _, t := range x.Titles {
		title := domain.Title{Lang: strings.TrimSpace(t.Lang), Type: strings.ToLower(strings.TrimSpace(t.Type)), Value: strings.TrimSpace(t.Value)}
		if title.Value == "" || seenTitle[title] {
			continue
		}
		seenTitle[title] = true
		a.Titles = append(a.Titles, title)
	}
	a.Ratings = Ratings{Permanent: floatOr0(x.Ratings.Permanent.Value), PermanentVotes: atoiOr0(x.Ratings.Permanent.Count),
		Temporary: floatOr0(x.Ratings.Temporary.Value), TemporaryVotes: atoiOr0(x.Ratings.Temporary.Count),
		Review: floatOr0(x.Ratings.Review.Value), ReviewVotes: atoiOr0(x.Ratings.Review.Count)}
	seenRel := map[int]bool{}
	for _, r := range x.Related {
		id := atoiOr0(r.ID)
		if id <= 0 || id == a.AID || seenRel[id] {
			a.Warnings = append(a.Warnings, "a related anime without a usable id was left out")
			continue
		}
		seenRel[id] = true
		a.Related = append(a.Related, Related{AID: id, Type: RelationType(r.Type), Title: strings.TrimSpace(r.Title)})
	}
	seenTag := map[string]bool{}
	for _, t := range x.Tags {
		name := strings.TrimSpace(t.Name)
		if name == "" || seenTag[name] {
			continue
		}
		seenTag[name] = true
		a.Tags = append(a.Tags, Tag{Name: name, Weight: atoiOr0(t.Weight)})
	}
	sort.SliceStable(a.Tags, func(i, j int) bool {
		if a.Tags[i].Weight != a.Tags[j].Weight {
			return a.Tags[i].Weight > a.Tags[j].Weight
		}
		return a.Tags[i].Name < a.Tags[j].Name
	})
	seenEID, seenRef := map[int]bool{}, map[domain.EpisodeRef]bool{}
	for _, e := range x.Episodes {
		eid := atoiOr0(e.ID)
		kind, n, err := ParseEpNo(e.EpNo.Value, e.EpNo.Type)
		ref := domain.EpisodeRef{AID: a.AID, Kind: kind, Number: n}
		if eid <= 0 || err != nil || seenEID[eid] || seenRef[ref] {
			a.Warnings = append(a.Warnings, fmt.Sprintf("episode %q (id %q) was left out", clip(e.EpNo.Value, 20), clip(e.ID, 20)))
			continue
		}
		seenEID[eid], seenRef[ref] = true, true
		ep := Episode{EID: eid, Kind: kind, Number: n, EpNo: ref.Label(), Length: atoiOr0(e.Length),
			AirDate: strings.TrimSpace(e.AirDate), Summary: strings.TrimSpace(e.Summary), Titles: []EpisodeTitle{}}
		seen := map[EpisodeTitle]bool{}
		for _, t := range e.Titles {
			et := EpisodeTitle{Lang: strings.TrimSpace(t.Lang), Value: strings.TrimSpace(t.Value)}
			if et.Value == "" || seen[et] {
				continue
			}
			seen[et] = true
			ep.Titles = append(ep.Titles, et)
		}
		a.Episodes = append(a.Episodes, ep)
	}
	rank := map[domain.EpKind]int{"R": 0, "S": 1, "C": 2, "T": 3, "P": 4, "O": 5}
	sort.SliceStable(a.Episodes, func(i, j int) bool {
		if a.Episodes[i].Kind != a.Episodes[j].Kind {
			return rank[a.Episodes[i].Kind] < rank[a.Episodes[j].Kind]
		}
		return a.Episodes[i].Number < a.Episodes[j].Number
	})
	return a, nil
}

var pictureName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}\.(?:jpg|jpeg|png|webp|gif)$`)

// ValidPictureName reports whether name is a plain image file name. The
// name becomes part of a URL and of a cache path, so nothing else passes.
func ValidPictureName(name string) bool { return pictureName.MatchString(name) }
