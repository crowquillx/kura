// Package mapping parses community anime mapping datasets into Kura's shared
// types and resolves between AniDB episode coordinates and provider
// coordinates.
//
// The package is pure: it reads from io.Reader values handed to it, keeps no
// global state and touches neither a database nor the network. See README.md
// in this directory for the formats, the segment model and the merge rules.
package mapping

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
)

// Dataset names, as stored in domain.Segment.Source.
const (
	SourceAnimeLists = "anime-lists"
	SourceAnimap     = "animap"
	SourceAOD        = "aod"
	SourceAniBridge  = "anibridge"
	SourceUser       = "user"
)

// Segment states.
const (
	StateMapped  = "mapped"
	StateAbsent  = "absent"
	StateDefault = "default"
)

// Orderings.
const (
	OrderingAired    = "aired"
	OrderingAbsolute = "absolute"
	OrderingEntry    = "entry"
)

// Object kinds.
const (
	ObjSeries = "series"
	ObjMovie  = "movie"
	ObjAnime  = "anime"
)

// Confidence values of an effective segment or a resolver result.
const (
	ConfVerified = "verified" // user override
	ConfAgreed   = "agreed"   // two or more sources give the same coordinates
	ConfSingle   = "single"   // one source
	ConfDefault  = "default"  // the only evidence is an inherited default
	ConfConflict = "conflict" // sources disagree; the winner was chosen by rank
	ConfDerived  = "derived"  // computed by the resolver, stated by no dataset
)

// maxEpisode bounds every episode number accepted from a dataset. Anything
// larger is treated as malformed. It also keeps arithmetic far from overflow.
const maxEpisode = 1_000_000

// Dataset is the parsed form of one mapping file.
type Dataset struct {
	Source   string
	Anime    []domain.AnimeRecord
	Episodes []domain.EpisodeRecord
	Segments []domain.Segment
	// Warnings lists rows that were skipped or repaired. A warning never
	// aborts a parse.
	Warnings []string
	// Stats holds row counts: "anime", "episodes", "episodes_with_eid",
	// "links", "segments", "segments.<provider>.<state>", "warnings" and
	// parser-specific keys.
	Stats map[string]int
}

func (d *Dataset) warnf(format string, args ...any) {
	d.Warnings = append(d.Warnings, fmt.Sprintf(format, args...))
}

// finish fills the generic Stats keys.
func (d *Dataset) finish() {
	if d.Stats == nil {
		d.Stats = map[string]int{}
	}
	d.Stats["anime"] = len(d.Anime)
	d.Stats["episodes"] = len(d.Episodes)
	withEID := 0
	for i := range d.Episodes {
		if d.Episodes[i].EID != 0 {
			withEID++
		}
	}
	d.Stats["episodes_with_eid"] = withEID
	links := 0
	for i := range d.Anime {
		links += len(d.Anime[i].Links)
	}
	d.Stats["links"] = links
	d.Stats["segments"] = len(d.Segments)
	for i := range d.Segments {
		s := &d.Segments[i]
		d.Stats["segments."+s.Provider+"."+s.State]++
	}
	d.Stats["warnings"] = len(d.Warnings)
}

// kindOrder is the fixed output order of AniDB episode kinds.
var kindOrder = []domain.EpKind{
	domain.KindRegular, domain.KindSpecial, domain.KindCredit,
	domain.KindTrailer, domain.KindParody, domain.KindOther,
}

func kindRank(k domain.EpKind) int {
	for i, x := range kindOrder {
		if x == k {
			return i
		}
	}
	return len(kindOrder)
}

