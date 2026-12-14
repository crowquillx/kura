package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
)

// Errors of the layout actions. The API maps them to 404, 409 and 422.
var (
	ErrNotFranchise   = errors.New("the presentation is not in mode franchise")
	ErrNoSuchShow     = errors.New("no such show in this presentation")
	ErrNoSuchSeason   = errors.New("the anime is not placed in this presentation")
	ErrSeasonTaken    = errors.New("the show already has a season with this number")
	ErrFolderTaken    = errors.New("another show of this presentation has this folder name")
	ErrInvalidLayout  = errors.New("invalid layout change")
	ErrUnknownMode    = errors.New("unknown presentation mode")
	ErrNothingToPlace = errors.New("the anime is not in the library")
)

// SeasonView is one season of a stored show.
type SeasonView struct {
	AnimeID int64 `json:"anime_id"`
	AID     int   `json:"aid"`
	Season  int   `json:"season"`
	// Title is the stored title the file names carry; CurrentTitle is what
	// the metadata gives now.
	Title        string `json:"title"`
	CurrentTitle string `json:"current_title"`
	SeasonTitle  string `json:"season_title"`
	// StartDate is the best known start date (library.ReleaseDate), the
	// date the order of release reads; StartDateSource says where it came
	// from.
	StartDate       string `json:"start_date"`
	StartDateSource string `json:"start_date_source"`
	Manual          bool   `json:"manual"`
	// Position is the anime's place in the order of first airing.
	Position int `json:"chronological_position"`
	// FranchiseShowID is the stored show that holds the first-released
	// anime of this anime's franchise, when that is another show: the
	// anime was given a show of its own before its relations were known,
	// and a stored show is never moved by a plan. 0 when the anime is in
	// its franchise's show, has no franchise, or was placed by a person.
	// FranchiseShow is that show's folder.
	FranchiseShowID int64  `json:"franchise_show_id,omitempty"`
	FranchiseShow   string `json:"franchise_show,omitempty"`
}

// ShowView is one stored show of a franchise presentation.
type ShowView struct {
	ID            int64        `json:"id"`
	Folder        string       `json:"folder_name"`
	Title         string       `json:"title"`
	Year          int          `json:"year"`
	CurrentFolder string       `json:"current_folder_name"`
	OutOfOrder    bool         `json:"out_of_order"`
	Renamed       bool         `json:"title_changed"`
	Seasons       []SeasonView `json:"seasons"`
	// SeasonOrder is the show's order mode, release or manual;
	// AutomaticOrder is true when a plan keeps the show in the order of
	// release (mode release in a presentation that is not frozen).
	SeasonOrder    string `json:"season_order"`
	AutomaticOrder bool   `json:"automatic_order"`
	// ReorderedAt is when a plan last renumbered the show into the order
	// of release; "" when none did.
	ReorderedAt string `json:"reordered_at"`
	// ShowIDMode is the show's own show ID mode, "" when it follows the
	// presentation; EffectiveShowIDMode is the mode that applies.
	ShowIDMode          string `json:"show_id_mode"`
	EffectiveShowIDMode string `json:"effective_show_id_mode"`
	// SyntheticIMDb is the show's stored synthetic IMDb ID, "" until one
	// was assigned. It is kept when the mode changes.
	SyntheticIMDb string `json:"synthetic_imdb_id"`
	// TMDBID is what mode tmdb writes: the TMDB series of the show's first
	// member. It is "" when mode tmdb cannot be used for the show, and
	// TMDBProblem says why.
	TMDBID      string `json:"tmdb_id"`
	TMDBProblem string `json:"tmdb_problem"`
	// TMDBLayoutProblem says why a media server that numbers the show by
	// TMDB, as it does in mode tmdb, would put some of its files on the
	// wrong episodes (library.TMDBLayoutProblem); "" when the show's
	// seasons are TMDB's, and when TMDBProblem is set.
	TMDBLayoutProblem string `json:"tmdb_layout_problem"`
	// NFOID is the provider ID the show's tvshow.nfo carries under the
	// effective mode, nil when it carries none; ShowIDError says why a
	// mode other than none gives none.
	NFOID       *NFOID `json:"nfo_id"`
	ShowIDError string `json:"show_id_error"`
}

// NFOID is one provider ID of a tvshow.nfo.
type NFOID struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// layoutState is the stored layout of one presentation with the anime it
// refers to.
type layoutState struct {
	shows   []db.PresentationShow
	seasons []db.PresentationSeason
	anime   map[int64]*library.Anime
	// showIDMode is the presentation's show ID mode.
	showIDMode string
	// seasonOrder is the presentation's season order mode.
	seasonOrder string
	// homes caches franchiseHomes.
	homes map[int]db.PresentationShow
}

