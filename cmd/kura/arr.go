package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/store/db"
)

const arrUsage = `usage: kura arr add --name NAME --url URL --api-key-file PATH [--profile NAME|ID] [--kind sonarr] [--json]
                                   register a Sonarr instance, or change it (PATH - reads standard input;
                                   without --api-key-file the stored key is kept)
       kura arr list [--json]      the registered instances; a key is never printed
       kura arr test --name NAME [--json]
                                   ask the instance who it is and list its quality profiles
       kura arr remove --name NAME [--json]
       kura arr status [--json]    the profiles that are synced from an instance, and how the last sync went
       kura arr sync [--json]      sync every linked profile now (what the scheduled job does)
       kura arr import --name NAME [--filter anime|all] [--tag LABEL] [--kura-profile ID] [--mode all|missing]
                       [--apply [--select suggested|KEY,KEY…] [--search]] [--json]
                                   propose a monitor per AniDB anime of the instance's series (a dry run);
                                   --apply creates the selected ones (default: the suggested rows)`

// arrSourceJSON is an Arr source without its key.
type arrSourceJSON struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	BaseURL   string `json:"base_url"`
	Profile   string `json:"profile"`
	APIKeySet bool   `json:"api_key_set"`
}

func arrSourceOut(r db.ArrSource) arrSourceJSON {
	return arrSourceJSON{r.ID, r.Name, r.Kind, r.BaseUrl, r.Profile, r.ApiKey != ""}
}

// cmdArr is "kura arr …": the Arr instances a quality profile can take its
// scoring from (ADR 0024).
func (a *env) cmdArr(args []string) error {
	if len(args) == 0 {
		return errors.New(arrUsage)
	}
	fs := a.flags("arr " + args[0])
	name := fs.String("name", "", "name of the instance in Kura")
	kind := fs.String("kind", "", "kind of instance: sonarr")
	url := fs.String("url", "", "base URL of the instance, for example http://sonarr:8989")
	keyFile := fs.String("api-key-file", "", "file with the API key; - reads standard input. The key is never taken from the command line, which a shell history keeps")
	profile := fs.String("profile", "", "the instance's quality profile to take when a sync names none: its name or its ID")
	asJSON := fs.Bool("json", false, "print JSON")
	filter := fs.String("filter", "anime", "import: anime (series of type anime) or all")
	tag := fs.String("tag", "", "import: keep only the series with this Sonarr tag")
	kuraProfile := fs.Int64("kura-profile", 0, "import: the Kura quality profile of series whose Sonarr profile no Kura profile is synced from")
	mode := fs.String("mode", "all", "import: the mode of an anime of a monitored season: all or missing")
	apply := fs.Bool("apply", false, "import: create the monitors; without it nothing is written")
	sel := fs.String("select", "suggested", "import: the rows to apply: suggested, or keys separated by commas")
	search := fs.Bool("search", false, "import: search each new monitor")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx := a.ctx
	switch args[0] {
	case "import":
		if *name == "" {
			return errors.New(arrUsage)
		}
		return a.arrImport(app.SonarrImportOptions{Source: *name, Filter: *filter, Tag: *tag, ProfileID: *kuraProfile, Mode: *mode}, *apply, *sel, *search, *asJSON)
	case "add":
		if *name == "" {
			return errors.New(arrUsage)
		}
		key := ""
		if *keyFile != "" {
			var b []byte
			var err error
			if *keyFile == "-" {
				b, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<16)) //kura:allow-content-io reads an API key from standard input, never media
			} else {
				b, err = os.ReadFile(*keyFile) //kura:allow-content-io reads an API key from a file named on the command line, never media
			}
			if err != nil {
				return err
			}
			key = strings.TrimSpace(string(b))
		}
		k := *kind
		if k == "" {
			k = "sonarr"
		}
		row, created, err := a.app.SaveArrSource(ctx, *name, k, *url, key, *profile)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(arrSourceOut(row))
		}
		what := "changed"
		if created {
			what = "registered"
		}
		fmt.Fprintf(a.out, "%s Arr source %q (%s, %s); default profile %q; API key %s\n", what, row.Name, row.Kind, row.BaseUrl, row.Profile, setOrNot(row.ApiKey != ""))
		return nil
	case "list":
		rows, err := a.store.Q().ListArrSources(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			out := []arrSourceJSON{}
			for _, r := range rows {
				out = append(out, arrSourceOut(r))
			}
			return a.printJSON(out)
		}
		w := a.table()
		fmt.Fprintln(w, "ID\tNAME\tKIND\tURL\tPROFILE\tAPI KEY")
		for _, r := range rows {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Name, r.Kind, r.BaseUrl, r.Profile, setOrNot(r.ApiKey != ""))
		}
		return w.Flush()
	case "test":
		row, err := a.store.Q().GetArrSourceByName(ctx, *name)
		if err != nil {
			return fmt.Errorf("no Arr source named %q", *name)
		}
		st, err := a.app.ArrClient(ctx, row).Test(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(st)
		}
		fmt.Fprintf(a.out, "%s %s answers; quality profiles: %s\n", st.AppName, st.Version, strings.Join(st.Profiles, ", "))
		return nil
	case "remove":
		if err := a.app.RemoveArrSource(ctx, *name); err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(map[string]any{"name": *name, "removed": true})
		}
		fmt.Fprintf(a.out, "removed Arr source %q\n", *name)
		return nil
	case "status":
		links, err := a.app.ArrLinks(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(links)
		}
		w := a.table()
		fmt.Fprintln(w, "PROFILE\tSOURCE\tARR PROFILE\tSTATE\tLAST OK\tLAST CHANGE\tERROR")
		for _, l := range links {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", l.Profile, l.Source, orDash(l.ArrProfile), l.State, orDash(l.LastSuccessAt), orDash(l.LastChangedAt), l.LastError)
		}
		return w.Flush()
	case "sync":
		links, err := a.app.ArrLinks(ctx)
		if err != nil {
			return err
		}
		type failure struct {
			Profile string `json:"profile"`
			Error   string `json:"error"`
		}
		type skip struct {
			Profile string `json:"profile"`
			Reason  string `json:"reason"`
		}
		synced, failures, skipped := []app.ArrSyncResult{}, []failure{}, []skip{}
		for _, l := range links {
			res, err := a.app.SyncArrProfile(ctx, l.ProfileID, app.ArrSyncOptions{})
			if errors.Is(err, app.ErrArrLinkChanged) {
				skipped = append(skipped, skip{l.Profile, err.Error()})
				if !*asJSON {
					fmt.Fprintf(a.out, "%s: skipped: %v\n", l.Profile, err)
				}
				continue
			}
			if err != nil {
				failures = append(failures, failure{l.Profile, err.Error()})
				if !*asJSON {
					fmt.Fprintf(a.out, "%s: failed: %v\n", l.Profile, err)
				}
				continue
			}
			synced = append(synced, res)
			if !*asJSON {
				a.printArrSync(res)
			}
		}
		if *asJSON {
			if err := a.printJSON(map[string]any{"synced": synced, "failed": failures, "skipped": skipped}); err != nil {
				return err
			}
		}
		if n := len(failures); n > 0 {
			return fmt.Errorf("%d of %d profiles could not be synced; each keeps its last good copy", n, len(links))
		}
		return nil
	}
	return errors.New(arrUsage)
}

