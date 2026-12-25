package api

import (
	"net/http"
	"sort"

	"github.com/crowquillx/kura/internal/library"
)

// ownedDTO renders an ownership finding; nil stays null.
func ownedDTO(o *library.Ownership) any {
	if o == nil {
		return nil
	}
	return M{"root": o.Root, "root_id": o.RootID, "show_folder": o.ShowFolder, "season_folder": o.SeasonFolder, "via_aid": o.ViaAID, "relation": o.Relation}
}

// handleOwnership answers GET /ownership?aid=N: is the anime, or a member
// of its franchise, in a reference library? The anime need not be in Kura's
// library, or known to the datasets.
func (s *Server) handleOwnership(w http.ResponseWriter, r *http.Request) error {
	aid, present, err := queryInt(r, "aid", 1, 1<<31-1)
	if err != nil {
		return err
	}
	if !present {
		return errField("aid", "the AniDB anime ID is required")
	}
	ctx := r.Context()
	ix, err := s.app.OwnershipIndex(ctx)
	if err != nil {
		return err
	}
	f, err := s.app.FranchiseOf(ctx, aid)
	if err != nil {
		return err
	}
	// Every place the anime itself was seen, for a person who wants to
	// look at the folders.
	entries, err := s.app.ReferenceEntries(ctx)
	if err != nil {
		return err
	}
	seen := []M{}
	for _, e := range entries {
		if e.AID == aid {
			seen = append(seen, M{"root": e.Root, "root_id": e.RootID, "show_folder": e.ShowFolder, "season_folder": e.SeasonFolder})
		}
	}
	o := ix.Of(aid)
	return writeJSON(w, http.StatusOK, M{"aid": aid, "owned": o != nil, "owned_elsewhere": ownedDTO(o), "policy": s.app.OwnedPolicy(ctx),
		"franchise_id": f.ID, "franchise_members": f.Members, "entries": seen, "reference_entries": len(entries)})
}

// handleOwnershipConflicts lists the library anime that a reference library
// already holds, as the last scan stored them. It is a review-style list:
// nothing in it is decided by Kura.
func (s *Server) handleOwnershipConflicts(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	rows, err := s.app.OwnershipConflicts(ctx)
	if err != nil {
		return err
	}
	relation := r.URL.Query().Get("relation")
	if relation != "" && relation != library.OwnedSame && relation != library.OwnedFranchise {
		return errField("relation", "one of same, franchise")
	}
	items := []M{}
	byRelation := map[string]int{library.OwnedSame: 0, library.OwnedFranchise: 0}
	for _, c := range rows {
		byRelation[c.Owned.Relation]++
		if relation != "" && c.Owned.Relation != relation {
			continue
		}
		o := c.Owned
		items = append(items, M{"anime_id": c.AnimeID, "aid": c.AID, "title": c.Title, "owned_elsewhere": ownedDTO(&o), "detected_at": c.DetectedAt,
			"assets": int64(0)})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i]["title"].(string) < items[j]["title"].(string) })
	shown := slicePage(items, p)
	if len(shown) > 0 {
		// Files are counted for the anime of this page, not for the library.
		ids, at := make([]int64, len(shown)), make(map[int64]M, len(shown))
		for i, it := range shown {
			ids[i] = it["anime_id"].(int64)
			at[ids[i]] = it
		}
		counts, err := s.app.Store.R().CountLibraryAssets(ctx, ids)
		if err != nil {
			return err
		}
		for _, c := range counts {
			at[c.ID]["assets"] = c.Assets
		}
	}
	out := p.envelope(shown, len(items))
	out["by_relation"] = byRelation
	out["policy"] = s.app.OwnedPolicy(ctx)
	return writeJSON(w, http.StatusOK, out)
}
