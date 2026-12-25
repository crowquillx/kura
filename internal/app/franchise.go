package app

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"

	"github.com/crowquillx/kura/internal/datasets"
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
	ext, err := a.loadExternal(ctx)
	if err != nil {
		return nil, nil, err
	}
	var data *datasets.Loaded
	if d, _, derr := a.Data(ctx); derr == nil {
		data = d
	}
	ids, overrides, err := a.franchiseRoots(ctx, a.Store.R(), ext, data)
	if err != nil {
		return nil, nil, err
	}
	overridden = map[int]bool{}
	for aid, id := range overrides {
		ids[aid] = id
		overridden[aid] = true
	}
	return ids, overridden, nil
}

// franchiseRoots joins anime into franchises and returns, for every anime
// that has a relation, the lowest AniDB ID of its franchise, plus the
// manual overrides (not applied).
//
// Two sources supply relations. AniDB's, stored when its HTTP API is
// configured, are preferred: between two anime that both have AniDB
// metadata only AniDB's relations count. Everything else is joined by
// AniList's relations, of the types in metadata.franchise_relations. The
// AniList graph is walked over every stored record, including anime the
// library does not hold, so two library anime are joined through a
// missing one between them.
func (a *App) franchiseRoots(ctx context.Context, q *db.Queries, ext *externalMeta, data *datasets.Loaded) (roots map[int]int, overrides map[int]int, err error) {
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
	union := func(x, y int) {
		x, y = find(x), find(y)
		if x == y {
			return
		}
		// The lower ID is the root, so the root is the franchise ID.
		if x < y {
			parent[y] = x
		} else {
			parent[x] = y
		}
	}
	for _, r := range rels {
		if FranchiseRelations[r.Type] {
			union(int(r.Aid), int(r.RelatedAid))
		}
	}
	if ext != nil && len(ext.media) > 0 {
		hasAniDB := map[int]bool{}
		rows, err := q.ListAniDBAnime(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rows {
			hasAniDB[int(r.Aid)] = true
		}
		// Components of the AniList graph, in a union-find of its own.
		mp := map[int]int{}
		var mfind func(int) int
		mfind = func(x int) int {
			p, ok := mp[x]
			if !ok || p == x {
				mp[x] = x
				return x
			}
			root := mfind(p)
			mp[x] = root
			return root
		}
		include := a.franchiseRelations(ctx)
		for id, m := range ext.media {
			mfind(id)
			for _, other := range m.Related(include) {
				if x, y := mfind(id), mfind(other); x != y {
					mp[max(x, y)] = min(x, y)
				}
			}
		}
		// The AniDB anime of each AniList record: what a refresh resolved,
		// and what the mapping datasets say.
		aidsOf := map[int][]int{}
		for aid, ids := range ext.links {
			for _, id := range ids {
				aidsOf[id] = append(aidsOf[id], aid)
			}
		}
		if data != nil {
			for id := range mp {
				aidsOf[id] = append(aidsOf[id], data.Index.AnimeByExternal("anilist", strconv.Itoa(id))...)
			}
		}
		members := map[int][]int{}
		for id := range mp {
			root := mfind(id)
			members[root] = append(members[root], aidsOf[id]...)
		}
		for _, aids := range members {
			sort.Ints(aids)
			for i := 0; i < len(aids); i++ {
				find(aids[i])
				for j := i + 1; j < len(aids); j++ {
					if aids[i] != aids[j] && !(hasAniDB[aids[i]] && hasAniDB[aids[j]]) {
						union(aids[i], aids[j])
					}
				}
			}
		}
	}
	roots = map[int]int{}
	for aid := range parent {
		roots[aid] = find(aid)
	}
	overrides = map[int]int{}
	ov, err := q.ListFranchiseOverrides(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, o := range ov {
		overrides[int(o.Aid)] = int(o.FranchiseID)
	}
	return roots, overrides, nil
}

// franchiseGroups returns the planner's group of every anime that is not a
// show of its own: anime with the same group form one show. An override
// that names the anime itself makes it its own show (a negative group no
// other anime shares, unless another override names it); an override that
// names another anime puts it into that anime's group.
func (a *App) franchiseGroups(ctx context.Context, q *db.Queries, ext *externalMeta, data *datasets.Loaded) (map[int]int, error) {
	roots, overrides, err := a.franchiseRoots(ctx, q, ext, data)
	if err != nil {
		return nil, err
	}
	groups := map[int]int{}
	for aid, root := range roots {
		groups[aid] = root
	}
	own := func(aid int) bool { return overrides[aid] == aid }
	for aid, target := range overrides {
		switch {
		case target == aid, own(target):
			groups[aid] = -target
		default:
			if root, ok := roots[target]; ok {
				groups[aid] = root
			} else {
				groups[aid] = target
			}
		}
	}
	// An anime nothing else is grouped with needs no group; but the target
	// of an override must share the group of what was moved to it.
	for aid, target := range overrides {
		if target != aid && !own(target) {
			if _, ok := groups[target]; !ok {
				groups[target] = groups[aid]
			}
		}
	}
	return groups, nil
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