func (a *App) loadLayout(ctx context.Context, pres db.Presentation) (*layoutState, error) {
	if pres.Mode != library.ModeFranchise {
		return nil, ErrNotFranchise
	}
	in, err := a.libraryInputsFor(ctx, pres, false)
	if err != nil {
		return nil, err
	}
	st := &layoutState{anime: map[int64]*library.Anime{}, showIDMode: pres.ShowIDMode, seasonOrder: pres.SeasonOrder}
	for i := range in.Anime {
		st.anime[in.Anime[i].ID] = &in.Anime[i]
	}
	q := a.Store.Q()
	if st.shows, err = q.ListPresentationShows(ctx, pres.ID); err != nil {
		return nil, err
	}
	if st.seasons, err = q.ListPresentationSeasons(ctx, pres.ID); err != nil {
		return nil, err
	}
	return st, nil
}

// members returns the anime of a show that still exist, and their rows.
func (st *layoutState) members(showID int64) ([]*library.Anime, []db.PresentationSeason) {
	var anime []*library.Anime
	var rows []db.PresentationSeason
	for _, s := range st.seasons {
		if s.ShowID != showID {
			continue
		}
		rows = append(rows, s)
		if an := st.anime[s.AnimeID]; an != nil {
			anime = append(anime, an)
		}
	}
	return anime, rows
}

// bySeason returns the anime of a show that still exist, by season number.
func (st *layoutState) bySeason(showID int64) []*library.Anime {
	out, _ := st.bySeasonNumbered(showID)
	return out
}

// bySeasonNumbered is bySeason with each member's stored season number.
func (st *layoutState) bySeasonNumbered(showID int64) ([]*library.Anime, []int) {
	_, rows := st.members(showID)
	rows = append([]db.PresentationSeason(nil), rows...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Season < rows[j].Season })
	var out []*library.Anime
	var seasons []int
	for _, r := range rows {
		if an := st.anime[r.AnimeID]; an != nil {
			out = append(out, an)
			seasons = append(seasons, int(r.Season))
		}
	}
	return out, seasons
}

// franchiseHomes returns, by franchise group, the stored show that holds
// the group's first-released anime.
func (st *layoutState) franchiseHomes() map[int]db.PresentationShow {
	if st.homes != nil {
		return st.homes
	}
	shows := map[int64]db.PresentationShow{}
	for _, sh := range st.shows {
		shows[sh.ID] = sh
	}
	first := map[int]*library.Anime{}
	st.homes = map[int]db.PresentationShow{}
	for _, r := range st.seasons {
		an := st.anime[r.AnimeID]
		if an == nil || an.Group == 0 {
			continue
		}
		if f := first[an.Group]; f == nil || library.Before(an, f) {
			first[an.Group] = an
			st.homes[an.Group] = shows[r.ShowID]
		}
	}
	return st.homes
}

