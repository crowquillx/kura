package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
)

const presentationUsage = "usage: kura presentation list | shows | convert | renumber | season-order | rename | place | show-id  (each with --presentation NAME)"

// cmdPresentation is "kura presentation …": the stored layout of a
// franchise presentation and the explicit actions that change it. Every
// action except convert changes the stored layout only; the next publish
// moves the links.
func (a *env) cmdPresentation(args []string) error {
	if len(args) == 0 {
		return errors.New(presentationUsage)
	}
	ctx := a.ctx
	fs := a.flags("presentation " + args[0])
	name := fs.String("presentation", "", "presentation name (required)")
	asJSON := fs.Bool("json", false, "print JSON")
	show := fs.Int64("show", 0, "show ID, from: kura presentation shows")
	mode := fs.String("mode", "", "convert: the new mode, franchise or anidb; show-id: none, synthetic_imdb or tmdb, and with --show also inherit; season-order: release or frozen, and with --show release")
	order := fs.String("order", "", "season-order with --show: every season's anime row ID, comma-separated, in the order wanted (a manual order)")
	dryRun := fs.Bool("dry-run", false, "convert: plan only; season-order: preview the moves; change nothing on disk or in the database")
	force := fs.Bool("force", false, "convert: apply even when the plan removes more than 20% of the published links")
	title := fs.String("title", "", "rename: the show title; place: the title in the anime's file names")
	year := fs.Int("year", -1, "rename: the show's year, 0 for none")
	aid := fs.Int("aid", 0, "place: AniDB ID of the anime")
	animeID := fs.Int64("anime", 0, "place: row ID of the anime, for one without an AniDB ID")
	own := fs.Bool("own-show", false, "place: make the anime a show of its own")
	season := fs.Int("season", 0, "place: the season number")
	var seasonTitles mapFlag
	fs.Var(&seasonTitles, "season-title", "rename: ANIME_ROW_ID=TITLE, the title in one season's file names (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] == "list" {
		rows, err := a.store.Q().ListPresentations(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			type item struct {
				ID          int64  `json:"id"`
				Name        string `json:"name"`
				RootPath    string `json:"root_path"`
				Mode        string `json:"mode"`
				ShowIDMode  string `json:"show_id_mode"`
				SeasonOrder string `json:"season_order"`
			}
			out := []item{}
			for _, p := range rows {
				out = append(out, item{p.ID, p.Name, p.RootPath, p.Mode, p.ShowIDMode, p.SeasonOrder})
			}
			return a.printJSON(out)
		}
		w := a.table()
		fmt.Fprintln(w, "ID\tNAME\tMODE\tSHOW IDS\tSEASON ORDER\tROOT")
		for _, p := range rows {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", p.ID, p.Name, p.Mode, p.ShowIDMode, p.SeasonOrder, p.RootPath)
		}
		return w.Flush()
	}
	if *name == "" {
		return errors.New("presentation " + args[0] + " needs --presentation NAME")
	}
	pres, err := a.app.PresentationByName(ctx, *name)
	if err != nil {
		return err
	}
	printShow := func(sh app.ShowView) error {
		if *asJSON {
			return a.printJSON(sh)
		}
		a.printShows([]app.ShowView{sh})
		fmt.Fprintf(a.out, "stored; publish to move the links: kura publish --presentation %s --dry-run\n", pres.Name)
		return nil
	}
	switch args[0] {
	case "shows":
		shows, err := a.app.PresentationShows(ctx, pres)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(shows)
		}
		a.printShows(shows)
		return nil
	case "convert":
		if !library.ValidMode(*mode) {
			return errors.New("presentation convert needs --mode franchise or --mode anidb")
		}
		// Names are frozen at the first publish in the new mode. Say so
		// when they would be taken from the datasets for want of metadata.
		if *mode == library.ModeFranchise && pres.Mode != *mode && !*asJSON {
			if al, az := a.app.MetadataSources(ctx); al || az {
				if due, err := a.app.DueMetadata(ctx); err == nil && len(due) > 0 {
					fmt.Fprintf(a.out, "note: %d library anime have no fresh metadata; show and season names would come from what is stored now. Run first: kura metadata refresh\n", len(due))
				}
			}
		}
		res, err := a.app.ConvertPresentation(ctx, pres, *mode, app.PublishOptions{DryRun: *dryRun, Force: *force})
		if err != nil {
			return err
		}
		pres.Mode = *mode
		return a.printPublish("convert", pres, res, *dryRun, *asJSON, a.notifyMediaServer(pres, res, *dryRun))
	case "show-id":
		// Which provider ID the tvshow.nfo files carry: for the whole
		// presentation, or with --show for one show. Only the stored
		// option changes here; the next publish rewrites the files.
		if *mode == "" {
			return errors.New("presentation show-id needs --mode none, synthetic_imdb or tmdb (with --show also inherit)")
		}
		if *show != 0 {
			sh, err := a.app.SetShowIDModeOfShow(ctx, pres, *show, *mode)
			if err != nil {
				return err
			}
			if *asJSON {
				return a.printJSON(sh)
			}
			a.printShows([]app.ShowView{sh})
			fmt.Fprintf(a.out, "stored; publish to rewrite the show's tvshow.nfo: kura publish --presentation %s --dry-run\n", pres.Name)
			return nil
		}
		if *mode == app.ShowIDInherit {
			return errors.New("inherit is a mode of one show; give --show ID")
		}
		pres, err = a.app.SetShowIDMode(ctx, pres, *mode)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(map[string]any{"presentation": pres.Name, "show_id_mode": pres.ShowIDMode})
		}
		fmt.Fprintf(a.out, "presentation %s: show ID mode %s\n", pres.Name, pres.ShowIDMode)
		switch pres.ShowIDMode {
		case library.ShowIDSyntheticIMDb:
			fmt.Fprintln(a.out, "each show carries an IMDb-shaped ID no real title has; the media server will ask ID-keyed integrations about it, and stock ones will find nothing")
		case library.ShowIDTMDB:
			fmt.Fprintln(a.out, "each show carries the TMDB series of its first member; the media server may merge it with the same TMDB show in any other library")
		}
		fmt.Fprintf(a.out, "stored; publish to rewrite the tvshow.nfo files: kura publish --presentation %s --dry-run\n", pres.Name)
		return nil
	case "renumber":
		if *show == 0 {
			return errors.New("presentation renumber needs --show ID")
		}
		sh, err := a.app.RenumberShow(ctx, pres, *show)
		if err != nil {
			return err
		}
		return printShow(sh)
	case "season-order":
		// The order of a franchise show's seasons (ADR 0026): for the
		// whole presentation release or frozen; for one show a manual
		// order (--order) or back to release order (--mode release).
		if *show == 0 {
			if *order != "" {
				return errors.New("--order is the order of one show; give --show ID")
			}
			p, err := a.app.SetSeasonOrder(ctx, pres, *mode)
			if err != nil {
				return fmt.Errorf("presentation season-order needs --mode release or --mode frozen (or --show ID): %w", err)
			}
			if *asJSON {
				return a.printJSON(map[string]any{"presentation": p.Name, "season_order": p.SeasonOrder})
			}
			fmt.Fprintf(a.out, "presentation %s: season order %s\n", p.Name, p.SeasonOrder)
			if p.SeasonOrder == library.SeasonOrderRelease {
				fmt.Fprintf(a.out, "the next publish renumbers every show out of release order that is not in manual order: kura publish --presentation %s --dry-run\n", p.Name)
			}
			return nil
		}
		var in app.SeasonOrderInput
		switch {
		case *order != "" && *mode == "":
			for _, part := range strings.Split(*order, ",") {
				id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
				if err != nil {
					return fmt.Errorf("--order %q: anime row IDs separated by commas", *order)
				}
				in.AnimeIDs = append(in.AnimeIDs, id)
			}
		case *order == "" && *mode == library.SeasonOrderRelease:
			in.Release = true
		default:
			return errors.New("presentation season-order --show ID needs --order ROW_ID,ROW_ID,… or --mode release")
		}
		if *dryRun {
			prev, err := a.app.PreviewShowSeasonOrder(ctx, pres, *show, in)
			if err != nil {
				return err
			}
			if *asJSON {
				return a.printJSON(prev)
			}
			a.printShows([]app.ShowView{prev.Show})
			for _, m := range prev.Plan.Moves {
				fmt.Fprintf(a.out, "  move %s\n    -> %s\n", m.From, m.To)
			}
			if !prev.Plan.Available {
				fmt.Fprintf(a.out, "the publish that follows could not be planned: %s\n", prev.Plan.Reason)
			} else if prev.Plan.MovesTotal > len(prev.Plan.Moves) {
				fmt.Fprintf(a.out, "  … %d moves in all\n", prev.Plan.MovesTotal)
			}
			fmt.Fprintln(a.out, "dry run: nothing was stored")
			return nil
		}
		sh, err := a.app.SetShowSeasonOrder(ctx, pres, *show, in)
		if err != nil {
			return err
		}
		return printShow(sh)
	case "rename":
		if *show == 0 {
			return errors.New("presentation rename needs --show ID")
		}
		var in app.RenameInput
		if *title != "" {
			in.Title = title
		}
		if *year >= 0 {
			in.Year = year
		}
		for _, m := range seasonTitles {
			k, v := m.From, m.To
			id, err := strconv.ParseInt(k, 10, 64)
			if err != nil {
				return fmt.Errorf("--season-title %s: the part before = is an anime row ID", k)
			}
			if in.SeasonTitles == nil {
				in.SeasonTitles = map[int64]string{}
			}
			in.SeasonTitles[id] = v
		}
		sh, err := a.app.RenameShow(ctx, pres, *show, in)
		if err != nil {
			return err
		}
		return printShow(sh)
	case "place":
		id := *animeID
		if *aid > 0 {
			row, err := a.store.Q().GetAnimeByAID(ctx, sql.NullInt64{Int64: int64(*aid), Valid: true})
			if err != nil {
				return fmt.Errorf("aid %d: %w", *aid, err)
			}
			id = row.ID
		}
		if id == 0 {
			return errors.New("presentation place needs --aid N or --anime ROW_ID")
		}
		in := app.PlaceInput{OwnShow: *own}
		if *show != 0 {
			in.ShowID = show
		}
		if *season != 0 {
			in.Season = season
		}
		if *title != "" {
			in.Title = title
		}
		sh, err := a.app.PlaceSeason(ctx, pres, id, in)
		if err != nil {
			return err
		}
		return printShow(sh)
	}
	return errors.New(presentationUsage)
}

