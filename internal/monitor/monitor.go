// Package monitor decides which episodes of a monitored anime are wanted.
//
// A monitor is a row per AniDB anime with a mode and a quality profile. The
// wanted set is a pure function of the mode, the episode counts the datasets
// and the metadata know, the air dates the metadata gives, the time it is
// asked for, and what the library holds. Nothing here searches, grabs or
// reads a clock.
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

// Airing is what stored metadata says about when one episode airs.
type Airing struct {
	Kind   domain.EpKind `json:"kind"`
	Number int           `json:"number"`
	// At is when the episode airs or aired. With Day set only the calendar
	// day of At is known (At is midnight UTC of it), and the episode
	// counts as aired at the end of that day.
	At  time.Time `json:"at,omitzero"`
	Day bool      `json:"day,omitempty"`
	// Aired: a source says the episode has aired without saying when.
	Aired bool `json:"aired,omitempty"`
}

// dated reports whether the episode has an air time.
func (a Airing) dated() bool { return !a.At.IsZero() }

// AiredAt is when the episode counts as aired: its air time, or the end of
// its air day. Zero when it has no date.
func (a Airing) AiredAt() time.Time {
	if a.Day && !a.At.IsZero() {
		return a.At.Add(24 * time.Hour)
	}
	return a.At
}

// Schedule is what stored metadata says about the episodes of one anime.
type Schedule struct {
	Episodes []Airing `json:"episodes"`
	// Finished: a source says the anime has finished airing.
	Finished bool `json:"finished"`
}

// Highest returns the highest episode number of a kind the schedule knows.
func (s Schedule) Highest(kind domain.EpKind) int {
	n := 0
	for _, a := range s.Episodes {
		if a.Kind == kind && a.Number > n {
			n = a.Number
		}
	}
	return n
}

// StaleAfter is how long after the last dated episode of an anime that is
// not known to be finished its undated later episodes still count as not
// aired. A weekly show has dated its next episode well within it.
const StaleAfter = 14 * 24 * time.Hour

// Input is everything Wanted reads.
type Input struct {
	AID  int
	Mode string
	// Last is the highest known episode number per kind
	// (domain.AnimeRecord.Last).
	Last map[domain.EpKind]int
	// Baseline is Last as it was when the monitor was created; mode
	// "future" wants only what lies above it, for an episode with no air
	// date.
	Baseline map[domain.EpKind]int
	// Selected lists the episodes of mode "selected".
	Selected []domain.EpisodeRef
	Have     map[domain.EpisodeRef]Have
	InFlight map[domain.EpisodeRef]bool
	// Schedule is what stored metadata knows about the episodes and their
	// air dates. Its episodes count towards the highest known number.
	Schedule Schedule
	// Now is the time the wanted set is computed for. Zero ignores air
	// dates: every known episode counts as aired.
	Now time.Time
	// AirDelay is how long after it aired an episode becomes wanted as
	// missing.
	AirDelay time.Duration
	// Created is when the monitor was created; mode "future" wants an
	// episode with an air date when it airs at or after it.
	Created time.Time
}

// highest is the highest known episode number of a kind: the datasets'
// count or the metadata's, whichever is higher.
func (in Input) highest(kind domain.EpKind) int {
	return max(in.Last[kind], in.Schedule.Highest(kind))
}

// airView is what the schedule says about one kind of episode.
type airView struct {
	by map[int]Airing
	// known: some episode of the kind has a date or is said to have aired.
	known bool
	// maxAired is the highest number of an episode known to have aired at
	// the time asked about, delay or not; latest is the latest such air
	// time; minPending is the lowest number of a dated episode that has
	// not aired (0 when there is none).
	maxAired   int
	latest     time.Time
	minPending int
}

func (in Input) view(kind domain.EpKind, at time.Time) airView {
	v := airView{by: map[int]Airing{}}
	for _, a := range in.Schedule.Episodes {
		if a.Kind != kind || a.Number < 1 {
			continue
		}
		// Two sources may name one episode; a date beats none.
		if cur, ok := v.by[a.Number]; ok && (cur.dated() || cur.Aired) && !a.dated() {
			continue
		}
		v.by[a.Number] = a
	}
	for n, a := range v.by {
		switch {
		case a.Aired && !a.dated():
			v.known = true
			v.maxAired = max(v.maxAired, n)
		case a.dated():
			v.known = true
			if t := a.AiredAt(); !t.After(at) {
				v.maxAired = max(v.maxAired, n)
				if t.After(v.latest) {
					v.latest = t
				}
			} else if v.minPending == 0 || n < v.minPending {
				v.minPending = n
			}
		}
	}
	return v
}

// availableAt reports whether an episode counts as aired, with the delay,
// at the given time.
func (in Input) availableAt(v airView, n int, at time.Time) bool {
	a, ok := v.by[n]
	switch {
	case ok && a.dated():
		return !a.AiredAt().Add(in.AirDelay).After(at)
	case ok && a.Aired:
		return true
	case !v.known:
		// Nothing about this kind is dated: every known episode counts.
		return true
	case n < v.maxAired:
		// A later episode has aired, so this one has.
		return true
	case v.minPending > 0 && n > v.minPending:
		// An earlier episode is still to air.
		return false
	}
	// An undated episode after the last one that aired.
	return in.Schedule.Finished || (!v.latest.IsZero() && at.Sub(v.latest) > StaleAfter)
}

