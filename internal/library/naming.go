package library

// The naming rules of presentation mode "franchise". They mirror the layout
// of the owner's Silo plugin that builds the main anime library from Shoko
// data (silo-shoko-plugin, MIT License, Copyright (c) 2026 crowquillx):
// internal/topology/plan.go for the path segments and
// internal/topology/group.go for the Season 00 numbers. The rules were
// re-implemented here against AniDB identifiers; README.md lists each one
// with its source.

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/domain"
)

// MaxNameBytes is the longest path component the planner writes.
const MaxNameBytes = 255

// CleanSegment makes a title one path component the way the plugin's
// cleanSegment does: each of / \ : * ? " < > | and each control character
// becomes one underscore, everything else is kept, and spaces and dots are
// trimmed from both ends (Silo's scanner skips a folder that starts with a
// dot). An empty result is "Unknown".
func CleanSegment(value string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(value) {
		switch {
		case strings.ContainsRune(`/\:*?"<>|`, r), unicode.IsControl(r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(strings.Trim(strings.TrimSpace(b.String()), "."))
	if out == "" {
		return "Unknown"
	}
	return out
}

// truncateBytes cuts s to at most n bytes on a rune boundary and trims the
// spaces the cut leaves.
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n < 0 {
		n = 0
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimSpace(s[:n])
}

// RootSegment is the show folder of a franchise: "<title> (<year>)". The
// year is left out when it is unknown or when the title already ends the
// same way, as the plugin's rootSegment does.
func RootSegment(title string, year int) string {
	title = CleanSegment(title)
	if year <= 0 {
		return truncateBytes(title, MaxNameBytes)
	}
	token := fmt.Sprintf("(%d)", year)
	if strings.Contains(title, token) {
		return truncateBytes(title, MaxNameBytes)
	}
	return truncateBytes(title, MaxNameBytes-len(token)-1) + " " + token
}

// partToken matches what Silo reads as a part of a split file ("Part 2",
// "CD1", "pt.3"). The plugin removes such a token from the title in a file
// name, so that a season called "… Part 2" is not taken for the second half
// of one episode; the season's own title keeps it.
var partToken = regexp.MustCompile(`(?i)(?:^|[.\-_\s])(?:cd|disc|part|pt)(?:\s*|[._-]?)\d{1,2}(?:$|[.\-_\s])`)

// FileTitle is the title a file name carries: the member's title cleaned
// like a folder name and then without split-part tokens, in that order, as
// the plugin's fileTitle does (so "Part 1: Name", cleaned to "Part 1_ Name",
// loses its token too).
func FileTitle(title string) string {
	title = CleanSegment(title)
	for i := 0; i < 8; i++ {
		next := strings.Join(strings.Fields(partToken.ReplaceAllString(title, " ")), " ")
		if next == title || next == "" {
			break
		}
		title = next
	}
	return CleanSegment(title)
}

// The Season 00 numbering of the plugin (internal/topology/group.go): every
// member of a show has a block of 1000 numbers, and inside the block each
// episode kind has a range. The number is derived from the episode, not
// counted, so it does not move when other files appear. Silo reads at most
// five digits after E, which leaves 100 blocks.
const (
	seasonZeroBlock    = 1000
	seasonZeroMaxBlock = 99
	seasonZeroCredits  = 400
	seasonZeroTrailers = 600
	seasonZeroParodies = 800
	seasonZeroOther    = 900
)

// SeasonZeroNumber is the Season 00 episode number of a non-regular episode
// of the member published as season:
//
//	(season-1) * 1000 + offset + AniDB number
//
// with offset 0 for specials (S), 400 for credits (C), 600 for trailers
// (T), 800 for parodies (P) and 900 for others (O). So S00E01 is special 1
// of season 1, S00E1401 is credit 1 of season 2, and S00E9902 is "other" 2
// of season 10. ok is false when the number does not fit its range, where
// the plugin would let it run into the next one: Kura does not publish a
// link under a number that could mean two episodes.
func SeasonZeroNumber(season int, kind domain.EpKind, number int) (n int, ok bool) {
	if season < 1 || season-1 > seasonZeroMaxBlock || number < 1 {
		return 0, false
	}
	var offset, room int
	switch kind {
	case domain.KindSpecial:
		offset, room = 0, seasonZeroCredits
	case domain.KindCredit:
		offset, room = seasonZeroCredits, seasonZeroTrailers-seasonZeroCredits
	case domain.KindTrailer:
		offset, room = seasonZeroTrailers, seasonZeroParodies-seasonZeroTrailers
	case domain.KindParody:
		offset, room = seasonZeroParodies, seasonZeroOther-seasonZeroParodies
	case domain.KindOther:
		offset, room = seasonZeroOther, seasonZeroBlock-seasonZeroOther
	default:
		return 0, false
	}
	if number >= room {
		return 0, false
	}
	return (season-1)*seasonZeroBlock + offset + number, true
}

// EpisodeTag is the identity a franchise file name carries after its
// SxxEyy token: the AniDB anime ID and the AniDB episode label ("7", "S2",
// "C1", or "1-2" for a file of several episodes). It follows the plugin's
// "[AniDB Anime=N]" marker, which other plugins read from the path. The
// label is used, not the AniDB episode ID: the ID may arrive after the
// first publish, and a name that changed then would move the link.
func EpisodeTag(aid int, label string) string {
	if aid <= 0 {
		return ""
	}
	return fmt.Sprintf(" [AniDB Anime=%d] [AniDB Episode=%s]", aid, label)
}