func (a *env) printShows(shows []app.ShowView) {
	for _, sh := range shows {
		flags := ""
		switch {
		case sh.SeasonOrder == library.SeasonOrderManual:
			flags += "  [manual season order]"
		case sh.OutOfOrder && sh.AutomaticOrder:
			flags += "  [seasons out of order; the next publish renumbers them]"
		case sh.OutOfOrder:
			flags += "  [seasons out of order]"
		}
		if sh.ReorderedAt != "" {
			flags += "  [renumbered into release order " + sh.ReorderedAt + "]"
		}
		if sh.Renamed {
			flags += fmt.Sprintf("  [metadata now gives %q or other season titles]", sh.CurrentFolder)
		}
		switch {
		case sh.NFOID != nil:
			flags += fmt.Sprintf("  [%s %s]", sh.NFOID.Type, sh.NFOID.Value)
		case sh.ShowIDError != "":
			flags += fmt.Sprintf("  [show ID mode %s: %s]", sh.EffectiveShowIDMode, sh.ShowIDError)
		}
		if sh.ShowIDMode != "" {
			flags += "  [show ID mode set on the show]"
		}
		fmt.Fprintf(a.out, "show %d: %s%s\n", sh.ID, sh.Folder, flags)
		for _, s := range sh.Seasons {
			manual := ""
			if s.Manual {
				manual = " (placed by hand)"
			}
			from := ""
			if s.StartDateSource != "" {
				from = " (" + s.StartDateSource + ")"
			}
			fmt.Fprintf(a.out, "  Season %02d  aid %-6d anime %-5d %s  [%s]  starts %s%s, #%d by release%s\n", s.Season, s.AID, s.AnimeID, s.SeasonTitle, s.Title,
				strings.TrimSpace(s.StartDate+" "), from, s.Position, manual)
		}
	}
	if len(shows) == 0 {
		fmt.Fprintln(a.out, "no shows stored yet; they are assigned at the first publish")
	}
}