// parseNum parses a decimal episode number or offset and bounds it.
func parseNum(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n > maxEpisode || n < -maxEpisode {
		return 0, false
	}
	return n, true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Segment arithmetic. Every reader of a segment goes through these functions,
// so the meaning of the columns is defined in one place.

// inf stands for an open end inside interval arithmetic. Segments store 0.
const inf = math.MaxInt32

func segEnd(s *domain.Segment) int {
	if s.SrcEnd <= 0 {
		return inf
	}
	return s.SrcEnd
}

func perStep(n int) int {
	if n <= 0 {
		return 1
	}
	return n
}

// constTarget reports whether every source episode of the segment maps to the
// same single target: a movie, or an entry whose inner numbering is unknown.
func constTarget(s *domain.Segment) bool {
	return s.ObjKind == ObjMovie || (s.Ordering == OrderingEntry && s.TgtStart == 0)
}

// linear reports whether the segment is a plain 1:1 run with numbered targets.
func linear(s *domain.Segment) bool {
	return s.State != StateAbsent && !constTarget(s) && perStep(s.SrcPerStep) == 1 && perStep(s.TgtPerStep) == 1
}

// clippable reports whether the segment can be cut to a sub-range of its
// source episodes without changing what the remaining episodes map to.
func clippable(s *domain.Segment) bool {
	return s.State == StateAbsent || constTarget(s) || linear(s)
}

func covers(s *domain.Segment, ep int) bool {
	return ep >= s.SrcStart && ep <= segEnd(s)
}

// targetRange returns the provider numbers one source episode maps to.
func targetRange(s *domain.Segment, ep int) (first, n int, ok bool) {
	if s.State == StateAbsent || !covers(s, ep) {
		return 0, 0, false
	}
	if constTarget(s) {
		return s.TgtStart, 1, true
	}
	sps, tps := perStep(s.SrcPerStep), perStep(s.TgtPerStep)
	step := (ep - s.SrcStart) / sps
	first = s.TgtStart + step*tps
	n = tps
	if s.TgtEnd > 0 {
		if first > s.TgtEnd {
			return 0, 0, false
		}
		if first+n-1 > s.TgtEnd {
			n = s.TgtEnd - first + 1
		}
	}
	return first, n, true
}

// sourceRange returns the source episodes that map onto provider number t,
// and the position of t inside the source episode when one source episode
// spans several provider episodes.
func sourceRange(s *domain.Segment, t int) (first, n, partIndex, partCount int, ok bool) {
	if s.State == StateAbsent || constTarget(s) {
		return 0, 0, 0, 0, false
	}
	if t < s.TgtStart || (s.TgtEnd > 0 && t > s.TgtEnd) {
		return 0, 0, 0, 0, false
	}
	sps, tps := perStep(s.SrcPerStep), perStep(s.TgtPerStep)
	step := (t - s.TgtStart) / tps
	first = s.SrcStart + step*sps
	end := segEnd(s)
	if first > end {
		return 0, 0, 0, 0, false
	}
	n = sps
	if first+n-1 > end {
		n = end - first + 1
	}
	partCount = tps
	if s.TgtEnd > 0 {
		// The last step may be short.
		if stepFirst := s.TgtStart + step*tps; stepFirst+partCount-1 > s.TgtEnd {
			partCount = s.TgtEnd - stepFirst + 1
		}
	}
	return first, n, (t-s.TgtStart)%tps + 1, partCount, true
}

// clip cuts a clippable segment to source episodes a..b (b == inf for open).
// The caller guarantees that [a, b] lies inside the segment.
func clip(s *domain.Segment, a, b int) domain.Segment {
	ns := *s
	ns.SrcStart = a
	if b >= inf {
		ns.SrcEnd = 0
	} else {
		ns.SrcEnd = b
	}
	if !linear(s) {
		return ns
	}
	ns.TgtStart = s.TgtStart + (a - s.SrcStart)
	if b >= inf {
		ns.TgtEnd = 0
	} else {
		ns.TgtEnd = s.TgtStart + (b - s.SrcStart)
	}
	if len(s.ProviderEpisodeIDs) > 0 {
		lo := a - s.SrcStart
		hi := len(s.ProviderEpisodeIDs)
		if b < inf && b-s.SrcStart+1 < hi {
			hi = b - s.SrcStart + 1
		}
		if lo >= 0 && lo < hi {
			ns.ProviderEpisodeIDs = s.ProviderEpisodeIDs[lo:hi:hi]
		} else {
			ns.ProviderEpisodeIDs = nil
		}
	}
	return ns
}

// interval is a closed range of source episodes; b == inf means open.
type interval struct{ a, b int }

// intervalSet is a sorted list of disjoint, non-adjacent intervals.
type intervalSet []interval

func normalize(in []interval) intervalSet {
	if len(in) == 0 {
		return nil
	}
	sort.Slice(in, func(i, j int) bool { return in[i].a < in[j].a })
	out := intervalSet{in[0]}
	for _, iv := range in[1:] {
		last := &out[len(out)-1]
		if last.b >= inf || iv.a <= last.b+1 {
			if iv.b > last.b {
				last.b = iv.b
			}
			continue
		}
		out = append(out, iv)
	}
	return out
}

func (s intervalSet) union(o []interval) intervalSet {
	if len(o) == 0 {
		return s
	}
	all := make([]interval, 0, len(s)+len(o))
	all = append(all, s...)
	all = append(all, o...)
	return normalize(all)
}

// subtract returns the parts of [a, b] not in the set.
func (s intervalSet) subtract(a, b int) []interval {
	var out []interval
	cur := a
	for _, iv := range s {
		if iv.b < cur {
			continue
		}
		if iv.a > b {
			break
		}
		if iv.a > cur {
			out = append(out, interval{cur, iv.a - 1})
		}
		if iv.b >= inf || iv.b >= b {
			return out
		}
		cur = iv.b + 1
	}
	if cur <= b {
		out = append(out, interval{cur, b})
	}
	return out
}

// cutAround returns the pieces of seg left after removing the covered source
// episodes. A segment that cannot be clipped is dropped whole when any of its
// episodes are covered.
func cutAround(seg domain.Segment, covered intervalSet) []domain.Segment {
	rest := covered.subtract(seg.SrcStart, segEnd(&seg))
	if len(rest) == 1 && rest[0].a == seg.SrcStart && rest[0].b == segEnd(&seg) {
		return []domain.Segment{seg}
	}
	if !clippable(&seg) {
		return nil
	}
	out := make([]domain.Segment, 0, len(rest))
	for _, iv := range rest {
		out = append(out, clip(&seg, iv.a, iv.b))
	}
	return out
}

func segInterval(s *domain.Segment) interval { return interval{s.SrcStart, segEnd(s)} }
