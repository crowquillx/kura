package library

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// SettingMissingGraceHours is the settings key of the grace period.
const SettingMissingGraceHours = "library.missing_grace_hours"

// SettingTitleOrder is the settings key of the title language preference:
// a JSON list of language codes, DefaultTitleOrder when unset.
const SettingTitleOrder = "metadata.title_language_order"

// TitleOrder reads the title language preference.
func TitleOrder(ctx context.Context, st *store.Store) ([]string, error) {
	var order []string
	found, err := st.Setting(ctx, SettingTitleOrder, &order)
	if err != nil {
		return nil, fmt.Errorf("setting %s: %w", SettingTitleOrder, err)
	}
	if !found || len(order) == 0 {
		return append([]string(nil), DefaultTitleOrder...), nil
	}
	return order, nil
}

// LoadMeta reads the stored AniDB metadata of every anime, by AniDB ID,
// with titles chosen by the language preference. Posters are not read
// here: the caller adds them from its image cache.
func LoadMeta(ctx context.Context, st *store.Store) (map[int]*Meta, error) {
	q := st.Q()
	return loadMeta(ctx, st, q.ListAniDBAnime, q.ListAniDBTitles, q.ListAniDBEpisodeTitles, q.ListAniDBEpisodes)
}

// LoadMetaOf is LoadMeta for some anime: it reads their rows only.
func LoadMetaOf(ctx context.Context, st *store.Store, aids []int) (map[int]*Meta, error) {
	q, list := st.R(), store.JSONList(aids)
	return loadMeta(ctx, st,
		func(ctx context.Context) ([]db.AnidbAnime, error) { return q.ListAniDBAnimeIn(ctx, list) },
		func(ctx context.Context) ([]db.AnidbTitle, error) { return q.ListAniDBTitlesIn(ctx, list) },
		func(ctx context.Context) ([]db.ListAniDBEpisodeTitlesRow, error) {
			rows, err := q.ListAniDBEpisodeTitlesIn(ctx, list)
			out := make([]db.ListAniDBEpisodeTitlesRow, len(rows))
			for i, r := range rows {
				out[i] = db.ListAniDBEpisodeTitlesRow(r)
			}
			return out, err
		},
		func(ctx context.Context) ([]db.AnidbEpisode, error) { return q.ListAniDBEpisodesIn(ctx, list) })
}

