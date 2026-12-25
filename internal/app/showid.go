package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store/db"
)

// settingShowIDSalt holds the installation's show ID salt: a number from 0
// to 999, drawn once, at the first use of show ID mode synthetic_imdb. It
// is not in SettingDefs: changing it would change nothing (an assigned ID
// is stored and never built again) and it is not a secret.
const settingShowIDSalt = "publish.show_id_salt"

// ShowIDInherit is the mode of a show that follows its presentation.
const ShowIDInherit = "inherit"

// Errors of the show ID actions. The API maps them to 422 and 409.
var (
	ErrInvalidShowIDMode = errors.New("unknown show ID mode")
	ErrNoPublishedShow   = errors.New("no published show has this ID")
)

// ShowIDRefused reports a show ID mode a show cannot have.
type ShowIDRefused struct{ Reason string }

func (e *ShowIDRefused) Error() string { return "show ID mode tmdb: " + e.Reason }

// showIDSalt returns the installation's salt, drawing and storing it at the
// first call.
func (a *App) showIDSalt(ctx context.Context) (int, error) {
	salt := -1
	err := a.Store.Tx(ctx, func(q *db.Queries) error {
		raw, err := q.GetSetting(ctx, settingShowIDSalt)
		if err == nil {
			var v int
			if json.Unmarshal([]byte(raw), &v) == nil && v >= 0 && v <= library.MaxShowIDSalt {
				salt = v
				return nil
			}
			return fmt.Errorf("the stored setting %s is not a number from 0 to %d", settingShowIDSalt, library.MaxShowIDSalt)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		n, err := rand.Int(rand.Reader, big.NewInt(library.MaxShowIDSalt+1))
		if err != nil {
			return fmt.Errorf("draw the show ID salt: %w", err)
		}
		salt = int(n.Int64())
		return q.UpsertSetting(ctx, db.UpsertSettingParams{Key: settingShowIDSalt, Value: fmt.Sprint(salt), UpdatedAt: a.Store.Now()})
	})
	return salt, err
}

// assignShowIDs gives a synthetic IMDb ID to every stored show of the
// presentation whose mode is synthetic_imdb and that has none, and returns
// how many it assigned. An ID is written once: no later call, mode change
// or salt changes it.
func (a *App) assignShowIDs(ctx context.Context, pres db.Presentation) (int, error) {
	if pres.Mode != library.ModeFranchise {
		return 0, nil
	}
	shows, err := a.Store.Q().ListPresentationShows(ctx, pres.ID)
	if err != nil {
		return 0, err
	}
	var need []db.PresentationShow
	for _, sh := range shows {
		mode := sh.ShowIDMode
		if mode == "" {
			mode = pres.ShowIDMode
		}
		if mode == library.ShowIDSyntheticIMDb && sh.SyntheticImdb == "" {
			need = append(need, sh)
		}
	}
	if len(need) == 0 {
		return 0, nil
	}
	salt, err := a.showIDSalt(ctx)
	if err != nil {
		return 0, err
	}
	assigned := 0
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		assigned = 0
		now := a.Store.Now()
		for _, sh := range need {
			id, err := library.SyntheticIMDb(salt, sh.ID)
			if err != nil {
				return err
			}
			n, err := q.SetShowSyntheticIMDb(ctx, db.SetShowSyntheticIMDbParams{SyntheticImdb: id, UpdatedAt: now, ID: sh.ID})
			if err != nil {
				return fmt.Errorf("synthetic ID of show %d: %w", sh.ID, err)
			}
			assigned += int(n)
		}
		return nil
	})
	return assigned, err
}

// SetShowIDMode sets which provider ID the tvshow.nfo of the presentation's
// shows carries. It changes the stored option, and assigns synthetic IDs
// when the new mode needs them; the next publish rewrites the tvshow.nfo
// files and nothing else.
func (a *App) SetShowIDMode(ctx context.Context, pres db.Presentation, mode string) (db.Presentation, error) {
	if !library.ValidShowIDMode(mode) {
		return pres, ErrInvalidShowIDMode
	}
	if mode != library.ShowIDNone && pres.Mode != library.ModeFranchise {
		return pres, ErrNotFranchise
	}
	if mode == pres.ShowIDMode {
		return pres, nil
	}
	old := pres.ShowIDMode
	err := a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetPresentationShowIDMode(ctx, db.SetPresentationShowIDModeParams{ShowIDMode: mode, ID: pres.ID}); err != nil {
			return err
		}
		return a.Store.Emit(ctx, q, "presentation.show_id_mode_changed", map[string]any{"presentation": pres.Name, "from": old, "to": mode})
	})
	if err != nil {
		return pres, err
	}
	pres.ShowIDMode = mode
	_, err = a.assignShowIDs(ctx, pres)
	return pres, err
}