// inFuture reports whether mode "future" covers an episode: by air date
// when it has one and the monitor's creation time is known, else by
// number against the baseline.
func (in Input) inFuture(v airView, ref domain.EpisodeRef) bool {
	if a, ok := v.by[ref.Number]; ok && a.dated() && !in.Created.IsZero() {
		return !a.AiredAt().Before(in.Created)
	}
	return ref.Number > in.Baseline[ref.Kind]
}

// candidate is an episode a mode covers, with what it may be wanted for.
type candidate struct {
	ref               domain.EpisodeRef
	missing, upgrades bool
}

// candidates lists the episodes the mode covers.
func (in Input) candidates() []candidate {
	var out []candidate
	span := func(kind domain.EpKind, missing, upgrades bool, keep func(domain.EpisodeRef) bool) {
		for n := 1; n <= in.highest(kind); n++ {
			ref := domain.EpisodeRef{AID: in.AID, Kind: kind, Number: n}
			if keep == nil || keep(ref) {
				out = append(out, candidate{ref, missing, upgrades})
			}
		}
	}
	switch in.Mode {
	case ModeAll:
		span(domain.KindRegular, true, true, nil)
		span(domain.KindSpecial, true, true, nil)
	case ModeFuture:
		v := in.view(domain.KindRegular, in.Now)
		span(domain.KindRegular, true, true, func(ref domain.EpisodeRef) bool { return in.inFuture(v, ref) })
	case ModeMissing:
		span(domain.KindRegular, true, false, nil)
	case ModeSpecials:
		span(domain.KindSpecial, true, true, nil)
	case ModeExistingUpgrades:
		for ref := range in.Have {
			if ref.AID == in.AID {
				out = append(out, candidate{ref, false, true})
			}
		}
	case ModeSelected:
		for _, ref := range in.Selected {
			if ref.AID == in.AID && domain.ValidKind(ref.Kind) && ref.Number >= 1 {
				out = append(out, candidate{ref, true, true})
			}
		}
	}
	return out
}

// Wanted computes the wanted set, ordered by kind and number.
//
// An episode the library lacks is wanted as "missing" when the mode covers
// it and, when Now is set, it has aired: its air time (or the end of its
// air day) plus AirDelay has passed. An undated episode counts as aired
// when nothing about its kind is dated, when a later episode has aired, or
// when it follows the last aired episode of an anime that has finished or
// whose last dated episode is older than StaleAfter. An episode the
// library has is wanted as "upgrade" when the mode allows upgrades, it is
// below the cutoff and no person pinned it. The episodes run to the
// highest number the datasets or the metadata know; an anime neither
// knows a count of has no missing episodes to want, only upgrades.
func Wanted(in Input) []Want {
	var out []Want
	views := map[domain.EpKind]airView{}
	aired := func(ref domain.EpisodeRef) bool {
		if in.Now.IsZero() {
			return true
		}
		v, ok := views[ref.Kind]
		if !ok {
			v = in.view(ref.Kind, in.Now)
			views[ref.Kind] = v
		}
		return in.availableAt(v, ref.Number, in.Now)
	}
	for _, c := range in.candidates() {
		h, has := in.Have[c.ref]
		switch {
		case (!has || !h.Identified) && c.missing:
			if aired(c.ref) {
				out = append(out, Want{Ref: c.ref, Reason: ReasonMissing, InFlight: in.InFlight[c.ref]})
			}
		case has && h.Identified && c.upgrades && !h.MeetsCutoff && !h.Manual:
			out = append(out, Want{Ref: c.ref, Reason: ReasonUpgrade, InFlight: in.InFlight[c.ref]})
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

// AirBackoff are the moments, after an episode became wanted by its air
// date, at which its monitor is searched again for it: at once, then
// after one, three, eight and 24 hours. Releases of a new episode appear
// over the first day; later ones are left to RSS and the wanted sweep.
var AirBackoff = []time.Duration{0, time.Hour, 3 * time.Hour, 8 * time.Hour, 24 * time.Hour}

// AirSearchAt returns when a monitor should be searched because an episode
// it covers became wanted by air date: the earliest moment after last
// (the monitor's last search) and no later than Now plus horizon among the
// AirBackoff steps of each dated episode. An episode the library has at
// the cutoff, or has at all when the mode wants no upgrades, does not
// count. ok is false when there is no such moment. It needs Now.
func AirSearchAt(in Input, last time.Time, horizon time.Duration) (at time.Time, ok bool) {
	if in.Now.IsZero() {
		return time.Time{}, false
	}
	limit := in.Now.Add(horizon)
	covered := map[domain.EpisodeRef]candidate{}
	for _, c := range in.candidates() {
		covered[c.ref] = c
	}
	for _, a := range in.Schedule.Episodes {
		if !a.dated() {
			continue
		}
		ref := domain.EpisodeRef{AID: in.AID, Kind: a.Kind, Number: a.Number}
		c, ok := covered[ref]
		if !ok {
			continue
		}
		if h, has := in.Have[ref]; has && h.Identified && (!c.upgrades || h.MeetsCutoff || h.Manual) {
			continue
		}
		from := a.AiredAt().Add(in.AirDelay)
		for _, step := range AirBackoff {
			p := from.Add(step)
			if p.After(last) && !p.After(limit) && (at.IsZero() || p.Before(at)) {
				at = p
			}
		}
	}
	return at, !at.IsZero()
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
