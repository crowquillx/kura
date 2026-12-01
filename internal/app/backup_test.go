package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/store"
)

// stateHash renders every state table.
func stateHash(t *testing.T, a *App) string {
	t.Helper()
	d, err := a.Store.Dump(context.Background(), store.StateTables...)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// treeOf reads a published tree: every link with its target, every regular
// file with its bytes, every directory.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[rel] = "link:" + target
		case d.IsDir():
			out[rel] = "dir"
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = "file:" + string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func emptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

// TestBackupRestoreRebuild: an installation with an imported, published
// acquisition is backed up; the data directory is wiped and restored, and
// the state is identical; the published tree is wiped and rebuilt, and it
// is identical, links and sidecars alike.
func TestBackupRestoreRebuild(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, false)
	r.must(err)
	r.must(r.drive())
	if a, _ := r.a.Store.Q().GetAcquisition(ctx, rep.Grabbed[0]); a.State != acquire.StAvailable {
		t.Fatalf("acquisition %s", a.State)
	}
	// A restart seals the secrets the rig stored in clear.
	r.restart()
	tree := treeOf(t, r.pub)
	links, files := 0, 0
	for _, v := range tree {
		switch {
		case strings.HasPrefix(v, "link:"):
			links++
		case strings.HasPrefix(v, "file:"):
			files++
		}
	}
	if links == 0 || files == 0 {
		t.Fatalf("the tree holds %d links and %d sidecars", links, files)
	}
	keyBytes, err := os.ReadFile(r.a.KeyPath())
	r.must(err)

	out := t.TempDir()
	plain, withKey := filepath.Join(out, "plain.tar"), filepath.Join(out, "with-key.tar")
	m, err := r.a.BackupToFile(ctx, plain, BackupOptions{})
	r.must(err)
	// The state the second archive holds: everything up to its snapshot,
	// which includes the event of the first backup and not its own.
	before := stateHash(t, r.a)
	mk, err := r.a.BackupToFile(ctx, withKey, BackupOptions{WithKey: true, WithImages: true})
	r.must(err)
	names := func(files []string) string { return strings.Join(files, ",") }
	var plainFiles, keyFiles []string
	for _, f := range m.Files {
		plainFiles = append(plainFiles, f.Path)
	}
	for _, f := range mk.Files {
		keyFiles = append(keyFiles, f.Path)
	}
	if m.WithKey || strings.Contains(names(plainFiles), "secret.key") || !strings.Contains(names(plainFiles), "kura.db") || !strings.Contains(names(plainFiles), "datasets/") ||
		!mk.WithKey || !strings.Contains(names(keyFiles), "secret.key") || m.SchemaVersion == 0 || m.KuraVersion == "" {
		t.Fatalf("manifests: %v / %v", plainFiles, keyFiles)
	}
	// Neither archive holds a stored secret in clear, and the one without
	// the key does not hold the key.
	for _, path := range []string{plain, withKey} {
		raw, err := os.ReadFile(path)
		r.must(err)
		for _, secret := range []string{acqToken, acqKey, "magnet:?xt="} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Errorf("%s holds %q in clear", filepath.Base(path), secret)
			}
		}
		if hasKey := bytes.Contains(raw, bytes.TrimSpace(keyBytes)); hasKey != (path == withKey) {
			t.Errorf("%s: key present = %v", filepath.Base(path), hasKey)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(r.a.BackupsDir(), ".snapshot-*")); len(left) != 0 {
		t.Errorf("snapshot files were left behind: %v", left)
	}

	// --- Wipe the data directory and restore. ---
	r.must(r.a.Close())
	if _, err := Restore(ctx, r.dir, mustOpen(t, withKey), false); !errors.Is(err, ErrDataDirNotEmpty) {
		t.Fatalf("restore into a directory in use: %v", err)
	}
	emptyDir(t, r.dir)
	res, err := Restore(ctx, r.dir, mustOpen(t, withKey), false)
	r.must(err)
	if res.SchemaVersion != m.SchemaVersion || len(res.Replaced) != 0 {
		t.Fatalf("restore: %+v", res)
	}
	r.open()
	if after := stateHash(t, r.a); after != before {
		t.Fatal("the restored state differs from the state that was backed up")
	}
	if st := r.a.SecretsStatus(); st.State != "ok" {
		t.Fatalf("secrets after a restore with the key: %+v", st)
	}
	row, err := r.a.Store.Q().GetBackend(ctx, 1)
	r.must(err)
	if _, cfg, err := r.a.BackendAdapter(ctx, row); err != nil || cfg.Secret != acqToken {
		t.Fatalf("the backend secret after the restore: %v", err)
	}

	// --- Wipe the published tree and rebuild it from the database. ---
	if _, err := r.a.RebuildPresentation(ctx, "anime"); err == nil {
		t.Fatal("a rebuild over a tree that exists was not refused")
	}
	emptyDir(t, r.pub)
	outc, err := r.a.RebuildPresentation(ctx, "anime")
	r.must(err)
	if outc.Result.Counts.Failed != 0 {
		t.Fatalf("rebuild: %+v", outc.Result.Counts)
	}
	rebuilt := treeOf(t, r.pub)
	if len(rebuilt) != len(tree) {
		t.Fatalf("the rebuilt tree has %d entries, the original %d", len(rebuilt), len(tree))
	}
	for p, v := range tree {
		if rebuilt[p] != v {
			t.Errorf("%s differs after the rebuild:\n was %q\n now %q", p, v, rebuilt[p])
		}
	}
	// And the tree is Kura's again: the next publish has nothing to do.
	again, err := r.a.Publish(ctx, outc.Presentation, PublishOptions{})
	r.must(err)
	if len(again.Plan.Ops) != 0 || len(again.Plan.Foreign) != 0 {
		t.Errorf("a publish after the rebuild planned %d operations, %d foreign entries", len(again.Plan.Ops), len(again.Plan.Foreign))
	}

	// --- Restore without the key: the secrets are locked, not lost. ---
	r.must(r.a.Close())
	res, err = Restore(ctx, r.dir, mustOpen(t, plain), true)
	r.must(err)
	if len(res.Replaced) == 0 || res.Replaced[0] != "kura.db" {
		t.Errorf("a forced restore must move the old database aside: %v", res.Replaced)
	}
	r.must(os.Remove(filepath.Join(r.dir, "secret.key"))) // as on a new machine
	r.open()
	if st := r.a.SecretsStatus(); st.State != "locked" {
		t.Fatalf("secrets with another key file: %+v", st)
	}
	if _, cfg, _ := r.a.BackendAdapter(ctx, row); cfg.Secret != "" {
		t.Error("a secret was read with the wrong key")
	}
	if _, err := r.a.SealSecret(UseBackendSecret, "new"); !errors.Is(err, ErrSecretsLocked) {
		t.Errorf("sealing while locked: %v", err)
	}
	// The original key file comes back: everything reads again.
	r.must(r.a.Close())
	r.must(os.WriteFile(filepath.Join(r.dir, "secret.key"), keyBytes, 0o600))
	r.open()
	if _, cfg, _ := r.a.BackendAdapter(ctx, row); r.a.SecretsStatus().State != "ok" || cfg.Secret != acqToken {
		t.Fatal("the original key file did not unlock the secrets")
	}
	// Or the operator gives up on them: reset, and enter them again.
	r.must(r.a.Close())
	r.must(os.Remove(filepath.Join(r.dir, "secret.key")))
	r.open()
	n, err := r.a.ResetSecrets(ctx)
	r.must(err)
	row, _ = r.a.Store.Q().GetBackend(ctx, 1)
	if n < 3 || r.a.SecretsStatus().State != "ok" || row.Secret != "" {
		t.Fatalf("reset: %d values, state %s, backend secret %q", n, r.a.SecretsStatus().State, row.Secret)
	}
	if sealed, err := r.a.SealSecret(UseBackendSecret, "new-secret"); err != nil || r.a.OpenSecret(UseBackendSecret, sealed) != "new-secret" {
		t.Errorf("sealing after the reset: %v", err)
	}
}