// SetShowIDModeOfShow sets the show ID mode of one show, or with
// ShowIDInherit (or "") makes it follow the presentation again. Mode tmdb
// is refused for a show whose franchise a reference library holds, and for
// one whose first member the datasets tie to no TMDB series.
func (a *App) SetShowIDModeOfShow(ctx context.Context, pres db.Presentation, showID int64, mode string) (ShowView, error) {
	if mode == ShowIDInherit {
		mode = ""
	}
	if mode != "" && !library.ValidShowIDMode(mode) {
		return ShowView{}, ErrInvalidShowIDMode
	}
	st, err := a.loadLayout(ctx, pres)
	if err != nil {
		return ShowView{}, err
	}
	sh, ok := st.show(showID)
	if !ok {
		return ShowView{}, ErrNoSuchShow
	}
	if mode == library.ShowIDTMDB {
		members, _ := st.bySeasonNumbered(showID)
		if _, problem := library.TMDBShowID(members); problem != "" {
			return ShowView{}, &ShowIDRefused{Reason: problem}
		}
	}
	if mode != sh.ShowIDMode {
		err = a.Store.Tx(ctx, func(q *db.Queries) error {
			if err := q.SetShowIDModeOfShow(ctx, db.SetShowIDModeOfShowParams{ShowIDMode: mode, UpdatedAt: a.Store.Now(), ID: showID}); err != nil {
				return err
			}
			to := mode
			if to == "" {
				to = ShowIDInherit
			}
			return a.Store.Emit(ctx, q, "presentation.show_id_mode_changed", map[string]any{"presentation": pres.Name, "show_id": showID, "show": sh.FolderName, "to": to})
		})
		if err != nil {
			return ShowView{}, err
		}
		if _, err := a.assignShowIDs(ctx, pres); err != nil {
			return ShowView{}, err
		}
	}
	return a.showView(ctx, pres, showID)
}

// PublishedEpisode is the AniDB episode behind a season and episode number
// of a published show.
type PublishedEpisode struct {
	PresentationID int64         `json:"presentation_id"`
	ShowID         int64         `json:"show_id"`
	AnimeID        int64         `json:"anime_id"`
	AID            int           `json:"aid"`
	Kind           domain.EpKind `json:"kind"`
	Number         int           `json:"number"`
	Label          string        `json:"label"`
}

// ResolvePublishedEpisode translates what a media server knows about an
// episode of a show with a synthetic ID (the show's ID, the season number
// and the episode number in the published file name) to the AniDB episode,
// from the stored shows and seasons. Season 0 numbers are decoded with the
// scheme the planner numbers them with. It answers for the layout as it is
// stored; it does not say that a file of the episode is published.
//
// ErrNoPublishedShow: no show has the ID, the show has no such season, the
// number is not one Season 00 uses, or the season's anime has no AniDB ID.
func (a *App) ResolvePublishedEpisode(ctx context.Context, imdb string, season, episode int) (PublishedEpisode, error) {
	var out PublishedEpisode
	if !library.IsSyntheticIMDb(imdb) || season < 0 || episode < 1 {
		return out, ErrNoPublishedShow
	}
	q := a.Store.R()
	sh, err := q.GetPresentationShowBySyntheticIMDb(ctx, imdb)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNoPublishedShow
	}
	if err != nil {
		return out, err
	}
	kind, number := domain.KindRegular, episode
	if season == 0 {
		var ok bool
		if season, kind, number, ok = library.DecodeSeasonZero(episode); !ok {
			return out, ErrNoPublishedShow
		}
	}
	rows, err := q.ListSeasonsOfShow(ctx, sh.ID)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if int(r.Season) != season {
			continue
		}
		an, err := q.GetAnime(ctx, r.AnimeID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !an.AnidbAid.Valid) {
			return out, ErrNoPublishedShow
		}
		if err != nil {
			return out, err
		}
		ref := domain.EpisodeRef{AID: int(an.AnidbAid.Int64), Kind: kind, Number: number}
		return PublishedEpisode{PresentationID: sh.PresentationID, ShowID: sh.ID, AnimeID: r.AnimeID, AID: ref.AID, Kind: kind, Number: number, Label: ref.Label()}, nil
	}
	return out, ErrNoPublishedShow
}
