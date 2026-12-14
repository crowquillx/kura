package main

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/crowquillx/kura/internal/acquire"
)

// acquisitionRow is the JSON form of one line of `kura acquisition list`.
// It carries no magnet, download link or key: only what names the grab.
type acquisitionRow struct {
	ID         int64  `json:"id"`
	State      string `json:"state"`
	AID        int64  `json:"aid"`
	Ownership  string `json:"ownership"`
	Protocol   string `json:"protocol"`
	ImportStep string `json:"import_step"`
	Title      string `json:"title"`
	LastError  string `json:"last_error,omitempty"`
	UpdatedAt  string `json:"updated_at"`
}

func (a *env) cmdAcquisition(args []string) error {
	if len(args) == 0 {
		return errors.New("acquisition needs a subcommand: list or remove")
	}
	fs := a.flags("acquisition " + args[0])
	asJSON := fs.Bool("json", false, "print JSON")
	switch args[0] {
	case "list":
		state := fs.String("state", "", "only acquisitions in this state")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *state != "" {
			known := false
			for _, st := range acquire.States {
				known = known || st == *state
			}
			if !known {
				return fmt.Errorf("unknown --state %q", *state)
			}
		}
		rows, err := a.store.Q().ListAcquisitions(a.ctx)
		if err != nil {
			return err
		}
		out := []acquisitionRow{}
		for i := len(rows) - 1; i >= 0; i-- {
			r := rows[i]
			if *state != "" && r.State != *state {
				continue
			}
			out = append(out, acquisitionRow{ID: r.ID, State: r.State, AID: r.AnidbAid, Ownership: r.Ownership, Protocol: r.Protocol,
				ImportStep: r.ImportStep, Title: r.Title, LastError: r.LastError, UpdatedAt: r.UpdatedAt})
		}
		if *asJSON {
			return a.printJSON(out)
		}
		w := a.table()
		fmt.Fprintln(w, "ID\tSTATE\tAID\tOWNERSHIP\tIMPORT\tUPDATED\tTITLE")
		for _, r := range out {
			fmt.Fprintf(w, "%d\t%s\t%d\t%s\t%s\t%s\t%s\n", r.ID, r.State, r.AID, r.Ownership, r.ImportStep, r.UpdatedAt, r.Title)
		}
		return w.Flush()
	case "remove":
		id := fs.Int64("id", 0, "acquisition ID (required)")
		block := fs.Bool("blocklist", false, "put its release on the blocklist, so that no search takes it again")
		reason := fs.String("reason", "", "why; recorded in the history, the blocklist and the audit")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *id <= 0 {
			return errors.New("acquisition remove needs --id N")
		}
		if len(*reason) > 500 {
			return errors.New("--reason takes at most 500 characters")
		}
		res, err := a.app.RemoveAcquisition(a.ctx, *id, acquire.RemoveOptions{Blocklist: *block, Reason: *reason})
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("there is no acquisition %d", *id)
		}
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(res)
		}
		fmt.Fprintf(a.out, "acquisition %d removed (it was %s)\n", res.ID, res.From)
		if res.Blocklisted {
			fmt.Fprintln(a.out, "  its release is on the blocklist")
		}
		if res.Cancelled {
			fmt.Fprintln(a.out, "  the unfinished job was cancelled at the backend")
		}
		if res.AssetsRetired > 0 {
			fmt.Fprintf(a.out, "  %d imported file(s) left the library\n", res.AssetsRetired)
			switch {
			case res.Republished:
				fmt.Fprintln(a.out, "  the presentations were published without them")
			case res.PublishError != "":
				fmt.Fprintf(a.out, "  the publish failed: %s\n", res.PublishError)
			default:
				fmt.Fprintln(a.out, "  automatic publishing is off: publish to take the links away")
			}
		}
		line := "  content at the backend: " + res.Content
		if res.ContentDetail != "" {
			line += " (" + res.ContentDetail + ")"
		}
		fmt.Fprintln(a.out, line)
		if res.SearchQueued {
			fmt.Fprintln(a.out, "  a search of its monitor is queued; a running server performs it")
		}
		return nil
	}
	return fmt.Errorf("unknown acquisition subcommand %q: list or remove", args[0])
}
