package main

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
)

// publishOutput is the JSON form of `kura publish`.
type publishOutput struct {
	Presentation string            `json:"presentation"`
	Root         string            `json:"root"`
	Mode         string            `json:"mode"`
	DryRun       bool              `json:"dry_run"`
	Library      library.Report    `json:"library"`
	Ops          map[string]int    `json:"planned_ops"`
	Held         int               `json:"held"`
	Conflicts    []publish.Issue   `json:"conflicts,omitempty"`
	Drifted      []publish.Issue   `json:"drifted,omitempty"`
	Foreign      int               `json:"foreign_entries"`
	Recovered    int               `json:"recovered_pending_ops"`
	Result       publish.Counts    `json:"result"`
	ChangedDirs  []string          `json:"changed_dirs,omitempty"`
	Warnings     []string          `json:"warnings,omitempty"`
	Mounts       map[string]string `json:"mounts"`
	// Notified are the directories, in the media server's namespace, queued
	// for a scan request. A running `kura serve` sends them.
	Notified []string `json:"notified,omitempty"`
}

func (a *env) cmdPublish(args []string) error {
	fs := a.flags("publish")
	name := fs.String("presentation", "", "presentation name (required)")
	root := fs.String("root", "", "create the presentation with this library root if it does not exist")
	mode := fs.String("mode", "", "mode of a presentation this command creates: franchise (default) or anidb")
	dryRun := fs.Bool("dry-run", false, "plan only; change nothing on disk or in the database")
	force := fs.Bool("force", false, "apply even when the plan removes more than 20% of the published links")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" {
		return errors.New("publish needs --presentation NAME")
	}
	q, ctx := a.store.Q(), a.ctx
	pres, err := q.GetPresentationByName(ctx, *name)
	if errors.Is(err, sql.ErrNoRows) {
		if *root == "" {
			return fmt.Errorf("presentation %q does not exist; pass --root PATH to create it", *name)
		}
		if *mode == "" {
			*mode = library.ModeFranchise
		}
		if !library.ValidMode(*mode) {
			return fmt.Errorf("unknown --mode %q: franchise or anidb", *mode)
		}
		abs, err := filepath.Abs(*root)
		if err != nil {
			return err
		}
		others, err := q.ListPresentations(ctx)
		if err != nil {
			return err
		}
		for _, o := range others {
			if o.RootPath == abs {
				return fmt.Errorf("presentation %q already has root %s", o.Name, abs)
			}
		}
		if *dryRun {
			// Not stored: ID 0 stands for a presentation that is yet to be
			// created, with the defaults of its columns.
			pres = db.Presentation{Name: *name, RootPath: abs, Mode: *mode, NamingOptions: "{}", ShowIDMode: library.ShowIDNone, SeasonOrder: library.SeasonOrderRelease}
		} else {
			if err := os.MkdirAll(abs, 0o755); err != nil {
				return err
			}
			if _, err := q.InsertPresentation(ctx, db.InsertPresentationParams{Name: *name, RootPath: abs, Mode: *mode, NamingOptions: "{}", CreatedAt: a.store.Now()}); err != nil {
				return err
			}
			if pres, err = q.GetPresentationByName(ctx, *name); err != nil {
				return err
			}
		}
	} else if err != nil {
		return err
	} else {
		if *root != "" {
			if abs, _ := filepath.Abs(*root); abs != pres.RootPath {
				return fmt.Errorf("presentation %q already has root %s", *name, pres.RootPath)
			}
		}
		if *mode != "" && *mode != pres.Mode {
			return fmt.Errorf("presentation %q is in mode %s; change it with: kura presentation convert --presentation %s --mode %s", *name, pres.Mode, *name, *mode)
		}
	}

	res, err := a.app.Publish(ctx, pres, app.PublishOptions{DryRun: *dryRun, Force: *force})
	if err != nil {
		return err
	}
	return a.printPublish("publish", pres, res, *dryRun, *asJSON, a.notifyMediaServer(pres, res, *dryRun))
}

// notifyMediaServer queues the scan requests for what a publish from the
// command line changed, as the server's own publish job does: a job row
// that a running `kura serve` sends, or the next one to start. This process
// sends nothing itself. It returns the directories in the media server's
// namespace, or nil when nothing changed or no media server is enabled.
func (a *env) notifyMediaServer(pres db.Presentation, res app.PublishOutcome, dryRun bool) []string {
	if dryRun || len(res.Result.ChangedDirs) == 0 {
		return nil
	}
	return a.app.NotifyChanged(a.ctx, pres.ID, a.app.ScanDirs(a.ctx, pres.RootPath, res.Result))
}

