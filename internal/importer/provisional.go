package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// AnimeTypes are the anime types a provisional entry may have: the ones the
// mapping datasets use.
var AnimeTypes = []string{"TV", "Movie", "OVA", "ONA", "Special", "Music Video", "Other"}

// Provisional describes an anime the datasets do not know, as a person
// states it.
type Provisional struct {
	Title string
	Type  string
	// EpisodeCount is the number of regular episodes, 0 when unknown.
	EpisodeCount int
}

// ProvisionalEpisode addresses an episode of a provisional anime. There is
// no AniDB anime ID yet, so the coordinate is (anime row, kind, number).
type ProvisionalEpisode struct {
	Kind   domain.EpKind `json:"kind"`
	Number int           `json:"number"`
}

// Errors of the provisional path.
var (
	ErrNoAnime        = errors.New("importer: no such anime")
	ErrNotProvisional = errors.New("importer: the anime is not provisional")
	ErrAIDInUse       = errors.New("importer: another anime row already has this AniDB ID")
	ErrUnknownAID     = errors.New("importer: the AniDB anime is not in the loaded datasets")
	ErrEpisodeRange   = errors.New("importer: an episode of the provisional anime does not exist in the AniDB anime")
	ErrBadProvisional = errors.New("importer: invalid provisional anime")
)

func episodesLabel(eps []ProvisionalEpisode) string {
	var parts []string
	for _, e := range eps {
		parts = append(parts, domain.EpisodeRef{Kind: e.Kind, Number: e.Number}.Label())
	}
	return strings.Join(parts, ", ")
}

// ConfirmProvisional records a person's decision that an asset is the given
// episodes of an anime the datasets do not know. The anime row is created
// with anidb_aid NULL and provisional = 1, or reused when a provisional
// anime with the same normalised title exists, so the files of one show end
// up under one row. The identification is manual and is never replaced by a
// later run. PromoteAnime binds the row to an AniDB anime later.
func (e *Engine) ConfirmProvisional(ctx context.Context, assetID int64, p Provisional, eps []ProvisionalEpisode, note string) (animeID int64, err error) {
	p.Title = strings.TrimSpace(p.Title)
	norm := parse.NormalizeTitle(p.Title)
	switch {
	case p.Title == "" || norm == "":
		return 0, fmt.Errorf("%w: a title is required", ErrBadProvisional)
	case !slices.Contains(AnimeTypes, p.Type):
		return 0, fmt.Errorf("%w: type must be one of %s", ErrBadProvisional, strings.Join(AnimeTypes, ", "))
	case p.EpisodeCount < 0:
		return 0, fmt.Errorf("%w: episode_count must not be negative", ErrBadProvisional)
	case len(eps) == 0:
		return 0, fmt.Errorf("%w: at least one episode is required", ErrBadProvisional)
	}
	seen := map[ProvisionalEpisode]bool{}
	for _, ep := range eps {
		switch {
		case !domain.ValidKind(ep.Kind) || ep.Number < 1:
			return 0, fmt.Errorf("%w: invalid episode %+v", ErrBadProvisional, ep)
		case seen[ep]:
			return 0, fmt.Errorf("%w: episode %s is listed twice", ErrBadProvisional, domain.EpisodeRef{Kind: ep.Kind, Number: ep.Number}.Label())
		case ep.Kind == domain.KindRegular && p.EpisodeCount > 0 && ep.Number > p.EpisodeCount:
			return 0, fmt.Errorf("%w: episode %d is above the stated episode count %d", ErrBadProvisional, ep.Number, p.EpisodeCount)
		}
		seen[ep] = true
	}
	sort.Slice(eps, func(i, j int) bool {
		if eps[i].Kind != eps[j].Kind {
			return eps[i].Kind < eps[j].Kind
		}
		return eps[i].Number < eps[j].Number
	})
	s, err := e.newSession(ctx)
	if err != nil {
		return 0, err
	}
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetAsset(ctx, assetID); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %d", ErrNoAsset, assetID)
		} else if err != nil {
			return err
		}
		rows, err := q.ListProvisionalAnime(ctx)
		if err != nil {
			return err
		}
		var row db.Anime
		for _, r := range rows {
			if parse.NormalizeTitle(r.MainTitle) == norm {
				row = r
				break
			}
		}
		now := e.Store.Now()
		if row.ID == 0 {
			id, err := q.InsertProvisionalAnime(ctx, db.InsertProvisionalAnimeParams{Type: p.Type, MainTitle: p.Title,
				EpisodeCount: store.NullInt(int64(p.EpisodeCount)), CreatedAt: now, UpdatedAt: now})
			if err != nil {
				return fmt.Errorf("insert provisional anime: %w", err)
			}
			row.ID, row.MainTitle = id, p.Title
			// The title is typed "provisional" so that it stays apart from
			// the dataset titles a promotion adds.
			if err := q.InsertAnimeTitle(ctx, db.InsertAnimeTitleParams{AnimeID: id, Type: "provisional", Value: p.Title}); err != nil {
				return err
			}
			if err := e.Store.Emit(ctx, q, "anime.provisional_created", map[string]any{"anime_id": id, "title": p.Title, "type": p.Type, "episode_count": p.EpisodeCount}); err != nil {
				return err
			}
		} else if p.EpisodeCount > 0 {
			if err := q.SetProvisionalEpisodeCount(ctx, db.SetProvisionalEpisodeCountParams{EpisodeCount: store.NullInt(int64(p.EpisodeCount)), UpdatedAt: now, ID: row.ID}); err != nil {
				return err
			}
		} else if n := int(row.EpisodeCount.Int64); n > 0 {
			for _, ep := range eps {
				if ep.Kind == domain.KindRegular && ep.Number > n {
					return fmt.Errorf("%w: episode %d is above the episode count %d stored for this provisional anime", ErrBadProvisional, ep.Number, n)
				}
			}
		}
		animeID = row.ID
		var ids []int64
		for _, ep := range eps {
			id, ok, err := s.episodeID(ctx, q, row.ID, ep.Kind, int64(ep.Number))
			if err != nil {
				return err
			}
			if !ok {
				if id, err = q.InsertEpisode(ctx, db.InsertEpisodeParams{AnimeID: row.ID, Kind: string(ep.Kind), Number: int64(ep.Number)}); err != nil {
					return fmt.Errorf("insert episode %+v: %w", ep, err)
				}
				s.rememberEpisode(row.ID, ep.Kind, int64(ep.Number), id)
			}
			ids = append(ids, id)
		}
		res := identify.Result{Status: identify.StatusConfirmed, Tier: domain.TierInferred, Confidence: 1,
			Summary: fmt.Sprintf("confirmed by a person as provisional anime %q (no AniDB ID yet): ep %s", row.MainTitle, episodesLabel(eps)),
			Evidence: []identify.Evidence{{Kind: "manual", Provenance: "user", Verdict: identify.VerdictSupports, Weight: 1,
				Detail: map[string]any{"note": note, "provisional_anime_id": row.ID, "provisional_title": row.MainTitle, "episodes": eps}}}}
		return s.persist(ctx, q, assetID, res, res.Hash(), true, ids)
	})
	return animeID, err
}

