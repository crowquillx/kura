package app

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"github.com/crowquillx/kura/internal/store/db"
)

// FranchiseRelations are the AniDB relation types that tie two anime into
// one franchise. "character", "same_setting" and "other" do not: they
// connect works that merely share a cast member or a world.
var FranchiseRelations = map[string]bool{
	"sequel": true, "prequel": true, "parent_story": true, "side_story": true,
	"summary": true, "full_story": true, "alternative_version": true, "alternative_setting": true,
}

// RelatedAnime is one relation of an anime.
type RelatedAnime struct {
	AID   int    `json:"aid"`
	Type  string `json:"type"`
	Title string `json:"title"`
	// Direction is "outgoing" for a relation the anime's own AniDB record
	// states, and "incoming" for one that only the other anime's record
	// states (its type is then that record's, seen from the other side).
	Direction string `json:"direction"`
	// InFranchise is true when the relation type ties the two into one
	// franchise.
	InFranchise bool `json:"in_franchise"`
	// AnimeID is the library's row of the related anime, nil when the
	// library does not hold it.
	AnimeID *int64 `json:"anime_id"`
}

// Franchise is the derived grouping of one anime.
type Franchise struct {
	// ID is the lowest AniDB ID among the anime connected to this one by
	// franchise relations, or the value of a manual override. An anime with
	// no stored relation is its own franchise.
	ID       int   `json:"franchise_id"`
	Members  []int `json:"members"`
	Override bool  `json:"override"`
}

// franchiseIndex computes the franchise of every anime Kura has relations
// for: the connected components over the franchise relations, read in both
// directions, with the manual overrides applied last.
func (a *App) franchiseIndex(ctx context.Context) (ids map[int]int, overridden map[int]bool, err error) {
	q := a.Store.Q()
	rels, err := q.ListAniDBRelations(ctx)
	if err != nil {
		return nil, nil, err
	}
	parent := map[int]int{}
	var find func(int) int
	find = func(x int) int {
		p, ok := parent[x]
		if !ok {
			parent[x] = x
			return x
		}
		if p == x {
			return x
		}
		root := find(p)
		parent[x] = root
		return root
	}
	for _, r := range rels {
		if !FranchiseRelations[r.Type] {
			continue
		}
		x, y := find(int(r.Aid)), find(int(r.RelatedAid))
		if x == y {
			continue
		}
		// The lower ID is the root, so the root is the franchise ID.
		if x < y {
			parent[y] = x
		} else {
			parent[x] = y
		}
	}
	ids = map[int]int{}
	for aid := range parent {
		ids[aid] = find(aid)
	}
	overridden = map[int]bool{}
	ov, err := q.ListFranchiseOverrides(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, o := range ov {
		ids[int(o.Aid)] = int(o.FranchiseID)
		overridden[int(o.Aid)] = true
	}
	return ids, overridden, nil
}

// FranchiseIDs returns the franchise ID of every anime that has stored
// relations or an override. An anime that is not in the map is its own
// franchise.
func (a *App) FranchiseIDs(ctx context.Context) (map[int]int, error) {
	ids, _, err := a.franchiseIndex(ctx)
	return ids, err
}

// FranchiseOf returns the franchise of one anime.
func (a *App) FranchiseOf(ctx context.Context, aid int) (Franchise, error) {
	ids, overridden, err := a.franchiseIndex(ctx)
	if err != nil {
		return Franchise{}, err
	}
	f := Franchise{ID: aid, Override: overridden[aid], Members: []int{}}
	if id, ok := ids[aid]; ok {
		f.ID = id
	}
	seen := false
	for other, id := range ids {
		if id == f.ID {
			f.Members = append(f.Members, other)
			seen = seen || other == aid
		}
	}
	if !seen {
		f.Members = append(f.Members, aid)
	}
	sort.Ints(f.Members)
	return f, nil
}

// Related lists the relations of an anime: the ones its own record states
// and the ones other stored records state about it.
func (a *App) Related(ctx context.Context, aid int) ([]RelatedAnime, error) {
	q := a.Store.Q()
	rels, err := q.ListAniDBRelations(ctx)
	if err != nil {
		return nil, err
	}
	out := []RelatedAnime{}
	stated := map[int]bool{}
	for _, r := range rels {
		if int(r.Aid) == aid {
			stated[int(r.RelatedAid)] = true
			out = append(out, RelatedAnime{AID: int(r.RelatedAid), Type: r.Type, Title: r.Title, Direction: "outgoing", InFranchise: FranchiseRelations[r.Type]})
		}
	}
	for _, r := range rels {
		if int(r.RelatedAid) == aid && !stated[int(r.Aid)] {
			out = append(out, RelatedAnime{AID: int(r.Aid), Type: r.Type, Direction: "incoming", InFranchise: FranchiseRelations[r.Type]})
		}
	}
	for i := range out {
		row, err := q.GetAnimeByAID(ctx, sql.NullInt64{Int64: int64(out[i].AID), Valid: true})
		switch {
		case err == nil:
			id := row.ID
			out[i].AnimeID = &id
			if out[i].Title == "" {
				out[i].Title = row.MainTitle
			}
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].AID < out[j].AID })
	return out, nil
}

// SetFranchiseOverride puts an anime into a franchise by hand; 0 removes
// the override.
func (a *App) SetFranchiseOverride(ctx context.Context, aid, franchiseID int, note string) error {
	if franchiseID == 0 {
		_, err := a.Store.Q().DeleteFranchiseOverride(ctx, int64(aid))
		return err
	}
	return a.Store.Q().UpsertFranchiseOverride(ctx, db.UpsertFranchiseOverrideParams{Aid: int64(aid), FranchiseID: int64(franchiseID), Note: note, CreatedAt: a.Store.Now()})
}