// printPublish prints the outcome of a publish or a conversion. notified
// are the directories queued for the media server, if any.
func (a *env) printPublish(verb string, pres db.Presentation, res app.PublishOutcome, dryRun, asJSON bool, notified []string) error {
	lrep := res.Library
	out := publishOutput{Presentation: pres.Name, Root: pres.RootPath, Mode: pres.Mode, DryRun: dryRun, Library: lrep, Ops: res.OpCounts, Mounts: res.Mounts,
		Held: len(res.Plan.Held), Conflicts: res.Plan.Conflicts, Drifted: res.Plan.Drifted, Foreign: len(res.Plan.Foreign), Recovered: res.Recovered,
		Result: res.Result.Counts, Warnings: res.Result.Warnings, ChangedDirs: app.ChangedRel(res.Result), Notified: notified}
	var failed error
	if out.Result.Failed > 0 {
		failed = fmt.Errorf("%d operations failed", out.Result.Failed)
	}
	if asJSON {
		return errors.Join(a.printJSON(out), failed)
	}
	fmt.Fprintf(a.out, "%s %s -> %s (mode %s, dry-run=%v)\n", verb, pres.Name, pres.RootPath, pres.Mode, dryRun)
	fmt.Fprintf(a.out, "  desired: %d shows, %d links, %d sidecars; new folder names %d\n", lrep.Shows, lrep.Links, lrep.Sidecars, len(lrep.NewFolderNames)+len(lrep.NewShows))
	fmt.Fprintf(a.out, "  alternates %d, unpublished_kinds %v, missing kept %d, missing replaced %d, missing expired %d, mount-unavailable kept %d, notes %d\n",
		len(lrep.Alternates), lrep.UnpublishedKinds, lrep.MissingKept, lrep.MissingReplaced, lrep.MissingExpired, lrep.MountUnavailableKept, len(lrep.Notes))
	kinds := slices.Sorted(maps.Keys(out.Ops))
	fmt.Fprint(a.out, "  planned ops:")
	for _, k := range kinds {
		fmt.Fprintf(a.out, " %s=%d", k, out.Ops[k])
	}
	if len(kinds) == 0 {
		fmt.Fprint(a.out, " none")
	}
	fmt.Fprintf(a.out, "\n  held %d, conflicts %d, drifted %d, foreign %d, mounts %v\n", out.Held, len(out.Conflicts), len(out.Drifted), out.Foreign, out.Mounts)
	fmt.Fprintf(a.out, "  result: done=%d skipped=%d drifted=%d failed=%d changed=%d\n", out.Result.Done, out.Result.Skipped, out.Result.Drifted, out.Result.Failed, out.Result.Changed)
	if len(notified) > 0 {
		fmt.Fprintf(a.out, "  media server: %d directories queued for a scan; a running kura serve sends them\n", len(notified))
	}
	for _, n := range lrep.Notes {
		fmt.Fprintf(a.out, "  note: aid %d asset %d: %s\n", n.AID, n.AssetID, n.What)
	}
	for _, s := range lrep.NewSeasons {
		fmt.Fprintf(a.out, "  new season: aid %d is season %d (%s)\n", s.AID, s.Season, s.Title)
	}
	for _, ro := range lrep.Reordered {
		for _, m := range ro.Moves {
			fmt.Fprintf(a.out, "  release order: %s: aid %d (%s) season %d -> %d\n", ro.Show, m.AID, m.Title, m.From, m.To)
		}
	}
	for _, h := range lrep.OrderHeld {
		fmt.Fprintf(a.out, "  release order held: %s: %s\n", h.Show, h.Reason)
	}
	for _, o := range lrep.OutOfOrder {
		fmt.Fprintf(a.out, "  out of order: %s: season %d is aid %d (%s), number %d by release; to renumber: kura presentation renumber --presentation %s --show %d\n",
			o.Show, o.Season, o.AID, o.Title, o.Position, pres.Name, o.ShowID)
	}
	for _, e := range lrep.ShowIDErrors {
		fmt.Fprintf(a.out, "show ID: %s carries no %s ID: %s\n", e.Show, e.Mode, e.Error)
	}
	for _, c := range lrep.TitleChanges {
		fmt.Fprintf(a.out, "  title changed: %s %q is now %q; to rename: kura presentation rename --presentation %s --show %d\n", c.What, c.Stored, c.Current, pres.Name, c.ShowID)
	}
	return failed
}
