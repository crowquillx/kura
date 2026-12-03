package monitor

import (
	"reflect"
	"strconv"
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

// day is midnight UTC of a day in December 2026; hm a time on one.
func day(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
func hm(d, h, m int) time.Time {
	return time.Date(2026, 12, d, h, m, 0, 0, time.UTC)
}

func numbers(ws []Want) []string {
	out := []string{}
	for _, w := range ws {
		out = append(out, string(w.Ref.Kind)+strconv.Itoa(w.Ref.Number)+":"+w.Reason)
	}
	return out
}

func TestWantedByAirDate(t *testing.T) {
	// A weekly show: 1 to 3 aired at 15:00 UTC on 1, 8 and 15 December; 4
	// airs on the 22nd; the datasets plan twelve. Episode 2 is held.
	weekly := Schedule{Episodes: []Airing{
		{Kind: "R", Number: 1, At: hm(1, 15, 0)}, {Kind: "R", Number: 2, At: hm(8, 15, 0)},
		{Kind: "R", Number: 3, At: hm(15, 15, 0)}, {Kind: "R", Number: 4, At: hm(22, 15, 0)},
	}}
	twelve := map[domain.EpKind]int{domain.KindRegular: 12}
	held := map[domain.EpisodeRef]Have{r(2): {Identified: true, MeetsCutoff: true}}
	cases := []struct {
		name string
		in   Input
		want []string
	}{
		{"no clock: today's behaviour, every planned episode",
			Input{Mode: ModeMissing, Last: map[domain.EpKind]int{domain.KindRegular: 3}, Schedule: weekly},
			[]string{"R1:missing", "R3:missing", "R4:missing"}},
		{"aired episodes only; the planned rest is not wanted before it airs",
			Input{Mode: ModeMissing, Last: twelve, Schedule: weekly, Now: hm(20, 0, 0), AirDelay: 3 * time.Hour},
			[]string{"R1:missing", "R3:missing"}},
		{"inside the delay after airing: not yet",
			Input{Mode: ModeMissing, Last: twelve, Schedule: weekly, Now: hm(22, 17, 0), AirDelay: 3 * time.Hour},
			[]string{"R1:missing", "R3:missing"}},
		{"the delay has passed",
			Input{Mode: ModeMissing, Last: twelve, Schedule: weekly, Now: hm(22, 18, 0), AirDelay: 3 * time.Hour},
			[]string{"R1:missing", "R3:missing", "R4:missing"}},
		{"a date without a time counts from the end of its day",
			Input{Mode: ModeMissing, Schedule: Schedule{Episodes: []Airing{{Kind: "R", Number: 1, At: day(10), Day: true}}}, Now: hm(10, 23, 0)},
			nil},
		{"... and then it is wanted",
			Input{Mode: ModeMissing, Schedule: Schedule{Episodes: []Airing{{Kind: "R", Number: 1, At: day(10), Day: true}}}, Now: hm(11, 0, 0)},
			[]string{"R1:missing"}},
		{"the metadata knows more episodes than the datasets",
			Input{Mode: ModeMissing, Last: map[domain.EpKind]int{domain.KindRegular: 1}, Schedule: weekly, Now: hm(31, 0, 0)},
			[]string{"R1:missing", "R3:missing", "R4:missing"}},
		{"no dataset count at all: the metadata's episodes",
			Input{Mode: ModeMissing, Schedule: weekly, Now: hm(16, 0, 0)},
			[]string{"R1:missing", "R3:missing"}},
		{"an undated episode before an aired one has aired",
			Input{Mode: ModeMissing, Schedule: Schedule{Episodes: []Airing{{Kind: "R", Number: 3, At: hm(15, 15, 0)}}}, Last: map[domain.EpKind]int{domain.KindRegular: 5}, Now: hm(16, 0, 0),
				Have: map[domain.EpisodeRef]Have{}},
			[]string{"R1:missing", "R2:missing", "R3:missing"}},
		{"undated episodes around one still to air wait for it",
			Input{Mode: ModeMissing, Schedule: Schedule{Episodes: []Airing{{Kind: "R", Number: 2, At: hm(15, 15, 0)}}}, Last: map[domain.EpKind]int{domain.KindRegular: 4}, Now: hm(10, 0, 0),
				Have: map[domain.EpisodeRef]Have{}},
			nil},
		{"undated trailing episodes of a finished anime",
			Input{Mode: ModeMissing, Last: map[domain.EpKind]int{domain.KindRegular: 6}, Schedule: Schedule{Episodes: weekly.Episodes[:3], Finished: true}, Now: hm(16, 0, 0)},
			[]string{"R1:missing", "R3:missing", "R4:missing", "R5:missing", "R6:missing"}},
		{"undated trailing episodes long after the last date",
			Input{Mode: ModeMissing, Last: map[domain.EpKind]int{domain.KindRegular: 5}, Schedule: Schedule{Episodes: weekly.Episodes[:3]}, Now: hm(30, 16, 0)},
			[]string{"R1:missing", "R3:missing", "R4:missing", "R5:missing"}},
		{"an episode a source says aired, without a date",
			Input{Mode: ModeMissing, Schedule: Schedule{Episodes: []Airing{{Kind: "R", Number: 1, Aired: true}, {Kind: "R", Number: 2, At: hm(25, 0, 0)}}}, Now: hm(16, 0, 0)},
			[]string{"R1:missing"}},
		{"upgrades are not held back by dates",
			Input{Mode: ModeAll, Last: twelve, Schedule: weekly, Now: hm(2, 0, 0),
				Have: map[domain.EpisodeRef]Have{r(2): {Identified: true}}},
			[]string{"R1:missing", "R2:upgrade"}},
		{"a selected episode that has not aired is not wanted",
			Input{Mode: ModeSelected, Selected: []domain.EpisodeRef{r(1), r(4)}, Schedule: weekly, Now: hm(16, 0, 0)},
			[]string{"R1:missing"}},
		{"future: episodes airing after the monitor was made, though the datasets knew them",
			Input{Mode: ModeFuture, Last: twelve, Baseline: twelve, Schedule: weekly, Created: hm(10, 0, 0), Now: hm(23, 0, 0)},
			[]string{"R3:missing", "R4:missing"}},
		{"future: without a creation time the baseline decides",
			Input{Mode: ModeFuture, Last: twelve, Baseline: map[domain.EpKind]int{domain.KindRegular: 3}, Schedule: weekly, Now: hm(23, 0, 0)},
			[]string{"R4:missing"}},
		{"specials have their own dates",
			Input{Mode: ModeSpecials, Last: map[domain.EpKind]int{domain.KindSpecial: 2},
				Schedule: Schedule{Episodes: []Airing{{Kind: "S", Number: 1, At: hm(1, 0, 0)}, {Kind: "S", Number: 2, At: hm(30, 0, 0)}}}, Now: hm(16, 0, 0)},
			[]string{"S1:missing"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.in
			in.AID = 7
			if in.Have == nil {
				in.Have = held
			}
			got := numbers(Wanted(in))
			want := c.want
			if want == nil {
				want = []string{}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got  %v\nwant %v", got, want)
			}
		})
	}
}

func TestAirSearchAt(t *testing.T) {
	weekly := Schedule{Episodes: []Airing{
		{Kind: "R", Number: 1, At: hm(1, 15, 0)}, {Kind: "R", Number: 2, At: hm(8, 15, 0)}, {Kind: "R", Number: 3, At: hm(15, 15, 0)},
	}}
	base := Input{AID: 7, Mode: ModeAll, Schedule: weekly, AirDelay: 2 * time.Hour}
	cases := []struct {
		name    string
		now     time.Time
		last    time.Time
		have    map[domain.EpisodeRef]Have
		horizon time.Duration
		want    time.Time
	}{
		{"never searched: due at once (the oldest step)", hm(9, 0, 0), time.Time{}, nil, 0, hm(1, 17, 0)},
		{"searched after every step of the aired episodes: nothing", hm(10, 0, 0), hm(9, 18, 0), nil, 0, time.Time{}},
		{"the next episode, inside the horizon", hm(15, 16, 50), hm(10, 0, 0), nil, 15 * time.Minute, hm(15, 17, 0)},
		{"the next episode, beyond the horizon", hm(15, 16, 0), hm(10, 0, 0), nil, 15 * time.Minute, time.Time{}},
		{"searched at air+delay: the one-hour step", hm(15, 18, 5), hm(15, 17, 0), nil, 0, hm(15, 18, 0)},
		{"searched at air+1h: the three-hour step is the next", hm(15, 19, 0), hm(15, 18, 0), nil, 0, time.Time{}},
		{"three hours on", hm(15, 20, 0), hm(15, 18, 0), nil, 0, hm(15, 20, 0)},
		{"held at the cutoff: no air search for it", hm(15, 20, 0), hm(15, 18, 0),
			map[domain.EpisodeRef]Have{r(3): {Identified: true, MeetsCutoff: true}}, 0, time.Time{}},
		{"after a day the steps end", hm(17, 0, 0), hm(16, 17, 0), nil, 0, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := base
			in.Now, in.Have = c.now, c.have
			got, ok := AirSearchAt(in, c.last, c.horizon)
			if ok != !c.want.IsZero() || !got.Equal(c.want) {
				t.Errorf("got %v %v, want %v", got, ok, c.want)
			}
		})
	}
	if _, ok := AirSearchAt(Input{AID: 7, Mode: ModeAll, Schedule: weekly}, time.Time{}, 0); ok {
		t.Error("an air search without a clock")
	}
	if _, ok := AirSearchAt(Input{AID: 7, Mode: ModeNone, Schedule: weekly, Now: hm(9, 0, 0)}, time.Time{}, 0); ok {
		t.Error("an air search for mode none")
	}
}
