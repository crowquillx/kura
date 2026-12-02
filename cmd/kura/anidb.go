package main

import (
	"errors"
	"fmt"

	"github.com/crowquillx/kura/internal/anidb"
)

// cmdAniDB is "kura anidb status|test|fetch". Every request it causes goes
// through the same persisted limiters as the server's: the state is in the
// database, so the command line cannot be used to get around a rate limit,
// a budget or a back-off.
func (a *env) cmdAniDB(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: kura anidb status | test | fetch --aid N [--force]")
	}
	switch args[0] {
	case "status":
		fs := a.flags("anidb status")
		asJSON := fs.Bool("json", false, "print JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		st, err := a.app.AniDBStatus(a.ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(st)
		}
		fmt.Fprintf(a.out, "state: %s (enabled %v, HTTP configured %v, UDP configured %v, images %v)\n", st.State, st.Enabled, st.HTTPConfigured, st.UDPConfigured, st.ImagesEnabled)
		w := a.table()
		fmt.Fprintln(w, "CHANNEL\tUSED TODAY\tBUDGET\tEVERY\tBACK-OFF UNTIL\tKIND\tREASON")
		for _, l := range []anidb.LimiterStatus{st.HTTP, st.UDP, st.Images} {
			until := "-"
			if l.BackoffUntil != nil {
				until = l.BackoffUntil.UTC().Format("2006-01-02T15:04:05Z")
			}
			fmt.Fprintf(w, "%s\t%d\t%d\t%.0fs\t%s\t%s\t%s\n", l.Channel, l.UsedToday, l.DailyBudget, l.MinIntervalSecs, until, l.BackoffKind, l.BackoffReason)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		az := st.AniZipFiles
		azUntil := "-"
		if az.BackoffUntil != nil {
			azUntil = az.BackoffUntil.UTC().Format("2006-01-02T15:04:05Z") + " (" + az.BackoffReason + ")"
		}
		fmt.Fprintf(a.out, "ani.zip file records (asked before the UDP API): %s, %d of %d used today, back-off until %s, lookups %v\n",
			az.State, az.UsedToday, az.DailyBudget, azUntil, az.Lookups)
		fmt.Fprintf(a.out, "cache: %d replies, %d bytes\nmetadata: %d anime stored, %d due (%d of them covered by ani.zip, taken last)\nfile lookups (UDP side): %v\nfound by: %v\nqueue length: %d\n",
			st.CacheSize.Entries, st.CacheSize.Bytes, st.Metadata.Anime, st.Metadata.Due, st.Metadata.DueCovered, st.FileLookups, st.FoundBy, st.QueueLength)
		return nil
	case "test":
		fs := a.flags("anidb test")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		res, err := a.app.TestAniDB(a.ctx)
		if err != nil {
			return err
		}
		if err := a.printJSON(res); err != nil {
			return err
		}
		if !res.OK {
			return errors.New("the AniDB test did not pass")
		}
		return nil
	case "fetch":
		fs := a.flags("anidb fetch")
		aid := fs.Int("aid", 0, "AniDB anime ID")
		force := fs.Bool("force", false, "ask again once the stored answer is a day old, instead of waiting for its usual re-fetch age")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *aid <= 0 {
			return errors.New("fetch needs --aid N")
		}
		res, err := a.app.RefreshAnimeMetadata(a.ctx, *aid, *force)
		if err != nil {
			return err
		}
		out := map[string]any{"metadata": res, "republished_dirs": []string{}}
		if res.Changed || res.EpisodesUpdated > 0 {
			dirs, err := a.app.PublishMetadata(a.ctx, []int{*aid})
			if err != nil {
				return err
			}
			if dirs != nil {
				out["republished_dirs"] = dirs
			}
		}
		return a.printJSON(out)
	}
	return fmt.Errorf("unknown anidb subcommand %q", args[0])
}
