// Package monitor decides which episodes of a monitored anime are wanted.
//
// A monitor is a row per AniDB anime with a mode and a quality profile. The
// wanted set is a pure function of the mode, the episode counts the datasets
// know, and what the library holds. Nothing here searches or grabs.
package monitor

import (
	"hash/fnv"
	"sort"
	"strconv"
	"time"

	"github.com/crowquillx/kura/internal/domain"
)

// Modes.
const (
	ModeAll              = "all"               // every regular and special episode; upgrades too
	ModeFuture           = "future"            // only episodes numbered above what existed when the monitor was made
	ModeMissing          = "missing"           // regular episodes the library lacks; no upgrades
	ModeExistingUpgrades = "existing_upgrades" // only better releases of what the library has
	ModeSelected         = "selected"          // the listed episodes
	ModeSpecials         = "specials"          // special episodes only
	ModeNone             = "none"              // nothing
)

// Modes lists the modes in a fixed order.
var Modes = []string{ModeAll, ModeFuture, ModeMissing, ModeExistingUpgrades, ModeSelected, ModeSpecials, ModeNone}

// ValidMode reports whether m is a mode.
func ValidMode(m string) bool {
	for _, x := range Modes {
		if x == m {
			return true
		}
	}
	return false
}

// Have is what the library holds for one episode.
type Have struct {
	// Identified: an asset that is not missing is identified as the episode.
	Identified bool `json:"identified"`
	// Published: the episode has a link in a presentation.
	Published bool `json:"published"`
	// MeetsCutoff: the best such asset is at the profile's cutoff.
	MeetsCutoff bool `json:"meets_cutoff"`
	// Manual: a person pinned an asset to the episode.
	Manual bool `json:"manual"`
}

// Reasons an episode is wanted.
const (
	ReasonMissing = "missing"
	ReasonUpgrade = "upgrade"
)

// Want is one wanted episode.
type Want struct {
	Ref    domain.EpisodeRef `json:"ref"`
	Reason string            `json:"reason"`
	// InFlight is true while an acquisition for the episode is under way;
	// such an episode is wanted and must not be grabbed again.
	InFlight bool `json:"in_flight"`
}

// Input is everything Wanted reads.
type Input struct {
	AID  int
	Mode string
	// Last is the highest known episode number per kind
	// (domain.AnimeRecord.Last).
	Last map[domain.EpKind]int
	// Baseline is Last as it was when the monitor was created; mode
	// "future" wants only what lies above it.
	Baseline map[domain.EpKind]int
	// Selected lists the episodes of mode "selected".
	Selected []domain.EpisodeRef
	Have     map[domain.EpisodeRef]Have
	InFlight map[domain.EpisodeRef]bool
}

// Wanted computes the wanted set, ordered by kind and number.
//
// An episode the library lacks is wanted as "missing" when the mode covers
// it. An episode the library has is wanted as "upgrade" when the mode allows
// upgrades, it is below the cutoff and no person pinned it. Episode counts
// come from the datasets: an anime whose count is unknown has no missing
// episodes to want, only upgrades of what is there.
func Wanted(in Input) []Want {
	var out []Want
	add := func(ref domain.EpisodeRef, missing, upgrades bool) {
		h, has := in.Have[ref]
		switch {
		case (!has || !h.Identified) && missing:
			out = append(out, Want{Ref: ref, Reason: ReasonMissing, InFlight: in.InFlight[ref]})
		case has && h.Identified && upgrades && !h.MeetsCutoff && !h.Manual:
			out = append(out, Want{Ref: ref, Reason: ReasonUpgrade, InFlight: in.InFlight[ref]})
		}
	}
	span := func(kind domain.EpKind, from int, missing, upgrades bool) {
		for n := max(from, 1); n <= in.Last[kind]; n++ {
			add(domain.EpisodeRef{AID: in.AID, Kind: kind, Number: n}, missing, upgrades)
		}
	}
	switch in.Mode {
	case ModeAll:
		span(domain.KindRegular, 1, true, true)
		span(domain.KindSpecial, 1, true, true)
	case ModeFuture:
		span(domain.KindRegular, in.Baseline[domain.KindRegular]+1, true, true)
	case ModeMissing:
		span(domain.KindRegular, 1, true, false)
	case ModeSpecials:
		span(domain.KindSpecial, 1, true, true)
	case ModeExistingUpgrades:
		for ref := range in.Have {
			if ref.AID == in.AID {
				add(ref, false, true)
			}
		}
	case ModeSelected:
		for _, ref := range in.Selected {
			if ref.AID == in.AID && domain.ValidKind(ref.Kind) && ref.Number >= 1 {
				add(ref, true, true)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Ref, out[j].Ref
		if a.Kind != b.Kind {
			return kindOrder(a.Kind) < kindOrder(b.Kind)
		}
		return a.Number < b.Number
	})
	// A selected list may name an episode twice.
	dedup := out[:0]
	for i, w := range out {
		if i == 0 || w.Ref != out[i-1].Ref {
			dedup = append(dedup, w)
		}
	}
	return dedup
}

func kindOrder(k domain.EpKind) int {
	switch k {
	case domain.KindRegular:
		return 0
	case domain.KindSpecial:
		return 1
	}
	return 2
}

// Grabbable returns the wanted episodes that may be searched for now: those
// with no acquisition under way.
func Grabbable(wanted []Want) []domain.EpisodeRef {
	out := []domain.EpisodeRef{}
	for _, w := range wanted {
		if !w.InFlight {
			out = append(out, w.Ref)
		}
	}
	return out
}

// SearchDedupeKey is the dedupe key of the search job of a monitor.
func SearchDedupeKey(monitorID int64) string {
	return "monitor_search:" + strconv.FormatInt(monitorID, 10)
}

// Interval returns how often a monitor is searched: the base interval plus
// a jitter of up to a tenth of it that is fixed per monitor, so many
// monitors created together do not all search in the same minute.
func Interval(monitorID int64, base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(strconv.FormatInt(monitorID, 10)))
	return base + time.Duration(h.Sum32()%1000)*base/10000
}

// Due reports whether a search may run now: never searched, or the floor
// between two searches of the same monitor has passed.
func Due(last time.Time, now time.Time, floor time.Duration) bool {
	return last.IsZero() || now.Sub(last) >= floor
}