func (st *layoutState) view(sh db.PresentationShow) ShowView {
	v := ShowView{ID: sh.ID, Folder: sh.FolderName, Title: sh.Title, Year: int(sh.Year), Seasons: []SeasonView{},
		SeasonOrder: sh.SeasonOrder, ReorderedAt: sh.ReorderedAt}
	if v.SeasonOrder == "" {
		v.SeasonOrder = library.SeasonOrderRelease
	}
	v.AutomaticOrder = v.SeasonOrder == library.SeasonOrderRelease && st.seasonOrder != library.SeasonOrderFrozen
	anime, rows := st.members(sh.ID)
	v.ShowIDMode, v.EffectiveShowIDMode, v.SyntheticIMDb = sh.ShowIDMode, sh.ShowIDMode, sh.SyntheticImdb
	if v.EffectiveShowIDMode == "" {
		v.EffectiveShowIDMode = st.showIDMode
	}
	if v.EffectiveShowIDMode == "" {
		v.EffectiveShowIDMode = library.ShowIDNone
	}
	// The members by season number: the first is the one mode tmdb reads.
	members, seasons := st.bySeasonNumbered(sh.ID)
	v.TMDBID, v.TMDBProblem = library.TMDBShowID(members)
	if v.TMDBProblem == "" {
		v.TMDBLayoutProblem = library.TMDBLayoutProblem(members, seasons)
	}
	switch v.EffectiveShowIDMode {
	case library.ShowIDSyntheticIMDb:
		if sh.SyntheticImdb != "" {
			v.NFOID = &NFOID{Type: "imdb", Value: sh.SyntheticImdb}
		} else {
			v.ShowIDError = "no synthetic ID is stored for the show yet; it is assigned at the next publish"
		}
	case library.ShowIDTMDB:
		if v.TMDBID != "" {
			v.NFOID = &NFOID{Type: "tmdb", Value: v.TMDBID}
		}
		v.ShowIDError = v.TMDBProblem
	}
	title, year := library.ShowNaming(anime)
	v.CurrentFolder = sh.FolderName
	if len(anime) > 0 && (title != sh.Title || year != int(sh.Year)) {
		v.CurrentFolder, v.Renamed = library.RootSegment(title, year), true
	}
	pos := library.Renumber(anime)
	for _, r := range rows {
		sv := SeasonView{AnimeID: r.AnimeID, Season: int(r.Season), Title: r.Title, CurrentTitle: r.Title, Manual: r.Manual != 0, Position: pos[r.AnimeID]}
		if an := st.anime[r.AnimeID]; an != nil {
			if home, ok := st.franchiseHomes()[an.Group]; ok && an.Group != 0 && !sv.Manual && home.ID != 0 && home.ID != sh.ID {
				sv.FranchiseShowID, sv.FranchiseShow = home.ID, home.FolderName
			}
			sv.AID, sv.SeasonTitle, sv.CurrentTitle = an.AID, library.MemberTitle(an), library.FileTitle(library.MemberTitle(an))
			sv.StartDate, sv.StartDateSource = library.ReleaseDate(an)
			if sv.CurrentTitle != sv.Title {
				v.Renamed = true
			}
		}
		v.Seasons = append(v.Seasons, sv)
	}
	// Out of order: a later season that aired before an earlier one.
	byPos := append([]SeasonView(nil), v.Seasons...)
	sort.Slice(byPos, func(i, j int) bool { return byPos[i].Position < byPos[j].Position })
	last := 0
	for _, s := range byPos {
		if s.Position == 0 {
			continue
		}
		if s.Season < last {
			v.OutOfOrder = true
		}
		last = s.Season
	}
	return v
}

// PresentationShows lists the stored shows of a franchise presentation.
func (a *App) PresentationShows(ctx context.Context, pres db.Presentation) ([]ShowView, error) {
	st, err := a.loadLayout(ctx, pres)
	if err != nil {
		return nil, err
	}
	out := []ShowView{}
	for _, sh := range st.shows {
		out = append(out, st.view(sh))
	}
	return out, nil
}

func (st *layoutState) show(id int64) (db.PresentationShow, bool) {
	for _, sh := range st.shows {
		if sh.ID == id {
			return sh, true
		}
	}
	return db.PresentationShow{}, false
}

// uniqueFolder returns folder, or folder with the AniDB ID of the show's
// first member when another show of the presentation has that name.
func (st *layoutState) folderTaken(folder string, except int64) bool {
	for _, sh := range st.shows {
		if sh.ID != except && sh.FolderName == folder {
			return true
		}
	}
	return false
}

// RenumberShow gives the seasons of one show the numbers 1 to n in the
// order of release and returns the show to season order release, so that
// later plans keep it there (ADR 0026). It changes the stored layout only;
// the next publish moves the links. It is the explicit action behind
// out_of_order_seasons in a presentation whose season order is frozen, and
// "back to release order" for a show in manual order.
func (a *App) RenumberShow(ctx context.Context, pres db.Presentation, showID int64) (ShowView, error) {
	ed, err := a.renumberEdit(ctx, pres, showID)
	if err != nil {
		return ShowView{}, err
	}
	return a.applyLayoutEdit(ctx, pres, ed)
}

func (a *App) renumberEdit(ctx context.Context, pres db.Presentation, showID int64) (*layoutEdit, error) {
	st, err := a.loadLayout(ctx, pres)
	if err != nil {
		return nil, err
	}
	sh, ok := st.show(showID)
	if !ok {
		return nil, ErrNoSuchShow
	}
	anime, rows := st.members(showID)
	numbers := library.Renumber(anime)
	// A row whose anime no longer exists keeps a number after the others.
	next := len(numbers)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Season < rows[j].Season })
	now := a.Store.Now()
	for i := range rows {
		n, ok := numbers[rows[i].AnimeID]
		if !ok {
			next++
			n = next
		}
		rows[i].Season, rows[i].UpdatedAt = int64(n), now
	}
	after := st.clone()
	after.seasons = after.seasons[:0]
	for _, s := range st.seasons {
		if s.ShowID != showID {
			after.seasons = append(after.seasons, s)
		}
	}
	after.seasons = append(after.seasons, rows...)
	for i := range after.shows {
		if after.shows[i].ID == showID {
			after.shows[i].SeasonOrder = library.SeasonOrderRelease
		}
	}
	return &layoutEdit{before: st, after: after, showID: showID, apply: func(q *db.Queries) (int64, error) {
		if err := q.DeletePresentationSeasonsOfShow(ctx, showID); err != nil {
			return 0, err
		}
		for _, r := range rows {
			if err := q.InsertPresentationSeason(ctx, db.InsertPresentationSeasonParams(r)); err != nil {
				return 0, err
			}
		}
		if sh.SeasonOrder != library.SeasonOrderRelease {
			if err := q.SetShowSeasonOrder(ctx, db.SetShowSeasonOrderParams{SeasonOrder: library.SeasonOrderRelease, UpdatedAt: now, ID: showID}); err != nil {
				return 0, err
			}
		}
		return showID, a.Store.Emit(ctx, q, "presentation.show_renumbered", map[string]any{"presentation": pres.Name, "show_id": showID, "show": sh.FolderName,
			"season_order": library.SeasonOrderRelease})
	}}, nil
}

