package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
)

// publishOutput is the JSON form of `kura publish`.
type publishOutput struct {
	Presentation string            `json:"presentation"`
	Root         string            `json:"root"`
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
}

func (a *app) cmdPublish(args []string) error {
	fs := a.flags("publish")
	name := fs.String("presentation", "", "presentation name (required)")
	root := fs.String("root", "", "create the presentation with this library root if it does not exist")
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
		abs, err := filepath.Abs(*root)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return err
		}
		if _, err := q.InsertPresentation(ctx, db.InsertPresentationParams{Name: *name, RootPath: abs, Mode: "anidb", NamingOptions: "{}", CreatedAt: a.store.Now()}); err != nil {
			return err
		}
		if pres, err = q.GetPresentationByName(ctx, *name); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if *root != "" {
		if abs, _ := filepath.Abs(*root); abs != pres.RootPath {
			return fmt.Errorf("presentation %q already has root %s", *name, pres.RootPath)
		}
	}

	// Episode counts from the datasets fix the zero padding; without
	// datasets the counts in the database are used.
	var last func(int) map[domain.EpKind]int
	if data, err := a.datasets().Load(ctx); err == nil {
		last = func(aid int) map[domain.EpKind]int {
			rec, _ := data.Index.Anime(aid)
			return rec.Last
		}
	} else if !errors.Is(err, datasets.ErrNoActive) {
		return err
	}
	in, err := library.Load(ctx, a.store, last)
	if err != nil {
		return err
	}
	desired, lrep := library.Plan(in)
	out := publishOutput{Presentation: pres.Name, Root: pres.RootPath, DryRun: *dryRun, Library: lrep, Ops: map[string]int{}, Mounts: map[string]string{}}

	// Mount health decides which link operations are withheld.
	fsys, err := a.filesystem()
	if err != nil {
		return err
	}
	roots, err := q.ListStorageRoots(ctx)
	if err != nil {
		return err
	}
	var allowed []string
	health := map[string]fsmeta.Health{} // by media path
	for _, r := range roots {
		if strings.HasPrefix(pres.RootPath+"/", r.MediaPath+"/") || strings.HasPrefix(r.MediaPath+"/", pres.RootPath+"/") {
			continue // the presentation root itself is never a target
		}
		allowed = append(allowed, r.MediaPath)
		h := fsmeta.HealthHealthy
		if r.Kind == "mount" {
			h = fsmeta.MountProbe{FS: fsys, AllowSameDevice: r.AllowSameDevice != 0}.Check(ctx, r.Path, r.Sentinel)
			out.Mounts[r.Name] = string(h)
		}
		health[r.MediaPath] = h
	}
	if len(allowed) == 0 {
		return errors.New("no storage root can hold link targets; run an import first")
	}
	pub, err := publish.New(publish.Config{Root: pres.RootPath, AllowedTargets: allowed, TargetHealthy: func(target string) fsmeta.Health {
		best, h := "", fsmeta.HealthError
		for mp, v := range health {
			if strings.HasPrefix(target, mp+"/") && len(mp) > len(best) {
				best, h = mp, v
			}
		}
		return h
	}})
	if err != nil {
		return err
	}
	journal := a.store.Journal(ctx, pres.ID)
	if !*dryRun {
		rec, err := pub.Recover(ctx, journal)
		if err != nil {
			return fmt.Errorf("recover: %w", err)
		}
		out.Recovered = len(rec.Committed) + len(rec.Failed)
		if err := library.StoreFolderNames(ctx, a.store, lrep.NewFolderNames); err != nil {
			return err
		}
	}
	owned, err := a.store.Owned(ctx, pres.ID)
	if err != nil {
		return err
	}
	plan, err := pub.Plan(ctx, desired, owned)
	if err != nil {
		return err
	}
	for _, op := range plan.Ops {
		out.Ops[string(op.Kind)]++
	}
	out.Held, out.Conflicts, out.Drifted, out.Foreign = len(plan.Held), plan.Conflicts, plan.Drifted, len(plan.Foreign)
	res, err := pub.Apply(ctx, plan, journal, publish.Options{DryRun: *dryRun, Force: *force})
	if err != nil {
		return err
	}
	out.Result, out.Warnings = res.Counts, res.Warnings
	for _, d := range res.ChangedDirs {
		out.ChangedDirs = append(out.ChangedDirs, d.Rel)
	}
	if !*dryRun && res.Counts.Changed > 0 {
		if err := a.store.Emit(ctx, q, "publish.applied", map[string]any{"presentation": pres.Name, "ops": out.Ops, "result": res.Counts, "changed_dirs": out.ChangedDirs}); err != nil {
			return err
		}
	}
	if *asJSON {
		return a.printJSON(out)
	}
	fmt.Fprintf(a.out, "publish %s -> %s (dry-run=%v)\n", pres.Name, pres.RootPath, *dryRun)
	fmt.Fprintf(a.out, "  desired: %d shows, %d links, %d sidecars; new folder names %d\n", lrep.Shows, lrep.Links, lrep.Sidecars, len(lrep.NewFolderNames))
	fmt.Fprintf(a.out, "  alternates %d, unpublished_kinds %v, missing kept %d, missing expired %d, mount-unavailable kept %d, notes %d\n",
		len(lrep.Alternates), lrep.UnpublishedKinds, lrep.MissingKept, lrep.MissingExpired, lrep.MountUnavailableKept, len(lrep.Notes))
	kinds := make([]string, 0, len(out.Ops))
	for k := range out.Ops {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	fmt.Fprint(a.out, "  planned ops:")
	for _, k := range kinds {
		fmt.Fprintf(a.out, " %s=%d", k, out.Ops[k])
	}
	if len(kinds) == 0 {
		fmt.Fprint(a.out, " none")
	}
	fmt.Fprintf(a.out, "\n  held %d, conflicts %d, drifted %d, foreign %d, mounts %v\n", out.Held, len(out.Conflicts), len(out.Drifted), out.Foreign, out.Mounts)
	fmt.Fprintf(a.out, "  result: done=%d skipped=%d drifted=%d failed=%d changed=%d\n", res.Counts.Done, res.Counts.Skipped, res.Counts.Drifted, res.Counts.Failed, res.Counts.Changed)
	for _, n := range lrep.Notes {
		fmt.Fprintf(a.out, "  note: aid %d asset %d: %s\n", n.AID, n.AssetID, n.What)
	}
	if res.Counts.Failed > 0 {
		return fmt.Errorf("%d operations failed", res.Counts.Failed)
	}
	return nil
}
