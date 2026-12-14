package library

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/crowquillx/kura/internal/domain"
)

// The show ID modes of a franchise presentation: which provider ID the
// tvshow.nfo of a show carries. ADR 0022 has the reasons and the costs.
const (
	// ShowIDNone writes no provider ID. The media server then keeps the
	// show apart from every other library, and asks no ID-keyed
	// integration (marker providers among them) about it.
	ShowIDNone = "none"
	// ShowIDSyntheticIMDb writes the show's stored synthetic IMDb ID: an
	// ID in IMDb's form that no real title has.
	ShowIDSyntheticIMDb = "synthetic_imdb"
	// ShowIDTMDB writes the TMDB series ID of the show's first member.
	ShowIDTMDB = "tmdb"
)

// ValidShowIDMode reports whether mode names a show ID mode.
func ValidShowIDMode(mode string) bool {
	return mode == ShowIDNone || mode == ShowIDSyntheticIMDb || mode == ShowIDTMDB
}

// MaxSyntheticShowID is the highest show row ID a synthetic IMDb ID can
// carry: six digits.
const MaxSyntheticShowID = 999_999

// MaxShowIDSalt is the highest installation salt: three digits.
const MaxShowIDSalt = 999

// SyntheticIMDb builds the synthetic IMDb ID of a show: "tt", a 9, the
// installation's salt in three digits and the show's row ID in six.
// "tt9417000012" is show 12 of the installation with salt 417.
//
// IMDb numbers its titles upwards from tt0000001 and has not reached nine
// digits; an ID of ten digits that starts with 9 is at least 9,000,000,000,
// so it names no title and will name none for a long time. The salt keeps
// two Kura installations that feed one media server apart, unless they drew
// the same one of a thousand.
func SyntheticIMDb(salt int, showID int64) (string, error) {
	if salt < 0 || salt > MaxShowIDSalt {
		return "", fmt.Errorf("show ID salt %d is not between 0 and %d", salt, MaxShowIDSalt)
	}
	if showID < 1 || showID > MaxSyntheticShowID {
		return "", fmt.Errorf("show %d has no synthetic ID: only shows 1 to %d fit its six digits", showID, MaxSyntheticShowID)
	}
	return fmt.Sprintf("tt9%03d%06d", salt, showID), nil
}

var syntheticIMDb = regexp.MustCompile(`^tt9\d{9}$`)

// IsSyntheticIMDb reports whether id has the form of a synthetic show ID.
func IsSyntheticIMDb(id string) bool { return syntheticIMDb.MatchString(id) }

// UniqueID is one <uniqueid> of a tvshow.nfo.
type UniqueID struct {
	Type  string
	Value string
}

// ShowIDError is a show whose ID mode could not be honoured.
type ShowIDError struct {
	// ShowID is 0 for a show the plan creates.
	ShowID int64  `json:"show_id"`
	Show   string `json:"show"`
	Mode   string `json:"mode"`
	Error  string `json:"error"`
}

// TMDBShowID says what show ID mode "tmdb" writes for a show with these
// members, the first of them first: the TMDB series of the first member.
// It refuses, with the reason, when a reference library holds the show's
// franchise (the media server would merge the two shows into one item) and
// when the datasets tie the first member to no TMDB series.
func TMDBShowID(members []*Anime) (id string, problem string) {
	for _, m := range members {
		if m.OwnedBy != "" {
			return "", fmt.Sprintf("refused: the reference library %q holds this franchise (AniDB anime %d), and a media server that has both would merge this show with that one on the TMDB ID", m.OwnedBy, m.AID)
		}
	}
	if len(members) == 0 {
		return "", "the show has no member to take a TMDB series from"
	}
	first := members[0]
	if first.TMDBSeries == "" {
		return "", fmt.Sprintf("the datasets tie the show's first member (AniDB anime %d) to no TMDB series", first.AID)
	}
	if _, err := strconv.ParseUint(first.TMDBSeries, 10, 63); err != nil {
		return "", fmt.Sprintf("the TMDB series ID of AniDB anime %d is not a number", first.AID)
	}
	return first.TMDBSeries, ""
}