func loadMeta(ctx context.Context, st *store.Store, listAnime func(context.Context) ([]db.AnidbAnime, error), listTitles func(context.Context) ([]db.AnidbTitle, error),
	listEpisodeTitles func(context.Context) ([]db.ListAniDBEpisodeTitlesRow, error), listEpisodes func(context.Context) ([]db.AnidbEpisode, error)) (map[int]*Meta, error) {
	order, err := TitleOrder(ctx, st)
	if err != nil {
		return nil, err
	}
	rows, err := listAnime(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int]*Meta{}
	if len(rows) == 0 {
		return out, nil
	}
	titles := map[int][]domain.Title{}
	trs, err := listTitles(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range trs {
		titles[int(t.Aid)] = append(titles[int(t.Aid)], domain.Title{Lang: t.Lang, Type: t.Type, Value: t.Value})
	}
	epTitles := map[int64]map[string]string{}
	ets, err := listEpisodeTitles(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range ets {
		if epTitles[t.Eid] == nil {
			epTitles[t.Eid] = map[string]string{}
		}
		// Several titles in one language: the first in stored order.
		if epTitles[t.Eid][t.Lang] == "" {
			epTitles[t.Eid][t.Lang] = t.Value
		}
	}
	for _, r := range rows {
		m := &Meta{Plot: CleanDescription(r.Description), StartDate: r.StartDate, EndDate: r.EndDate, Episodes: map[EpisodeKey]EpisodeMeta{}}
		ts := titles[int(r.Aid)]
		m.Title = PreferredTitle(ts, order, "")
		m.OriginalTitle = PreferredTitle(ts, []string{"ja"}, "")
		var tags []struct {
			Name   string `json:"name"`
			Weight int    `json:"weight"`
		}
		_ = json.Unmarshal([]byte(r.Tags), &tags)
		for _, t := range tags {
			// Weight 0 marks AniDB's bookkeeping tags.
			if t.Weight > 0 && strings.TrimSpace(t.Name) != "" {
				m.Tags = append(m.Tags, t.Name)
			}
		}
		out[int(r.Aid)] = m
	}
	eps, err := listEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range eps {
		m := out[int(e.Aid)]
		if m == nil {
			continue
		}
		m.Episodes[EpisodeKey{domain.EpKind(e.Kind), int(e.Number)}] = EpisodeMeta{EID: int(e.Eid), Title: PreferredEpisodeTitle(epTitles[e.Eid], order),
			AirDate: e.AirDate, Plot: CleanDescription(e.Summary), Runtime: int(e.LengthMinutes)}
	}
	return out, nil
}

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
	meta, err := LoadMeta(ctx, st)
	if err != nil {
		return in, err
	}
	for _, a := range anime {
		row := Anime{ID: a.ID, AID: int(a.AnidbAid.Int64), Title: a.MainTitle, OriginalTitle: original[a.ID],
			Year: int(a.Year.Int64), FolderName: a.FolderName.String, AddedAt: a.CreatedAt, Last: map[domain.EpKind]int{}}
		if a.AnidbAid.Valid {
			row.Meta = meta[row.AID]
		}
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
	brokenRows, err := q.ListBrokenReplacedAssets(ctx)
	if err != nil {
		return in, err
	}
	broken := map[int64]bool{}
	for _, b := range brokenRows {
		broken[b.AssetID] = true
	}
	for _, r := range rows {
		it := Item{AssetID: r.AssetID, AnimeID: r.AnimeID, Kind: domain.EpKind(r.Kind), Number: int(r.Number),
			Target: path.Join(roots[r.StorageRootID].MediaPath, r.RelPath), State: r.State,
			Resolution: int(r.Resolution), Version: int(r.ReleaseVersion), Size: r.Size, Manual: r.Manual != 0,
			Score: r.QualityScore.Int64, HasScore: r.QualityScore.Valid,
			// A root Kura manages has no external manager whose links
			// could say anything about an asset.
			Unreferenced: r.Unreferenced != 0 && roots[r.StorageRootID].Managed == 0,
			Broken:       broken[r.AssetID]}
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

// LoadLayout reads what a franchise presentation has stored: its shows and
// the season of every anime placed so far.
func LoadLayout(ctx context.Context, st *store.Store, presentationID int64) (Layout, error) {
	var l Layout
	q := st.Q()
	shows, err := q.ListPresentationShows(ctx, presentationID)
	if err != nil {
		return l, err
	}
	for _, s := range shows {
		l.Shows = append(l.Shows, StoredShow{ID: s.ID, Folder: s.FolderName, Title: s.Title, Year: int(s.Year), IDMode: s.ShowIDMode, SyntheticIMDb: s.SyntheticImdb, SeasonOrder: s.SeasonOrder})
	}
	seasons, err := q.ListPresentationSeasons(ctx, presentationID)
	if err != nil {
		return l, err
	}
	for _, s := range seasons {
		l.Seasons = append(l.Seasons, StoredSeason{AnimeID: s.AnimeID, ShowID: s.ShowID, Season: int(s.Season), Title: s.Title})
	}
	return l, nil
}

// StoreLayout records the shows and seasons a plan assigned, and the
// seasons it renumbered into the order of release (ADR 0026). It runs
// before the plan is applied, in one transaction. A plan never changes a
// stored show's folder or title, nor a season's title; it changes a
// season number only to put a show in mode release into the order of
// release.
func StoreLayout(ctx context.Context, st *store.Store, presentationID int64, rep Report) error {
	if len(rep.NewShows) == 0 && len(rep.NewSeasons) == 0 && len(rep.Reordered) == 0 {
		return nil
	}
	return st.Tx(ctx, func(q *db.Queries) error {
		now := st.Now()
		// Renumbered seasons first: a member this plan placed in a
		// renumbered show takes a number a stored season may hold now.
		for _, ro := range rep.Reordered {
			if err := q.MoveSeasonsOfShowAside(ctx, ro.ShowID); err != nil {
				return fmt.Errorf("reorder show %d: %w", ro.ShowID, err)
			}
			moved := map[int64]bool{}
			for _, m := range ro.Moves {
				moved[m.AnimeID] = true
				if err := q.SetPresentationSeasonNumber(ctx, db.SetPresentationSeasonNumberParams{Season: int64(m.To), UpdatedAt: now,
					PresentationID: presentationID, AnimeID: m.AnimeID}); err != nil {
					return fmt.Errorf("reorder show %d: season %d to %d: %w", ro.ShowID, m.From, m.To, err)
				}
			}
			// The seasons that kept their number come back from aside.
			rows, err := q.ListSeasonsOfShow(ctx, ro.ShowID)
			if err != nil {
				return err
			}
			for _, r := range rows {
				if !moved[r.AnimeID] && r.Season > 100000 {
					if err := q.SetPresentationSeasonNumber(ctx, db.SetPresentationSeasonNumberParams{Season: r.Season - 100000, UpdatedAt: r.UpdatedAt,
						PresentationID: presentationID, AnimeID: r.AnimeID}); err != nil {
						return err
					}
				}
			}
			if err := q.MarkShowReordered(ctx, db.MarkShowReorderedParams{ReorderedAt: now, UpdatedAt: now, ID: ro.ShowID}); err != nil {
				return err
			}
		}
		ids := map[int]int64{}
		for _, s := range rep.NewShows {
			id, err := q.InsertPresentationShow(ctx, db.InsertPresentationShowParams{PresentationID: presentationID, FolderName: s.Folder,
				Title: s.Title, Year: int64(s.Year), CreatedAt: now, UpdatedAt: now})
			if err != nil {
				return fmt.Errorf("show %q: %w", s.Folder, err)
			}
			ids[s.Ref] = id
		}
		for _, s := range rep.NewSeasons {
			show := s.ShowID
			if show == 0 {
				show = ids[s.ShowRef]
			}
			if err := q.InsertPresentationSeason(ctx, db.InsertPresentationSeasonParams{PresentationID: presentationID, AnimeID: s.AnimeID,
				ShowID: show, Season: int64(s.Season), Title: s.Title, CreatedAt: now, UpdatedAt: now}); err != nil {
				return fmt.Errorf("season %d of show %d: %w", s.Season, show, err)
			}
		}
		return nil
	})
}