// previewShowID stands for a show a previewed placement would create.
const previewShowID = int64(-1)

// layoutEdit is one layout action, worked out and not yet stored: the
// layout before and after it, the show it concerns, and the writes that
// store it. A preview reads after; an apply runs apply in a transaction.
type layoutEdit struct {
	before, after *layoutState
	showID        int64
	apply         func(q *db.Queries) (int64, error)
}

func (st *layoutState) clone() *layoutState {
	return &layoutState{shows: append([]db.PresentationShow(nil), st.shows...), seasons: append([]db.PresentationSeason(nil), st.seasons...), anime: st.anime,
		showIDMode: st.showIDMode, seasonOrder: st.seasonOrder}
}

func (st *layoutState) layout() library.Layout {
	var l library.Layout
	for _, s := range st.shows {
		l.Shows = append(l.Shows, library.StoredShow{ID: s.ID, Folder: s.FolderName, Title: s.Title, Year: int(s.Year), IDMode: s.ShowIDMode, SyntheticIMDb: s.SyntheticImdb,
			SeasonOrder: s.SeasonOrder})
	}
	for _, s := range st.seasons {
		l.Seasons = append(l.Seasons, library.StoredSeason{AnimeID: s.AnimeID, ShowID: s.ShowID, Season: int(s.Season), Title: s.Title})
	}
	return l
}

func (a *App) applyLayoutEdit(ctx context.Context, pres db.Presentation, ed *layoutEdit) (ShowView, error) {
	var showID int64
	err := a.Store.Tx(ctx, func(q *db.Queries) (err error) {
		showID, err = ed.apply(q)
		return err
	})
	if err != nil {
		return ShowView{}, err
	}
	return a.showView(ctx, pres, showID)
}