// cmdMetadata is "kura metadata refresh|status". Every request goes
// through the same polite clients and the same SQL caches as the server's.
func (a *env) cmdMetadata(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: kura metadata refresh [--aid N] [--force] [--ties] [--thumbs N] | status")
	}
	ctx := a.ctx
	switch args[0] {
	case "status":
		fs := a.flags("metadata status")
		asJSON := fs.Bool("json", false, "print JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		st, err := a.app.MetadataStatus(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(st)
		}
		fmt.Fprintf(a.out, "sources: AniList %v, ani.zip %v, images %v, episode stills %v\n", st.AniList, st.AniZip, st.Images, st.EpisodeThumbnails)
		fmt.Fprintf(a.out, "source order: %s\n", strings.Join(st.SourceOrder, ", "))
		fmt.Fprintf(a.out, "library anime %d, with metadata %d, due %d\n", st.LibraryAnime, st.WithMetadata, st.Due)
		fmt.Fprintf(a.out, "stored: %d AniList records, %d ani.zip replies\n", st.AniListRecords, st.AniZipReplies)
		fmt.Fprintf(a.out, "images: %v\n", st.ImageStates)
		return nil
	case "refresh":
		fs := a.flags("metadata refresh")
		aid := fs.Int("aid", 0, "refresh this anime only")
		force := fs.Bool("force", false, "ask again for anything older than 12 hours")
		thumbs := fs.Int("thumbs", -1, "download at most this many episode stills now; -1 for all that are waiting")
		asJSON := fs.Bool("json", false, "print JSON")
		ties := fs.Bool("ties", false, "refresh the candidates of open reviews instead, then identify the files that tie between anime again with the titles that came back")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		al, az := a.app.MetadataSources(ctx)
		if !al && !az {
			return errors.New("no metadata source is enabled (settings metadata.anilist.enabled, metadata.anizip.enabled)")
		}
		var aids []int
		var tieAssets []int64
		var err error
		if *ties {
			aids, tieAssets, err = a.app.TieCandidates(ctx)
		} else if *aid > 0 {
			aids = []int{*aid}
		} else if *force {
			aids, err = a.app.LibraryAIDs(ctx)
		} else {
			aids, err = a.app.DueMetadata(ctx)
		}
		if err != nil {
			return err
		}
		out := struct {
			Refreshed []app.SourceRefresh `json:"refreshed"`
			Images    app.ImageDownloads  `json:"images"`
		}{Refreshed: []app.SourceRefresh{}}
		for _, id := range aids {
			r, err := a.app.RefreshMetadata(ctx, id, *force)
			if err != nil {
				return err
			}
			out.Refreshed = append(out.Refreshed, r)
			if !*asJSON {
				fmt.Fprintf(a.out, "aid %d: ani.zip %s, AniList %s %v (%d related records), changed=%v, images queued %d %s\n", r.AID, r.AniZip, r.AniList, r.AniListIDs,
					r.Related, r.Changed, r.Images, strings.Join(r.Errors, "; "))
			}
		}
		if out.Images, err = a.app.DownloadImages(ctx, *thumbs, nil); err != nil {
			return err
		}
		if len(tieAssets) > 0 {
			// The new titles reach the title index, and the files of the
			// ties are identified again.
			a.app.RefreshTitles(ctx)
			e, err := a.app.Engine(ctx)
			if err != nil {
				return err
			}
			st, err := e.ReidentifyScope(ctx, importer.Scope{AssetIDs: tieAssets})
			if err != nil {
				return err
			}
			if !*asJSON {
				fmt.Fprintf(a.out, "ties: %d files identified again, %d changed %v\n", st.Considered, st.Created, st.ByStatus)
			}
		}
		if *asJSON {
			return a.printJSON(out)
		}
		fmt.Fprintf(a.out, "%d anime refreshed; images: %d downloaded, %d failed, %d waiting\n", len(out.Refreshed), out.Images.Downloaded, out.Images.Failed, out.Images.Remaining)
		return nil
	}
	return errors.New("usage: kura metadata refresh [--aid N] [--force] [--ties] [--thumbs N] | status")
}