// PromoteAnime binds a provisional anime to an AniDB anime. In one
// transaction it sets the AniDB ID, takes type, year and titles from the
// dataset record, gives the episodes their AniDB episode IDs where the
// datasets know them, and renames the keys of the anime's published links
// from the provisional form to the AniDB form. Episodes keep their kind and
// number: those are now AniDB coordinates under the new ID, so every one of
// them must exist in the dataset record. folder_name is not touched, so the
// published tree stays where it is.
//
// It refuses an AniDB ID that another anime row already has: merging two
// rows is not implemented.
func (e *Engine) PromoteAnime(ctx context.Context, animeID int64, aid int) error {
	rec, ok := e.Data.Index.Anime(aid)
	if !ok || aid <= 0 {
		return fmt.Errorf("%w: %d", ErrUnknownAID, aid)
	}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		row, err := q.GetAnime(ctx, animeID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %d", ErrNoAnime, animeID)
		}
		if err != nil {
			return err
		}
		if row.Provisional == 0 || row.AnidbAid.Valid {
			return fmt.Errorf("%w: %d", ErrNotProvisional, animeID)
		}
		if other, err := q.GetAnimeByAID(ctx, sql.NullInt64{Int64: int64(aid), Valid: true}); err == nil {
			return fmt.Errorf("%w: aid %d is anime %d", ErrAIDInUse, aid, other.ID)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		eps, err := q.ListEpisodesOfAnime(ctx, animeID)
		if err != nil {
			return err
		}
		for _, ep := range eps {
			if last, known := rec.Last[domain.EpKind(ep.Kind)]; (known || len(rec.Last) > 0) && int(ep.Number) > last {
				return fmt.Errorf("%w: %s (the datasets know %d of kind %s for aid %d)", ErrEpisodeRange,
					domain.EpisodeRef{Kind: domain.EpKind(ep.Kind), Number: int(ep.Number)}.Label(), last, ep.Kind, aid)
			}
		}
		title := row.MainTitle
		for _, t := range rec.Titles {
			if t.Type == "main" {
				title = t.Value
				break
			}
		}
		now := e.Store.Now()
		n, err := q.PromoteAnime(ctx, db.PromoteAnimeParams{AnidbAid: sql.NullInt64{Int64: int64(aid), Valid: true}, Type: rec.Type, MainTitle: title,
			Year: store.NullInt(int64(rec.Year)), UpdatedAt: now, ID: animeID})
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%w: %d", ErrNotProvisional, animeID)
		}
		for _, t := range rec.Titles {
			if err := q.InsertAnimeTitle(ctx, db.InsertAnimeTitleParams{AnimeID: animeID, Lang: t.Lang, Type: t.Type, Value: t.Value}); err != nil {
				return err
			}
		}
		for _, l := range rec.Links {
			if err := q.InsertAnimeLink(ctx, db.InsertAnimeLinkParams{AnimeID: animeID, Provider: l.Provider, ObjKind: l.ObjKind, ExternalID: l.ExternalID, Source: l.Source}); err != nil {
				return err
			}
		}
		for _, ep := range eps {
			ref := domain.EpisodeRef{AID: aid, Kind: domain.EpKind(ep.Kind), Number: int(ep.Number)}
			if eid := e.Data.EIDs[ref]; eid != 0 && !ep.AnidbEid.Valid {
				if err := q.SetEpisodeEID(ctx, db.SetEpisodeEIDParams{AnidbEid: store.NullInt(int64(eid)), ID: ep.ID}); err != nil {
					return fmt.Errorf("episode %s: %w", ref.Label(), err)
				}
			}
		}
		// The planner derives a link's key from the anime's identity. The
		// keys in the owned manifest follow it here, in the same
		// transaction, so the next plan sees the links it expects and moves
		// nothing.
		rekeyed, err := q.RekeyPublishedLinks(ctx, db.RekeyPublishedLinksParams{NewPrefix: domain.EpisodeKeyPrefix(aid, animeID), OldPrefix: domain.EpisodeKeyPrefix(0, animeID)})
		if err != nil {
			return err
		}
		return e.Store.Emit(ctx, q, "anime.promoted", map[string]any{"anime_id": animeID, "aid": aid, "previous_title": row.MainTitle,
			"title": title, "episodes": len(eps), "published_links_rekeyed": rekeyed})
	})
}