func mustOpen(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// TestScheduledBackupRetention: the job writes into the backups directory,
// keeps the newest backup.keep archives it wrote, and leaves every other
// file alone.
func TestScheduledBackupRetention(t *testing.T) {
	a := open(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	a.Store.Clock = func() time.Time { return now }
	plan, err := a.Schedules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range plan {
		found = found || (s.Kind == KindBackup && s.Every == 24*time.Hour)
	}
	if !found {
		t.Fatalf("no backup is scheduled by default: %+v", plan)
	}
	if invalid, err := a.SetSettings(ctx, map[string]jsonRaw{SettingBackupKeep: jsonRaw("2")}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	if err := os.MkdirAll(a.BackupsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(a.BackupsDir(), "kura-notes.txt")
	if err := os.WriteFile(foreign, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	var last BackupJobResult
	for i := 0; i < 4; i++ {
		if last, err = a.BackupNow(ctx, false); err != nil {
			t.Fatal(err)
		}
		now = now.Add(24 * time.Hour)
	}
	list, err := a.ListBackups()
	if err != nil || len(list) != 2 || list[0].Name != last.Name || list[0].Name != "kura-20261204T030000Z.tar" || list[1].Name != "kura-20261203T030000Z.tar" {
		t.Fatalf("backups kept: %+v %v", list, err)
	}
	if len(last.Pruned) != 1 || last.Pruned[0] != "kura-20261202T030000Z.tar" || last.Files == 0 || last.Size == 0 {
		t.Errorf("last result: %+v", last)
	}
	if _, err := os.Lstat(foreign); err != nil {
		t.Error("a file Kura did not write was removed from the backups directory")
	}
	for _, name := range []string{"kura-20261204T030000Z.tar", "kura-20261204T030000Z-images.tar"} {
		if !ValidBackupName(name) {
			t.Errorf("%s is not accepted", name)
		}
	}
	for _, name := range []string{"../kura.db", "kura.db", "kura-20261204T030000Z.tar.partial-ab", "x.tar", "kura-20261204T030000Z.tar/..", ""} {
		if ValidBackupName(name) {
			t.Errorf("%q is accepted as a backup name", name)
		}
	}
	// Switched off: nothing is scheduled.
	if invalid, err := a.SetSettings(ctx, map[string]jsonRaw{SettingBackupSchedule: jsonRaw("0")}); err != nil || len(invalid) != 0 {
		t.Fatal(invalid, err)
	}
	plan, _ = a.Schedules(ctx)
	for _, s := range plan {
		if s.Kind == KindBackup {
			t.Error("a backup is scheduled although the setting is 0")
		}
	}
}

type jsonRaw = json.RawMessage
