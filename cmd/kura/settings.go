package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/crowquillx/kura/internal/app"
)

const settingsUsage = `usage: kura settings list [--json] [--modified]
       kura settings get KEY [--json]
       kura settings set KEY VALUE [--json] | kura settings set KEY --value-file PATH [--json]   (PATH - reads standard input)
       kura settings unset KEY [--json]

Keys are the typed settings of GET /api/v1/settings, and the fields of the media
server, AniDB and SeaDex configurations as media_server.FIELD, anidb.FIELD and
seadex.FIELD. A value is JSON, or plain text for a string. Secrets
(media_server.api_key, anidb.password) are write-only: they are never printed.`

// cmdSettings is "kura settings …": the same typed, validated settings the
// API offers, so that a deployment can be configured before a web account
// exists. It writes the database of the data directory directly; a running
// server reads settings when it uses them, so a change takes effect without
// a restart (schedules follow within a minute).
func (a *env) cmdSettings(args []string) error {
	if len(args) == 0 {
		return errors.New(settingsUsage)
	}
	fs := a.flags("settings " + args[0])
	asJSON := fs.Bool("json", false, "print JSON")
	modified := fs.Bool("modified", false, "list: only settings that differ from their default or were stored")
	valueFile := fs.String("value-file", "", "set: read the value from this file instead of the command line; - reads standard input. Use it for secrets, which should not be in a shell history")
	// Flags may follow the key: "settings set KEY --value-file -".
	var pos []string
	rest := args[1:]
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	ctx := a.ctx
	show := func(e app.SettingEntry) string {
		if e.Secret {
			return setOrNot(e.IsSet)
		}
		b, _ := json.Marshal(e.Value)
		return string(b)
	}
	switch args[0] {
	case "list":
		if len(pos) != 0 {
			return errors.New(settingsUsage)
		}
		all, err := a.app.SettingEntries(ctx)
		if err != nil {
			return err
		}
		if *modified {
			kept := all[:0]
			for _, e := range all {
				if e.Modified {
					kept = append(kept, e)
				}
			}
			all = kept
		}
		if *asJSON {
			return a.printJSON(all)
		}
		w := a.table()
		fmt.Fprintln(w, "KEY\tVALUE\tTYPE\tSTORED")
		for _, e := range all {
			typ := e.Type
			if len(e.Options) > 0 {
				typ += " (" + strings.Join(e.Options, "|") + ")"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%v\n", e.Key, show(e), typ, e.Modified)
		}
		return w.Flush()
	case "get":
		if len(pos) != 1 {
			return errors.New(settingsUsage)
		}
		e, err := a.app.SettingEntryOf(ctx, pos[0])
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(e)
		}
		fmt.Fprintln(a.out, show(e))
		return nil
	case "set":
		var value string
		switch {
		case *valueFile != "" && len(pos) == 1:
			var b []byte
			var err error
			if *valueFile == "-" {
				b, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<20)) //kura:allow-content-io reads a setting value from standard input, never media
			} else {
				b, err = os.ReadFile(*valueFile) //kura:allow-content-io reads a setting value from a file named on the command line, never media
			}
			if err != nil {
				return err
			}
			value = strings.TrimRight(string(b), "\r\n")
		case *valueFile == "" && len(pos) == 2:
			value = pos[1]
		default:
			return errors.New(settingsUsage)
		}
		if err := a.app.SetSettingText(ctx, pos[0], value); err != nil {
			return err
		}
		e, err := a.app.SettingEntryOf(ctx, pos[0])
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(e)
		}
		fmt.Fprintf(a.out, "%s = %s\n", e.Key, show(e))
		return nil
	case "unset":
		if len(pos) != 1 {
			return errors.New(settingsUsage)
		}
		if err := a.app.UnsetSetting(ctx, pos[0]); err != nil {
			return err
		}
		e, err := a.app.SettingEntryOf(ctx, pos[0])
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(e)
		}
		fmt.Fprintf(a.out, "%s = %s\n", e.Key, show(e))
		return nil
	}
	return errors.New(settingsUsage)
}
