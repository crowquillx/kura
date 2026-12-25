package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/crowquillx/kura/internal/app"
)

// cmdBackup is "kura backup --out FILE": one archive of the database (an
// online snapshot), the dataset files and, when asked, the image cache and
// the secret key. It can run beside a running server.
func (a *env) cmdBackup(args []string) error {
	fs := a.flags("backup")
	out := fs.String("out", "", "file to write the archive to (required); - writes to standard output")
	withImages := fs.Bool("with-images", false, "also archive the image cache (it can be downloaded again)")
	withKey := fs.Bool("with-key", false, "also archive secret.key. Without it the archive holds stored secrets as ciphertext only; with it the archive must be guarded like the data directory")
	asJSON := fs.Bool("json", false, "print the manifest as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return errors.New("backup needs --out FILE")
	}
	opts := app.BackupOptions{WithImages: *withImages, WithKey: *withKey}
	if *out == "-" {
		_, err := a.app.Backup(a.ctx, a.out, opts)
		return err
	}
	path, err := filepath.Abs(*out)
	if err != nil {
		return err
	}
	m, err := a.app.BackupToFile(a.ctx, path, opts)
	if err != nil {
		return err
	}
	if *asJSON {
		return a.printJSON(m)
	}
	var size int64
	for _, f := range m.Files {
		size += f.Size
	}
	fmt.Fprintf(a.out, "backup %s: %d files, %d bytes, schema version %d, images=%v, key=%v\n", path, len(m.Files), size, m.SchemaVersion, m.WithImages, m.WithKey)
	if !m.WithKey {
		fmt.Fprintf(a.out, "  the secret key is not in the archive: keep %s somewhere else, or stored secrets must be entered again after a restore\n", a.app.KeyPath())
	}
	return nil
}

// restore is "kura restore --from FILE [--force]". It runs before the
// application is opened: the data directory must not be in use.
func restore(ctx context.Context, dataDir string, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("kura restore", flag.ContinueOnError)
	fs.SetOutput(errOut)
	from := fs.String("from", "", "archive written by kura backup (required); - reads standard input")
	force := fs.Bool("force", false, "restore into a data directory that is not empty: its database is moved aside (kura.db.replaced-<time>), not deleted")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *from == "" {
		fmt.Fprintln(errOut, "kura: restore needs --from FILE")
		return 2
	}
	var r io.Reader = os.Stdin
	if *from != "-" {
		f, err := os.Open(*from) //kura:allow-content-io reads a backup archive of Kura's own state, named on the command line; never media
		if err != nil {
			fmt.Fprintf(errOut, "kura: %v\n", err)
			return 1
		}
		defer f.Close()
		r = f
	}
	res, err := app.Restore(ctx, dataDir, r, *force)
	if err != nil {
		fmt.Fprintf(errOut, "kura: restore failed, nothing was put in place that was not verified: %v\n", err)
		return 1
	}
	m := res.Manifest
	fmt.Fprintf(out, "restored %d files into %s: backup of %s by Kura %s, schema version %d", len(m.Files), dataDir, m.CreatedAt, m.KuraVersion, m.SchemaVersion)
	if res.SchemaVersion != m.SchemaVersion {
		fmt.Fprintf(out, ", migrated forward to %d", res.SchemaVersion)
	}
	fmt.Fprintln(out)
	for _, name := range res.Replaced {
		fmt.Fprintf(out, "  moved aside: %s\n", name)
	}
	if !m.WithKey {
		fmt.Fprintln(out, "  the archive holds no secret key: put the original secret.key into the data directory before starting Kura, or run `kura secrets reset` and enter the stored secrets again")
	}
	fmt.Fprintln(out, "  the published tree is not part of a backup: on a machine where it does not exist, run `kura library rebuild --presentation NAME`")
	return 0
}

// cmdLibrary is "kura library rebuild --presentation NAME".
func (a *env) cmdLibrary(args []string) error {
	if len(args) == 0 || args[0] != "rebuild" {
		return errors.New("usage: kura library rebuild --presentation NAME")
	}
	fs := a.flags("library rebuild")
	name := fs.String("presentation", "", "presentation name (required)")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *name == "" {
		return errors.New("library rebuild needs --presentation NAME")
	}
	res, err := a.app.RebuildPresentation(a.ctx, *name)
	if err != nil {
		return err
	}
	return a.printPublish("rebuild", res.Presentation, res, false, *asJSON, nil)
}

// cmdSecrets is "kura secrets status | reset".
func (a *env) cmdSecrets(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: kura secrets status | reset --yes")
	}
	fs := a.flags("secrets " + args[0])
	yes := fs.Bool("yes", false, "reset: confirm that the stored secrets, which cannot be read, are to be removed")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "status":
		st := a.app.SecretsStatus()
		if *asJSON {
			return a.printJSON(st)
		}
		fmt.Fprintf(a.out, "secrets: %s\nkey file: %s (key id %s)\n", st.State, st.KeyFile, st.KeyID)
		if st.State != "ok" {
			fmt.Fprintln(a.out, "the key file is not the one this database was sealed with: stored secrets cannot be read. Put the original key file back, or run: kura secrets reset --yes")
		}
		return nil
	case "reset":
		if !*yes {
			return errors.New("secrets reset removes every stored secret (indexer keys, backend secrets, Arr API keys, the media-server key, the AniDB password, stored download links) so that they can be entered again; pass --yes to do it")
		}
		n, err := a.app.ResetSecrets(a.ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(map[string]any{"removed": n})
		}
		fmt.Fprintf(a.out, "secrets reset: %d stored values removed; enter them again (kura settings set …, or the web interface)\n", n)
		return nil
	}
	return fmt.Errorf("unknown secrets subcommand %q", args[0])
}
