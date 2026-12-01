package library

import (
	"context"
	"fmt"
	"path"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// SettingMissingGraceHours is the settings key of the grace period.
const SettingMissingGraceHours = "library.missing_grace_hours"

// Load reads the planner's inputs from the database. last, when not nil,
// supplies the highest known episode numbers of an AniDB anime from the
// datasets, so the zero padding does not change as episodes are imported.
func Load(ctx context.Context, st *store.Store, last func(aid int) map[domain.EpKind]int) (Inputs, error) {
	in := Inputs{Now: st.Clock()}
	var hours float64
	if found, err := st.Setting(ctx, SettingMissingGraceHours, &hours); err != nil {
		return in, fmt.Errorf("setting %s: %w", SettingMissingGraceHours, err)
	} else if found && hours > 0 {
		in.MissingGrace = time.Duration(hours * float64(time.Hour))
	}
	q := st.Q()
	roots := map[int64]db.StorageRoot{}
	rs, err := q.ListStorageRoots(ctx)
	if err != nil {
		return in, err
	}
	for _, r := range rs {
		roots[r.ID] = r
	}
	original := map[int64]string{}
	titles, err := q.ListAnimeTitles(ctx)
	if err != nil {
		return in, err
	}
	for _, t := range titles {
		if t.Lang == "ja" && (t.Type == "official" || original[t.AnimeID] == "") {
			original[t.AnimeID] = t.Value
		}
	}
	maxes, err := q.MaxEpisodeNumbers(ctx)
	if err != nil {
		return in, err
	}
	seen := map[int64]map[domain.EpKind]int{}
	for _, m := range maxes {
		if seen[m.AnimeID] == nil {
			seen[m.AnimeID] = map[domain.EpKind]int{}
		}
		seen[m.AnimeID][domain.EpKind(m.Kind)] = int(m.MaxNumber)
	}
	anime, err := q.ListAnime(ctx)
	if err != nil {
		return in, err
	}
	for _, a := range anime {
		row := Anime{ID: a.ID, AID: int(a.AnidbAid.Int64), Title: a.MainTitle, OriginalTitle: original[a.ID],
			Year: int(a.Year.Int64), FolderName: a.FolderName.String, Last: map[domain.EpKind]int{}}
		for k, n := range seen[a.ID] {
			row.Last[k] = n
		}
		// What a person said about the length of a provisional anime fixes
		// its padding until the datasets know better.
		if n := int(a.EpisodeCount.Int64); n > row.Last[domain.KindRegular] {
			row.Last[domain.KindRegular] = n
		}
		if last != nil && row.AID != 0 {
			for k, n := range last(row.AID) {
				if n > row.Last[k] {
					row.Last[k] = n
				}
			}
		}
		in.Anime = append(in.Anime, row)
	}
	rows, err := q.ListPublishable(ctx)
	if err != nil {
		return in, err
	}
	for _, r := range rows {
		it := Item{AssetID: r.AssetID, AnimeID: r.AnimeID, Kind: domain.EpKind(r.Kind), Number: int(r.Number),
			Target: path.Join(roots[r.StorageRootID].MediaPath, r.RelPath), State: r.State,
			Resolution: int(r.Resolution), Version: int(r.ReleaseVersion), Size: r.Size, Manual: r.Manual != 0,
			Score: r.QualityScore.Int64, HasScore: r.QualityScore.Valid}
		if r.MissingSince.Valid {
			if t, err := store.ParseTime(r.MissingSince.String); err == nil {
				it.MissingSince = t
			}
		}
		in.Items = append(in.Items, it)
	}
	return in, nil
}

// StoreFolderNames records the folder names a plan assigned. A name is
// written only where none is stored, so it is assigned once and never
// changed by a later plan.
func StoreFolderNames(ctx context.Context, st *store.Store, names map[int64]string) error {
	if len(names) == 0 {
		return nil
	}
	return st.Tx(ctx, func(q *db.Queries) error {
		now := st.Now()
		for id, name := range names {
			if _, err := q.SetAnimeFolderName(ctx, db.SetAnimeFolderNameParams{FolderName: store.NullString(name), UpdatedAt: now, ID: id}); err != nil {
				return fmt.Errorf("folder name %q: %w", name, err)
			}
		}
		return nil
	})
}
