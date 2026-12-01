package monitor

import (
	"reflect"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func r(n int) domain.EpisodeRef {
	return domain.EpisodeRef{AID: 7, Kind: domain.KindRegular, Number: n}
}
func s(n int) domain.EpisodeRef {
	return domain.EpisodeRef{AID: 7, Kind: domain.KindSpecial, Number: n}
}

func TestWanted(t *testing.T) {
	last := map[domain.EpKind]int{domain.KindRegular: 4, domain.KindSpecial: 1}
	// Episode 1 at the cutoff, 2 below it, 3 pinned by a person below it;
	// 4 and the special are missing.
	have := map[domain.EpisodeRef]Have{
		r(1): {Identified: true, Published: true, MeetsCutoff: true},
		r(2): {Identified: true, Published: true},
		r(3): {Identified: true, Manual: true},
	}
	type w = Want
	cases := []struct {
		name string
		in   Input
		want []Want
	}{
		{"all: missing and upgrades, regular then special", Input{Mode: ModeAll},
			[]Want{{r(2), ReasonUpgrade, false}, {r(4), ReasonMissing, false}, {s(1), ReasonMissing, false}}},
		{"missing: regular episodes only, no upgrades", Input{Mode: ModeMissing}, []Want{{r(4), ReasonMissing, false}}},
		{"existing_upgrades: never a missing episode", Input{Mode: ModeExistingUpgrades}, []Want{{r(2), ReasonUpgrade, false}}},
		{"specials", Input{Mode: ModeSpecials}, []Want{{s(1), ReasonMissing, false}}},
		{"future: only above the baseline", Input{Mode: ModeFuture, Baseline: map[domain.EpKind]int{domain.KindRegular: 3}}, []Want{{r(4), ReasonMissing, false}}},
		{"future: nothing new yet", Input{Mode: ModeFuture, Baseline: map[domain.EpKind]int{domain.KindRegular: 4}}, nil},
		{"selected: listed episodes, duplicates and other anime ignored",
			Input{Mode: ModeSelected, Selected: []domain.EpisodeRef{r(4), r(4), r(1), r(2), {AID: 8, Kind: "R", Number: 1}}},
			[]Want{{r(2), ReasonUpgrade, false}, {r(4), ReasonMissing, false}}},
		{"none", Input{Mode: ModeNone}, nil},
		{"an episode in flight stays wanted and is marked", Input{Mode: ModeMissing, InFlight: map[domain.EpisodeRef]bool{r(4): true}},
			[]Want{{r(4), ReasonMissing, true}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.in
			in.AID, in.Last, in.Have = 7, last, have
			got := Wanted(in)
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
	// An anime with unknown episode counts has nothing missing to want.
	if got := Wanted(Input{AID: 7, Mode: ModeAll, Have: have}); len(got) != 0 {
		t.Errorf("unknown counts: %+v", got)
	}
	if g := Grabbable([]Want{{r(1), ReasonMissing, true}, {r(2), ReasonMissing, false}}); !reflect.DeepEqual(g, []domain.EpisodeRef{r(2)}) {
		t.Errorf("grabbable %v", g)
	}
	// An identified-but-missing asset does not count as having the episode.
	gone := Wanted(Input{AID: 7, Mode: ModeMissing, Last: last, Have: map[domain.EpisodeRef]Have{r(1): {Identified: false}}})
	if len(gone) != 4 {
		t.Errorf("an unidentified entry must count as missing: %+v", gone)
	}
}

func TestScheduleHelpers(t *testing.T) {
	base := 6 * time.Hour
	a, b := Interval(1, base), Interval(2, base)
	if a < base || a > base+base/10 || b < base || b > base+base/10 {
		t.Errorf("jitter out of range: %v %v", a, b)
	}
	if a == b {
		t.Error("two monitors got the same jitter")
	}
	if Interval(1, base) != a {
		t.Error("the jitter of a monitor must be stable")
	}
	if Interval(1, 0) != 0 {
		t.Error("a zero interval disables the schedule")
	}
	now := time.Unix(1_000_000, 0)
	if !Due(time.Time{}, now, time.Hour) || Due(now.Add(-time.Minute), now, time.Hour) || !Due(now.Add(-2*time.Hour), now, time.Hour) {
		t.Error("Due is wrong")
	}
	if !ValidMode(ModeFuture) || ValidMode("sometimes") {
		t.Error("ValidMode is wrong")
	}
}