// showUniqueIDs is what the tvshow.nfo of a show carries under its ID mode.
// members are the show's published members by season number.
func showUniqueIDs(presentationMode string, sh *fshow, members []*Anime) (ids []UniqueID, problem string) {
	mode := sh.idMode
	if mode == "" {
		mode = presentationMode
	}
	switch mode {
	case ShowIDSyntheticIMDb:
		// A show this plan creates has no row ID yet. The application
		// assigns the ID once the show is stored and plans again.
		if sh.synthetic != "" {
			return []UniqueID{{Type: "imdb", Value: sh.synthetic}}, ""
		}
		if sh.id != 0 {
			return nil, "no synthetic ID is stored for the show yet; it is assigned at the next publish"
		}
	case ShowIDTMDB:
		id, problem := TMDBShowID(members)
		if problem != "" {
			return nil, problem
		}
		return []UniqueID{{Type: "tmdb", Value: id}}, ""
	}
	return nil, ""
}

// DecodeSeasonZero is the inverse of SeasonZeroNumber: the season, the kind
// and the AniDB number behind an episode number of a show's Season 00.
func DecodeSeasonZero(number int) (season int, kind domain.EpKind, n int, ok bool) {
	if number < 1 {
		return 0, "", 0, false
	}
	block, rest := number/seasonZeroBlock, number%seasonZeroBlock
	if block > seasonZeroMaxBlock {
		return 0, "", 0, false
	}
	offset := 0
	switch {
	case rest < seasonZeroCredits:
		kind = domain.KindSpecial
	case rest < seasonZeroTrailers:
		kind, offset = domain.KindCredit, seasonZeroCredits
	case rest < seasonZeroParodies:
		kind, offset = domain.KindTrailer, seasonZeroTrailers
	case rest < seasonZeroOther:
		kind, offset = domain.KindParody, seasonZeroParodies
	default:
		kind, offset = domain.KindOther, seasonZeroOther
	}
	if n = rest - offset; n < 1 {
		return 0, "", 0, false
	}
	return block + 1, kind, n, true
}

// TMDBLayoutProblem says why a show in mode tmdb would have its files put
// on the wrong episodes by a media server that numbers the show by TMDB,
// and is "" when it would not. members are the show's anime and seasons
// their stored season numbers, in the same order, first member first. A
// member is in order when TMDB's season of the same number is exactly that
// anime (Anime.TMDBSeason), or when TMDB places none of it in a numbered
// season and has no season of that number, so its files land on episodes
// of their own. Season 00 is not compared: its numbers are Kura's own
// (SeasonZeroNumber). The problems of TMDBShowID come first.
func TMDBLayoutProblem(members []*Anime, seasons []int) string {
	series, problem := TMDBShowID(members)
	if problem != "" {
		return problem
	}
	if len(seasons) != len(members) {
		return "the show's seasons are not known"
	}
	tmdbHas := map[int]bool{}
	for _, n := range members[0].TMDBSeasons {
		tmdbHas[n] = true
	}
	for i, m := range members {
		n := seasons[i]
		if m.TMDBSeries == series && m.TMDBSeason == n {
			continue
		}
		placed := m.TMDBSeries == series && m.TMDBPlaced
		if !placed && !tmdbHas[n] {
			continue
		}
		switch {
		case placed && m.TMDBSeason > 0:
			return fmt.Sprintf("season %d (AniDB anime %d) is TMDB season %d", n, m.AID, m.TMDBSeason)
		case placed:
			return fmt.Sprintf("TMDB does not number season %d (AniDB anime %d) as one season of its own with the same episode numbers", n, m.AID)
		default:
			return fmt.Sprintf("TMDB's season %d is not season %d (AniDB anime %d) of this show", n, n, m.AID)
		}
	}
	return ""
}