// LayoutMove is one link or file a previewed layout action would move.
type LayoutMove struct {
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

// LayoutPreview is what a layout action would store and what the publish
// after it would do. Nothing was changed, in the database or on disk.
type LayoutPreview struct {
	DryRun bool `json:"dry_run"`
	// Before is the show as stored now; nil when the action creates it.
	Before *ShowView `json:"before"`
	// Show is the show as the action would store it. A show the action
	// would create has the ID -1.
	Show ShowView `json:"show"`
	// RemovedShows are the folders of shows the action leaves empty.
	RemovedShows []string `json:"removed_shows"`
	// Plan summarises the publish that would follow.
	Plan LayoutPlanSummary `json:"plan"`
}

// LayoutPlanSummary counts the operations of the publish a layout action
// leads to, and lists the first moves.
type LayoutPlanSummary struct {
	// Available is false when the plan could not be computed (no storage
	// root yet, a mount that cannot be read); Reason says why.
	Available bool           `json:"available"`
	Reason    string         `json:"reason,omitempty"`
	OpCounts  map[string]int `json:"op_counts"`
	OpsTotal  int            `json:"ops_total"`
	Removals  int            `json:"removals"`
	Moves     []LayoutMove   `json:"moves"`
	// MovesTotal counts every move; Moves holds at most 50.
	MovesTotal int `json:"moves_total"`
}

func (a *App) previewLayoutEdit(ctx context.Context, pres db.Presentation, ed *layoutEdit) (LayoutPreview, error) {
	out := LayoutPreview{DryRun: true, RemovedShows: []string{}, Plan: LayoutPlanSummary{OpCounts: map[string]int{}, Moves: []LayoutMove{}}}
	if sh, ok := ed.before.show(ed.showID); ok {
		v := ed.before.view(sh)
		out.Before = &v
	}
	sh, ok := ed.after.show(ed.showID)
	if !ok {
		return out, ErrNoSuchShow
	}
	out.Show = ed.after.view(sh)
	for _, old := range ed.before.shows {
		if _, ok := ed.after.show(old.ID); !ok {
			out.RemovedShows = append(out.RemovedShows, old.FolderName)
		}
	}
	layout := ed.after.layout()
	plan, err := a.Publish(ctx, pres, PublishOptions{DryRun: true, Layout: &layout})
	if err != nil {
		out.Plan.Reason = err.Error()
		return out, nil
	}
	out.Plan.Available = true
	out.Plan.OpCounts, out.Plan.OpsTotal, out.Plan.Removals = plan.OpCounts, len(plan.Plan.Ops), plan.Plan.Removals()
	for _, op := range plan.Plan.Ops {
		if op.OldRelPath == "" || op.OldRelPath == op.RelPath {
			continue
		}
		out.Plan.MovesTotal++
		if len(out.Plan.Moves) < 50 {
			out.Plan.Moves = append(out.Plan.Moves, LayoutMove{Kind: string(op.Kind), From: op.OldRelPath, To: op.RelPath})
		}
	}
	return out, nil
}

// PreviewRenumberShow, PreviewRenameShow and PreviewPlaceSeason work out
// what the action of the same name would store and what the next publish
// would then do. They write nothing and emit no event.
func (a *App) PreviewRenumberShow(ctx context.Context, pres db.Presentation, showID int64) (LayoutPreview, error) {
	ed, err := a.renumberEdit(ctx, pres, showID)
	if err != nil {
		return LayoutPreview{}, err
	}
	return a.previewLayoutEdit(ctx, pres, ed)
}

func (a *App) PreviewRenameShow(ctx context.Context, pres db.Presentation, showID int64, in RenameInput) (LayoutPreview, error) {
	ed, err := a.renameEdit(ctx, pres, showID, in)
	if err != nil {
		return LayoutPreview{}, err
	}
	return a.previewLayoutEdit(ctx, pres, ed)
}

func (a *App) PreviewPlaceSeason(ctx context.Context, pres db.Presentation, animeID int64, in PlaceInput) (LayoutPreview, error) {
	ed, err := a.placeEdit(ctx, pres, animeID, in)
	if err != nil {
		return LayoutPreview{}, err
	}
	return a.previewLayoutEdit(ctx, pres, ed)
}

func (a *App) showView(ctx context.Context, pres db.Presentation, showID int64) (ShowView, error) {
	st, err := a.loadLayout(ctx, pres)
	if err != nil {
		return ShowView{}, err
	}
	sh, ok := st.show(showID)
	if !ok {
		return ShowView{}, ErrNoSuchShow
	}
	return st.view(sh), nil
}

// RenameInput says what RenameShow sets. With nothing set, the show's
// title, year and folder and the titles of its seasons are derived again
// from the metadata as it is now.
type RenameInput struct {
	Title *string `json:"title"`
	Year  *int    `json:"year"`
	// SeasonTitles sets the file-name title of single seasons, by anime
	// row ID.
	SeasonTitles map[int64]string `json:"season_titles"`
}

// RenameShow changes the stored names of one show. It changes the stored
// layout only; the next publish moves the links to the new names.
func (a *App) RenameShow(ctx context.Context, pres db.Presentation, showID int64, in RenameInput) (ShowView, error) {
	ed, err := a.renameEdit(ctx, pres, showID, in)
	if err != nil {
		return ShowView{}, err
	}
	return a.applyLayoutEdit(ctx, pres, ed)
}

func (a *App) renameEdit(ctx context.Context, pres db.Presentation, showID int64, in RenameInput) (*layoutEdit, error) {
	st, err := a.loadLayout(ctx, pres)
	if err != nil {
		return nil, err
	}
	sh, ok := st.show(showID)
	if !ok {
		return nil, ErrNoSuchShow
	}
	anime, rows := st.members(showID)
	derive := in.Title == nil && in.Year == nil && len(in.SeasonTitles) == 0
	title, year := sh.Title, int(sh.Year)
	if derive && len(anime) > 0 {
		title, year = library.ShowNaming(anime)
	}
	if in.Title != nil {
		if title = strings.TrimSpace(*in.Title); title == "" || len(title) > 200 {
			return nil, fmt.Errorf("%w: the title must have 1 to 200 characters", ErrInvalidLayout)
		}
	}
	if in.Year != nil {
		if year = *in.Year; year != 0 && (year < 1900 || year > 2200) {
			return nil, fmt.Errorf("%w: the year must be 0 or between 1900 and 2200", ErrInvalidLayout)
		}
	}
	folder := library.RootSegment(title, year)
	if st.folderTaken(folder, showID) {
		return nil, ErrFolderTaken
	}
	titles := map[int64]string{}
	for _, r := range rows {
		if derive {
			if an := st.anime[r.AnimeID]; an != nil {
				titles[r.AnimeID] = library.FileTitle(library.MemberTitle(an))
			}
		}
	}
	for id, t := range in.SeasonTitles {
		found := false
		for _, r := range rows {
			found = found || r.AnimeID == id
		}
		if !found {
			return nil, ErrNoSuchSeason
		}
		if strings.TrimSpace(t) == "" || len(t) > 200 {
			return nil, fmt.Errorf("%w: a season title must have 1 to 200 characters", ErrInvalidLayout)
		}
		titles[id] = library.FileTitle(t)
	}
	now := a.Store.Now()
	after := st.clone()
	for i := range after.shows {
		if after.shows[i].ID == showID {
			after.shows[i].FolderName, after.shows[i].Title, after.shows[i].Year, after.shows[i].UpdatedAt = folder, title, int64(year), now
		}
	}
	for i := range after.seasons {
		if t, ok := titles[after.seasons[i].AnimeID]; ok && after.seasons[i].ShowID == showID {
			after.seasons[i].Title, after.seasons[i].UpdatedAt = t, now
		}
	}
	return &layoutEdit{before: st, after: after, showID: showID, apply: func(q *db.Queries) (int64, error) {
		if err := q.UpdatePresentationShow(ctx, db.UpdatePresentationShowParams{FolderName: folder, Title: title, Year: int64(year), UpdatedAt: now, ID: showID}); err != nil {
			return 0, err
		}
		for id, t := range titles {
			if err := q.SetPresentationSeasonTitle(ctx, db.SetPresentationSeasonTitleParams{Title: t, UpdatedAt: now, PresentationID: pres.ID, AnimeID: id}); err != nil {
				return 0, err
			}
		}
		return showID, a.Store.Emit(ctx, q, "presentation.show_renamed", map[string]any{"presentation": pres.Name, "show_id": showID, "from": sh.FolderName, "to": folder})
	}}, nil
}

// PlaceInput is a manual placement of one anime: into another show, into a
// show of its own, under another season number, or under another title.
type PlaceInput struct {
	// ShowID moves the anime into this show.
	ShowID *int64 `json:"show_id"`
	// OwnShow moves the anime into a new show named after it.
	OwnShow bool `json:"own_show"`
	// Season sets the season number; without it a moved anime gets the
	// next free number of its new show.
	Season *int `json:"season"`
	// Title sets the title the anime's file names carry.
	Title *string `json:"title"`
}

// PlaceSeason applies a manual placement. It changes the stored layout
// only; the next publish moves the links. A show left without seasons is
// deleted.
func (a *App) PlaceSeason(ctx context.Context, pres db.Presentation, animeID int64, in PlaceInput) (ShowView, error) {
	ed, err := a.placeEdit(ctx, pres, animeID, in)
	if err != nil {
		return ShowView{}, err
	}
	return a.applyLayoutEdit(ctx, pres, ed)
}

func (a *App) placeEdit(ctx context.Context, pres db.Presentation, animeID int64, in PlaceInput) (*layoutEdit, error) {
	st, err := a.loadLayout(ctx, pres)
	if err != nil {
		return nil, err
	}
	an := st.anime[animeID]
	if an == nil {
		return nil, ErrNothingToPlace
	}
	if in.ShowID != nil && in.OwnShow {
		return nil, fmt.Errorf("%w: show_id and own_show exclude each other", ErrInvalidLayout)
	}
	var cur *db.PresentationSeason
	for i := range st.seasons {
		if st.seasons[i].AnimeID == animeID {
			cur = &st.seasons[i]
		}
	}
	if cur == nil && in.ShowID == nil && !in.OwnShow {
		return nil, ErrNoSuchSeason
	}
	now := a.Store.Now()
	row := db.PresentationSeason{PresentationID: pres.ID, AnimeID: animeID, Title: library.FileTitle(library.MemberTitle(an)), CreatedAt: now}
	if cur != nil {
		row = *cur
	}
	row.Manual, row.UpdatedAt = 1, now
	if in.Title != nil {
		if strings.TrimSpace(*in.Title) == "" || len(*in.Title) > 200 {
			return nil, fmt.Errorf("%w: the title must have 1 to 200 characters", ErrInvalidLayout)
		}
		row.Title = library.FileTitle(*in.Title)
	}
	moved := false
	var newShow *db.InsertPresentationShowParams
	switch {
	case in.OwnShow:
		title, year := library.ShowNaming([]*library.Anime{an})
		folder := library.RootSegment(title, year)
		if st.folderTaken(folder, 0) {
			folder = fmt.Sprintf("%s [anidb-%d]", folder, an.AID)
			if st.folderTaken(folder, 0) {
				return nil, ErrFolderTaken
			}
		}
		newShow = &db.InsertPresentationShowParams{PresentationID: pres.ID, FolderName: folder, Title: title, Year: int64(year), CreatedAt: now, UpdatedAt: now}
		row.Season, moved = 1, true
	case in.ShowID != nil && (cur == nil || *in.ShowID != cur.ShowID):
		if _, ok := st.show(*in.ShowID); !ok {
			return nil, ErrNoSuchShow
		}
		row.ShowID, moved = *in.ShowID, true
		row.Season = 0
		for _, s := range st.seasons {
			if s.ShowID == row.ShowID && s.Season >= row.Season {
				row.Season = s.Season
			}
		}
		row.Season++
	}
	if in.Season != nil {
		if *in.Season < 1 || *in.Season > 100 {
			return nil, fmt.Errorf("%w: the season must be between 1 and 100", ErrInvalidLayout)
		}
		row.Season = int64(*in.Season)
	}
	if newShow == nil {
		for _, s := range st.seasons {
			if s.ShowID == row.ShowID && s.Season == row.Season && s.AnimeID != animeID {
				return nil, ErrSeasonTaken
			}
		}
	}
	// The state after the edit, for a preview: a new show has the
	// provisional ID previewShowID until it is stored.
	after := st.clone()
	target := row
	if newShow != nil {
		target.ShowID = previewShowID
		after.shows = append(after.shows, db.PresentationShow{ID: previewShowID, PresentationID: pres.ID, FolderName: newShow.FolderName, Title: newShow.Title, Year: newShow.Year, CreatedAt: now, UpdatedAt: now})
	}
	kept := after.seasons[:0]
	for _, s := range after.seasons {
		if s.AnimeID != animeID {
			kept = append(kept, s)
		}
	}
	after.seasons = append(kept, target)
	// A season number a person gives is an order they chose: the show
	// leaves the order of release, or the next plan would undo it.
	manual := in.Season != nil && newShow == nil
	if manual {
		for i := range after.shows {
			if after.shows[i].ID == target.ShowID {
				after.shows[i].SeasonOrder = library.SeasonOrderManual
			}
		}
	}
	if moved {
		shows := after.shows[:0]
		for _, sh := range after.shows {
			if _, rows := after.members(sh.ID); len(rows) > 0 {
				shows = append(shows, sh)
			}
		}
		after.shows = shows
	}
	return &layoutEdit{before: st, after: after, showID: target.ShowID, apply: func(q *db.Queries) (int64, error) {
		if newShow != nil {
			id, err := q.InsertPresentationShow(ctx, *newShow)
			if err != nil {
				return 0, err
			}
			row.ShowID = id
		}
		if err := q.DeletePresentationSeason(ctx, db.DeletePresentationSeasonParams{PresentationID: pres.ID, AnimeID: animeID}); err != nil {
			return 0, err
		}
		if err := q.InsertPresentationSeason(ctx, db.InsertPresentationSeasonParams(row)); err != nil {
			return 0, err
		}
		if manual {
			if err := q.SetShowSeasonOrder(ctx, db.SetShowSeasonOrderParams{SeasonOrder: library.SeasonOrderManual, UpdatedAt: now, ID: row.ShowID}); err != nil {
				return 0, err
			}
		}
		if moved {
			if err := q.DeleteEmptyPresentationShows(ctx, pres.ID); err != nil {
				return 0, err
			}
		}
		return row.ShowID, a.Store.Emit(ctx, q, "presentation.season_placed", map[string]any{"presentation": pres.Name, "anime_id": animeID, "show_id": row.ShowID, "season": row.Season})
	}}, nil
}

// ConvertPresentation changes the mode of a presentation and publishes it
// in the new mode. Every link keeps its key, so the publisher moves it (one
// rename each) instead of removing and creating it, and the mass-removal
// gate sees no removal; the sidecars and the folders of the old layout are
// removed when they are Kura's own and, for a folder, empty. With DryRun
// nothing changes, on disk or in the database. When the publish fails
// before it changed anything, the mode is set back.
func (a *App) ConvertPresentation(ctx context.Context, pres db.Presentation, mode string, opts PublishOptions) (PublishOutcome, error) {
	if !library.ValidMode(mode) {
		return PublishOutcome{}, ErrUnknownMode
	}
	old := pres.Mode
	pres.Mode = mode
	// A conversion is all or nothing: half a conversion is worse than none.
	opts.WholePlanGate = true
	if opts.DryRun || old == mode {
		out, err := a.Publish(ctx, pres, opts)
		out.FromMode = old
		return out, err
	}
	q := a.Store.Q()
	if err := q.SetPresentationMode(ctx, db.SetPresentationModeParams{Mode: mode, ID: pres.ID}); err != nil {
		return PublishOutcome{}, err
	}
	out, err := a.Publish(ctx, pres, opts)
	out.FromMode = old
	if err != nil && out.Result.Counts.Changed == 0 {
		if rerr := q.SetPresentationMode(ctx, db.SetPresentationModeParams{Mode: old, ID: pres.ID}); rerr != nil {
			return out, errors.Join(err, rerr)
		}
		out.Presentation.Mode = old
		return out, err
	}
	if eerr := a.Store.Emit(ctx, q, "presentation.converted", map[string]any{"presentation": pres.Name, "from": old, "to": mode}); eerr != nil && err == nil {
		err = eerr
	}
	return out, err
}

// presentationByName is a small helper for the command line.
func (a *App) PresentationByName(ctx context.Context, name string) (db.Presentation, error) {
	p, err := a.Store.Q().GetPresentationByName(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return p, fmt.Errorf("presentation %q does not exist", name)
	}
	return p, err
}

// ErrPresentationInUse reports a delete of a presentation that still owns
// published entries, without the request to unpublish them.
type ErrPresentationInUse struct{ Links, Files, Dirs int }

func (e *ErrPresentationInUse) Error() string {
	return fmt.Sprintf("the presentation owns %d links, %d sidecars and %d directories", e.Links, e.Files, e.Dirs)
}

func (a *App) publishedCounts(ctx context.Context, presID int64) (links, files, dirs int, err error) {
	err = a.Store.ReadDB().QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM published_links WHERE presentation_id = ?1),
		(SELECT COUNT(*) FROM published_files WHERE presentation_id = ?1), (SELECT COUNT(*) FROM published_dirs WHERE presentation_id = ?1)`, presID).Scan(&links, &files, &dirs)
	return links, files, dirs, err
}

// DeletePresentation removes a presentation. One that owns published
// entries is refused unless unpublish is set; then the links, sidecars and
// directories Kura created under its root are removed first, through the
// publisher and its journal, exactly as a publish with nothing left to
// publish would remove them. Nothing Kura did not create is touched, and
// nothing outside the presentation root. An entry the publisher holds back
// (drift, a target on a mount that is not healthy) stops the delete.
func (a *App) DeletePresentation(ctx context.Context, pres db.Presentation, unpublish bool) (publish.Counts, error) {
	var counts publish.Counts
	l := a.pubLock(pres.ID)
	l.Lock()
	defer l.Unlock()
	links, files, dirs, err := a.publishedCounts(ctx, pres.ID)
	if err != nil {
		return counts, err
	}
	if links+files+dirs > 0 {
		if !unpublish {
			return counts, &ErrPresentationInUse{Links: links, Files: files, Dirs: dirs}
		}
		pub, _, err := a.publisher(ctx, pres)
		if err != nil {
			return counts, err
		}
		journal := a.Store.Journal(ctx, pres.ID)
		if _, err := pub.Recover(ctx, journal); err != nil {
			return counts, fmt.Errorf("recover: %w", err)
		}
		owned, err := a.Store.Owned(ctx, pres.ID)
		if err != nil {
			return counts, err
		}
		plan, err := pub.Plan(ctx, publish.Desired{}, owned)
		if err != nil {
			return counts, err
		}
		res, err := pub.Apply(ctx, plan, journal, publish.Options{Force: true})
		counts = res.Counts
		if err != nil {
			return counts, err
		}
		if links, files, dirs, err = a.publishedCounts(ctx, pres.ID); err != nil {
			return counts, err
		}
		if links+files+dirs > 0 || res.Counts.Failed > 0 {
			return counts, fmt.Errorf("unpublish left %d links, %d sidecars and %d directories in place (%d operations failed, %d held, %d drifted); the presentation was not deleted",
				links, files, dirs, res.Counts.Failed, len(plan.Held), len(plan.Drifted))
		}
	}
	return counts, a.Store.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.DeletePublishJournalOf(ctx, pres.ID); err != nil {
			return err
		}
		if err := q.DeletePresentationSeasonsOf(ctx, pres.ID); err != nil {
			return err
		}
		if err := q.DeletePresentationShowsOf(ctx, pres.ID); err != nil {
			return err
		}
		if n, err := q.DeletePresentation(ctx, pres.ID); err != nil || n == 0 {
			if err == nil {
				err = sql.ErrNoRows
			}
			return err
		}
		return a.Store.Emit(ctx, q, "presentation.deleted", map[string]any{"presentation_id": pres.ID, "name": pres.Name, "unpublished": unpublish,
			"removed": counts.Done})
	})
}