// arrImport is "kura arr import": a preview, or with --apply the monitors
// of the selected rows.
func (a *env) arrImport(opt app.SonarrImportOptions, apply bool, sel string, search, asJSON bool) error {
	prev, err := a.app.PreviewSonarrImport(a.ctx, opt)
	if err != nil {
		return err
	}
	if !apply {
		if asJSON {
			return a.printJSON(prev)
		}
		a.printImportRows(prev.Rows)
		fmt.Fprintf(a.out, "%d of %d series considered; a dry run: nothing was written (--apply creates the suggested rows)\n", prev.Considered, prev.Series)
		return nil
	}
	var keys []string
	if sel == "suggested" {
		for _, r := range prev.Rows {
			if r.Suggested {
				keys = append(keys, r.Key)
			}
		}
	} else {
		for _, k := range strings.Split(sel, ",") {
			if k = strings.TrimSpace(k); k != "" {
				keys = append(keys, k)
			}
		}
	}
	if len(keys) == 0 && !asJSON {
		fmt.Fprintln(a.out, "no row selected; nothing was written")
		return nil
	}
	res, err := a.app.ApplySonarrImport(a.ctx, opt, keys, search)
	if err != nil {
		return err
	}
	if asJSON {
		return a.printJSON(res)
	}
	for _, o := range res.Outcomes {
		fmt.Fprintf(a.out, "%s: AniDB %d %s", o.Action, o.AID, o.Title)
		if o.MonitorID != 0 {
			fmt.Fprintf(a.out, " (monitor %d)", o.MonitorID)
		}
		if o.Reason != "" {
			fmt.Fprintf(a.out, ": %s", o.Reason)
		}
		fmt.Fprintln(a.out)
	}
	if len(res.Skipped) > 0 {
		fmt.Fprintf(a.out, "skipped (not new, or not in the preview): %s\n", strings.Join(res.Skipped, ", "))
	}
	fmt.Fprintf(a.out, "%d monitors created\n", res.Created)
	return nil
}

