package library

import (
	"reflect"
	"slices"
	"testing"
)

func TestOwnedElsewhere(t *testing.T) {
	// 10 and 11 are one franchise, 20 and 21 another; 30 stands alone; an
	// override made 40 a show of its own (a negative group nobody shares).
	groups := map[int]int{10: 10, 11: 10, 20: 20, 21: 20, 40: -40}
	entries := []ReferenceEntry{
		{Root: "shoko", RootID: 7, AID: 11, ShowFolder: "Alpha", SeasonFolder: "Season 2"},
		{Root: "shoko", RootID: 7, AID: 30, ShowFolder: "Solo"},
		{Root: "shoko", RootID: 7, AID: 30, ShowFolder: "Solo", SeasonFolder: "Specials"},
		{Root: "other", RootID: 9, AID: 30, ShowFolder: "Zeta"},
		{Root: "shoko", RootID: 7, AID: 0, ShowFolder: "No ID"},
	}
	cases := []struct {
		name string
		aid  int
		want *Ownership
	}{
		{"the anime itself", 11, &Ownership{Root: "shoko", RootID: 7, ShowFolder: "Alpha", SeasonFolder: "Season 2", ViaAID: 11, Relation: OwnedSame}},
		{"a member of its franchise", 10, &Ownership{Root: "shoko", RootID: 7, ShowFolder: "Alpha", SeasonFolder: "Season 2", ViaAID: 11, Relation: OwnedFranchise}},
		{"another franchise", 20, nil},
		{"ungrouped and present: first root, then folder", 30, &Ownership{Root: "other", RootID: 9, ShowFolder: "Zeta", ViaAID: 30, Relation: OwnedSame}},
		{"ungrouped and absent", 31, nil},
		{"own show by override, absent", 40, nil},
		{"zero", 0, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := NewOwnershipIndex(groups, entries).Of(c.aid)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("Of(%d) = %+v, want %+v", c.aid, got, c.want)
			}
		})
	}
	if !NewOwnershipIndex(groups, nil).Empty() || NewOwnershipIndex(groups, entries).Empty() {
		t.Error("Empty is wrong")
	}
	var nilIx *OwnershipIndex
	if nilIx.Of(11) != nil || !nilIx.Empty() {
		t.Error("a nil index must answer nothing")
	}
	// The answer does not depend on the order of the entries.
	rev := slices.Clone(entries)
	slices.Reverse(rev)
	if a, b := NewOwnershipIndex(groups, entries).Of(30), NewOwnershipIndex(groups, rev).Of(30); !reflect.DeepEqual(a, b) {
		t.Errorf("order dependent: %+v and %+v", a, b)
	}
}
