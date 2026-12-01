package library

import "sort"

// Relations of an ownership finding.
const (
	OwnedSame      = "same"      // the anime itself is in a reference library
	OwnedFranchise = "franchise" // another member of its franchise is
)

// ReferenceEntry is one AniDB anime seen in a reference library: a library
// another tool owns, which Kura only lists.
type ReferenceEntry struct {
	Root         string // name of the reference storage root
	RootID       int64
	AID          int
	ShowFolder   string
	SeasonFolder string
}

// Ownership says where an anime, or its franchise, already lives outside
// Kura's library.
type Ownership struct {
	Root         string `json:"root"`
	RootID       int64  `json:"root_id"`
	ShowFolder   string `json:"show_folder"`
	SeasonFolder string `json:"season_folder,omitempty"`
	// ViaAID is the anime found in the reference library: the anime asked
	// about (relation "same") or a member of its franchise.
	ViaAID   int    `json:"via_aid"`
	Relation string `json:"relation"`
}

// OwnershipIndex answers ownership questions over one snapshot of the
// reference entries and of the franchise groups.
type OwnershipIndex struct {
	groups  map[int]int
	byAID   map[int]ReferenceEntry
	byGroup map[int]ReferenceEntry
}

// refLess orders entries so that the answer for an anime is the same on
// every run: by root, show folder, season folder, AniDB ID.
func refLess(a, b ReferenceEntry) bool {
	switch {
	case a.Root != b.Root:
		return a.Root < b.Root
	case a.ShowFolder != b.ShowFolder:
		return a.ShowFolder < b.ShowFolder
	case a.SeasonFolder != b.SeasonFolder:
		return a.SeasonFolder < b.SeasonFolder
	}
	return a.AID < b.AID
}

// NewOwnershipIndex builds the index. groups is the planner's franchise
// membership (Anime.Group by AniDB ID): anime with the same non-zero group
// form one show in a franchise presentation, and an anime that is absent or
// 0 is a show of its own. Using the same map is the point: an anime
// conflicts with a reference library exactly when a franchise presentation
// would put it into a show that the reference library already has.
func NewOwnershipIndex(groups map[int]int, entries []ReferenceEntry) *OwnershipIndex {
	ix := &OwnershipIndex{groups: groups, byAID: map[int]ReferenceEntry{}, byGroup: map[int]ReferenceEntry{}}
	sorted := append([]ReferenceEntry(nil), entries...)
	sort.SliceStable(sorted, func(i, j int) bool { return refLess(sorted[i], sorted[j]) })
	for _, e := range sorted {
		if e.AID <= 0 {
			continue
		}
		if _, ok := ix.byAID[e.AID]; !ok {
			ix.byAID[e.AID] = e
		}
		if g := groups[e.AID]; g != 0 {
			if _, ok := ix.byGroup[g]; !ok {
				ix.byGroup[g] = e
			}
		}
	}
	return ix
}

// Of returns where the anime is owned elsewhere, or nil. The anime itself in
// a reference library is relation "same" and wins over a franchise member.
func (ix *OwnershipIndex) Of(aid int) *Ownership {
	if ix == nil || aid <= 0 {
		return nil
	}
	if e, ok := ix.byAID[aid]; ok {
		return &Ownership{Root: e.Root, RootID: e.RootID, ShowFolder: e.ShowFolder, SeasonFolder: e.SeasonFolder, ViaAID: e.AID, Relation: OwnedSame}
	}
	if g := ix.groups[aid]; g != 0 {
		if e, ok := ix.byGroup[g]; ok {
			return &Ownership{Root: e.Root, RootID: e.RootID, ShowFolder: e.ShowFolder, SeasonFolder: e.SeasonFolder, ViaAID: e.AID, Relation: OwnedFranchise}
		}
	}
	return nil
}

// Empty reports whether no reference library holds anything.
func (ix *OwnershipIndex) Empty() bool { return ix == nil || len(ix.byAID) == 0 }

// OwnedElsewhere is the ownership check as one call: is the anime, or any
// member of its franchise, present in a reference library?
func OwnedElsewhere(aid int, groups map[int]int, entries []ReferenceEntry) *Ownership {
	return NewOwnershipIndex(groups, entries).Of(aid)
}