func (a *env) printImportRows(rows []app.SonarrImportRow) {
	w := a.table()
	fmt.Fprintln(w, "KEY\tSTATUS\tMODE\tPROFILE\tSERIES\tTVDB\tSEASONS\tANIDB\tANIME\tNOTE")
	for _, r := range rows {
		mark := " "
		if r.Suggested {
			mark = "*"
		}
		aid := "-"
		if r.AID != 0 {
			aid = strconv.Itoa(r.AID)
		}
		fmt.Fprintf(w, "%s%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", mark, r.Key, r.Status, r.Mode, orDash(r.ProfileName), r.Title, r.TVDBID,
			orDash(strings.Trim(fmt.Sprint(r.Seasons), "[]")), aid, orDash(r.AnimeTitle), r.Reason)
	}
	_ = w.Flush()
}

func setOrNot(set bool) string {
	if set {
		return "(set)"
	}
	return "(not set)"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func (a *env) printArrSync(res app.ArrSyncResult) {
	verb := "synced"
	switch {
	case res.DryRun:
		verb = "dry run for"
	case res.Created:
		verb = "created"
	}
	fmt.Fprintf(a.out, "%s profile %q from %s profile %q (id %d)\n", verb, res.Profile, res.Source, res.ArrProfile, res.ArrProfileID)
	for _, line := range res.Summary {
		fmt.Fprintln(a.out, "  "+line)
	}
	for _, mark := range []string{"best", "alt", "remux"} {
		if res.SeaDexFormats[mark] == "" {
			fmt.Fprintf(a.out, "  note: the profile has no format for Kura's SeaDex %s mark; it adds nothing\n", mark)
		}
	}
	switch {
	case res.DryRun:
		fmt.Fprintln(a.out, "  nothing was stored")
	case !res.Stored:
		fmt.Fprintln(a.out, "  the stored copy is current")
	}
}

const profileUsage = `usage: kura profile list [--json]
       kura profile sync-arr --profile NAME|ID [--source NAME] [--arr-profile NAME|ID] [--dry-run] [--json]
                                   take the scoring of a Kura profile from a Sonarr quality profile and its
                                   custom formats; every typed field of the Kura profile keeps its value
       kura profile from-arr --source NAME [--arr-profile NAME|ID] [--name NAME] [--dry-run] [--json]
                                   create a Kura profile from a Sonarr profile in one step
       kura profile unlink-arr --profile NAME|ID [--remove] [--json]
                                   stop syncing; --remove also drops the Sonarr section, back to Kura's own model
       kura profile explain --profile NAME|ID --title TITLE [--seadex best|alt] [--json]
                                   evaluate one release title against a profile, without searching`

func (a *env) profileRow(ref string) (db.QualityProfile, error) {
	rows, err := a.store.Q().ListQualityProfiles(a.ctx)
	if err != nil {
		return db.QualityProfile{}, err
	}
	for _, r := range rows {
		if strings.EqualFold(r.Name, ref) {
			return r, nil
		}
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for _, r := range rows {
			if r.ID == id {
				return r, nil
			}
		}
	}
	return db.QualityProfile{}, fmt.Errorf("no quality profile %q", ref)
}

// cmdProfile is "kura profile …".
func (a *env) cmdProfile(args []string) error {
	if len(args) == 0 {
		return errors.New(profileUsage)
	}
	fs := a.flags("profile " + args[0])
	ref := fs.String("profile", "", "the Kura quality profile: its name or its ID")
	source := fs.String("source", "", "name of the Arr source; default: the one the profile is linked to, or the only one registered")
	arrProfile := fs.String("arr-profile", "", "the instance's quality profile: its name or its ID; default: the linked one, or the source's own")
	name := fs.String("name", "", "from-arr: name of the new Kura profile (default: the Sonarr profile's name)")
	dryRun := fs.Bool("dry-run", false, "fetch and compare; store nothing")
	remove := fs.Bool("remove", false, "unlink-arr: also remove the Sonarr section from the profile")
	title := fs.String("title", "", "explain: the release title")
	seadex := fs.String("seadex", "", "explain: treat the release as SeaDex's best or alt pick")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx := a.ctx
	opt := app.ArrSyncOptions{Source: *source, ArrProfile: *arrProfile, DryRun: *dryRun}
	switch args[0] {
	case "list":
		rows, err := a.store.Q().ListQualityProfiles(ctx)
		if err != nil {
			return err
		}
		links, err := a.app.ArrLinks(ctx)
		if err != nil {
			return err
		}
		linkOf := map[int64]app.ArrLinkStatus{}
		for _, l := range links {
			linkOf[l.ProfileID] = l
		}
		type item struct {
			ID      int64              `json:"id"`
			Name    string             `json:"name"`
			Scoring string             `json:"scoring"`
			Formats int                `json:"formats"`
			ArrSync *app.ArrLinkStatus `json:"arr_sync"`
		}
		out := []item{}
		for _, r := range rows {
			it := item{ID: r.ID, Name: r.Name, Scoring: "kura"}
			if p, err := quality.ParseProfile([]byte(r.Document)); err == nil && p.Arr != nil {
				it.Scoring, it.Formats = "arr", len(p.Arr.Formats)
			}
			if l, ok := linkOf[r.ID]; ok {
				it.ArrSync = &l
			}
			out = append(out, it)
		}
		if *asJSON {
			return a.printJSON(out)
		}
		w := a.table()
		fmt.Fprintln(w, "ID\tNAME\tSCORING\tFORMATS\tSYNCED FROM\tSTATE")
		for _, it := range out {
			from, state := "-", "-"
			if it.ArrSync != nil {
				from, state = it.ArrSync.Source, it.ArrSync.State
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%s\t%s\n", it.ID, it.Name, it.Scoring, it.Formats, from, state)
		}
		return w.Flush()
	case "sync-arr":
		row, err := a.profileRow(*ref)
		if err != nil {
			return err
		}
		res, err := a.app.SyncArrProfile(ctx, row.ID, opt)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(res)
		}
		a.printArrSync(res)
		return nil
	case "from-arr":
		res, err := a.app.CreateProfileFromArr(ctx, strings.TrimSpace(*name), opt)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(res)
		}
		a.printArrSync(res)
		return nil
	case "unlink-arr":
		row, err := a.profileRow(*ref)
		if err != nil {
			return err
		}
		if err := a.app.UnlinkArrProfile(ctx, row.ID, *remove); err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(map[string]any{"profile": row.Name, "unlinked": true})
		}
		fmt.Fprintf(a.out, "profile %q is no longer synced\n", row.Name)
		return nil
	case "explain":
		row, err := a.profileRow(*ref)
		if err != nil {
			return err
		}
		if strings.TrimSpace(*title) == "" || (*seadex != "" && *seadex != quality.SeaDexBest && *seadex != quality.SeaDexAlt) {
			return errors.New(profileUsage)
		}
		p, err := quality.ParseProfile([]byte(row.Document))
		if err != nil {
			return err
		}
		rel := release.Release{Title: *title}
		rel.Normalize()
		d := quality.Evaluate(p, quality.Candidate{Key: rel.Key(), Title: rel.Title, Attrs: rel.Attrs, SeaDex: *seadex, SeaDexListed: *seadex != "",
			Coverage: []domain.EpisodeRef{{AID: 1, Kind: domain.KindRegular, Number: 1}}})
		if *asJSON {
			return a.printJSON(d)
		}
		verdict := "accepted"
		if !d.Accepted {
			verdict = "rejected"
		}
		fmt.Fprintf(a.out, "%s, score %d\n", verdict, d.Score)
		if d.Arr != nil {
			fmt.Fprintf(a.out, "quality: %s (item %q, rank %d, allowed %v)\n", d.Arr.Quality, d.Arr.QualityItem, d.Arr.QualityRank, d.Arr.QualityAllowed)
			fmt.Fprintf(a.out, "format score: %d (minimum %d, cutoff %d)\n", d.Arr.FormatScore, d.Arr.MinFormatScore, d.Arr.CutoffFormatScore)
			for _, f := range d.Arr.Formats {
				via := ""
				if f.Via != "" {
					via = " (from Kura's SeaDex mark)"
				}
				fmt.Fprintf(a.out, "  %+d  %s%s\n", f.Score, f.Name, via)
			}
		}
		for _, r := range d.Rejections {
			fmt.Fprintf(a.out, "rejected: %s: %s\n", r.Code, r.Detail)
		}
		return nil
	}
	return errors.New(profileUsage)
}
