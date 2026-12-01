package main

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/importer"
)

// scanReference lists one reference root in this process and prints what
// it found. It needs no dataset.
func (a *env) scanReference(name string, asJSON bool) (app.ReferenceScanResult, error) {
	res, err := a.app.ScanReference(a.ctx, name)
	if err != nil || asJSON {
		return res, err
	}
	fmt.Fprintf(a.out, "reference %s: %d directories listed, %d names, %d entries (%d added, %d removed)\n",
		res.Root, res.Directories, res.Names, res.Entries, res.Added, res.Removed)
	if res.Held != "" {
		fmt.Fprintf(a.out, "  entries not seen again were kept: %s\n", res.Held)
	}
	for _, e := range res.WalkErrors {
		fmt.Fprintf(a.out, "  could not list %s\n", e)
	}
	a.printOwnership(res.Ownership)
	return res, nil
}

func (a *env) printOwnership(ch app.OwnershipChange) {
	if ch.Conflicts+ch.Raised+ch.Resolved == 0 {
		return
	}
	fmt.Fprintf(a.out, "  ownership: %d library anime are owned by a reference library (%d new, %d resolved); see: kura ownership list\n",
		ch.Conflicts, ch.Raised, ch.Resolved)
}

// cmdOwnership is "kura ownership …": what the reference libraries hold
// and which library anime they already own.
func (a *env) cmdOwnership(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: kura ownership list [--entries] | check --aid N | scan [--root NAME]")
	}
	fs := a.flags("ownership " + args[0])
	asJSON := fs.Bool("json", false, "print JSON")
	entries := fs.Bool("entries", false, "list: also print every AniDB anime seen in the reference roots")
	aid := fs.Int("aid", 0, "check: the AniDB anime ID")
	rootName := fs.String("root", "", "scan: name of one reference root (default: all of them)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx := a.ctx
	switch args[0] {
	case "list":
		if _, err := a.app.RefreshOwnership(ctx); err != nil {
			return err
		}
		conflicts, err := a.app.OwnershipConflicts(ctx)
		if err != nil {
			return err
		}
		refs, err := a.app.ReferenceEntries(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			out := map[string]any{"policy": a.app.OwnedPolicy(ctx), "conflicts": conflicts, "reference_entries": len(refs)}
			if *entries {
				out["entries"] = refs
			}
			return a.printJSON(out)
		}
		w := a.table()
		fmt.Fprintln(w, "ANIME\tAID\tTITLE\tRELATION\tVIA AID\tROOT\tSHOW FOLDER\tSINCE")
		for _, c := range conflicts {
			fmt.Fprintf(w, "%d\t%d\t%s\t%s\t%d\t%s\t%s\t%s\n", c.AnimeID, c.AID, c.Title, c.Owned.Relation, c.Owned.ViaAID, c.Owned.Root, c.Owned.ShowFolder, c.DetectedAt)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "\n%d library anime are owned by a reference library; %d reference entries; acquire.owned_elsewhere = %s\n",
			len(conflicts), len(refs), a.app.OwnedPolicy(ctx))
		if *entries {
			w = a.table()
			fmt.Fprintln(w, "ROOT\tAID\tSHOW FOLDER\tSEASON FOLDER")
			for _, e := range refs {
				fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", e.Root, e.AID, e.ShowFolder, e.SeasonFolder)
			}
			return w.Flush()
		}
		return nil
	case "check":
		if *aid <= 0 {
			return errors.New("usage: kura ownership check --aid N")
		}
		o, err := a.app.OwnedElsewhere(ctx, *aid)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(map[string]any{"aid": *aid, "owned_elsewhere": o, "policy": a.app.OwnedPolicy(ctx)})
		}
		if o == nil {
			fmt.Fprintf(a.out, "anime %d: no reference library holds it or a member of its franchise\n", *aid)
			return nil
		}
		fmt.Fprintf(a.out, "anime %d: owned elsewhere (%s): root %s, folder %q, through AniDB anime %s\n", *aid, o.Relation, o.Root, o.ShowFolder, strconv.Itoa(o.ViaAID))
		return nil
	case "scan":
		roots, err := a.store.Q().ListStorageRoots(ctx)
		if err != nil {
			return err
		}
		var results []app.ReferenceScanResult
		for _, r := range roots {
			if r.Kind != importer.RootReference || (*rootName != "" && r.Name != *rootName) {
				continue
			}
			res, err := a.scanReference(r.Name, *asJSON)
			if err != nil {
				return err
			}
			results = append(results, res)
		}
		if len(results) == 0 {
			return errors.New("no reference storage root matches; define one with: kura import --reference-name NAME --reference-path PATH")
		}
		if *asJSON {
			return a.printJSON(results)
		}
		return nil
	}
	return fmt.Errorf("unknown ownership subcommand %q", args[0])
}
