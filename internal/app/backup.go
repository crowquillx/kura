package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/crowquillx/kura/internal/backup"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/worker"
)

// Backup settings and the job kind.
const (
	SettingBackupSchedule = "backup.schedule_hours"
	SettingBackupKeep     = "backup.keep"
	KindBackup            = "backup"
)

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: SettingBackupSchedule, Type: "int", Default: 24, Min: 0, Max: 8760,
			Description: "Hours between scheduled backups of the database and the dataset files into <data>/backups. 0 disables them."},
		SettingDef{Key: SettingBackupKeep, Type: "int", Default: 7, Min: 1, Max: 3650,
			Description: "How many scheduled backups are kept; older ones are deleted after a new one was written."},
	)
}

// Version is the build's version, recorded in a backup's manifest. The
// command line sets it.
var Version = "dev"

// BackupOptions selects what a backup holds beyond the database and the
// dataset files.
type BackupOptions struct {
	// WithImages adds the image cache, which can be downloaded again.
	WithImages bool
	// WithKey adds secret.key. Without it the archive holds the secrets of
	// the database as ciphertext only; with it the archive is as sensitive
	// as the data directory itself.
	WithKey bool
}

// BackupInfo describes one archive in the backups directory.
type BackupInfo struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified_at"`
}

// backupName matches the archives Kura writes into its backups directory.
// Nothing else in that directory is listed, served or deleted.
var backupName = regexp.MustCompile(`^kura-\d{8}T\d{6}Z(-images)?\.tar$`)

// ValidBackupName reports whether name is an archive Kura wrote.
func ValidBackupName(name string) bool { return backupName.MatchString(name) }

// BackupsDir is the directory scheduled and requested backups are written
// to.
func (a *App) BackupsDir() string { return filepath.Join(a.DataDir, "backups") }

func randomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Backup streams an archive of Kura's state to w: a consistent snapshot of
// the database taken online with VACUUM INTO, the raw dataset files, and
// what the options add. It reads files of the data directory only.
func (a *App) Backup(ctx context.Context, w io.Writer, o BackupOptions) (backup.Manifest, error) {
	var m backup.Manifest
	dir := a.BackupsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return m, err
	}
	snap := filepath.Join(dir, ".snapshot-"+randomSuffix()+".db")
	defer os.Remove(snap)
	if err := a.Store.SnapshotInto(ctx, snap); err != nil {
		return m, err
	}
	if err := os.Chmod(snap, 0o600); err != nil {
		return m, err
	}
	sources := []backup.Source{{Path: backup.DatabaseName, From: snap}}
	trees := [][2]string{{filepath.Join(a.DataDir, "datasets"), "datasets"}}
	if o.WithImages {
		trees = append(trees, [2]string{filepath.Join(a.DataDir, "images"), "images"}, [2]string{filepath.Join(a.DataDir, "anidb", "images"), "anidb/images"})
	}
	for _, t := range trees {
		list, err := backup.Tree(t[0], t[1])
		if err != nil {
			return m, fmt.Errorf("backup: list %s: %w", t[1], err)
		}
		sources = append(sources, list...)
	}
	if o.WithKey {
		key := a.KeyPath()
		if _, err := os.Lstat(key); err != nil {
			return m, fmt.Errorf("backup: --with-key: %w", err)
		}
		sources = append(sources, backup.Source{Path: backup.KeyName, From: key})
	}
	schema, err := a.Store.SchemaVersion(ctx)
	if err != nil {
		return m, err
	}
	return backup.Write(w, backup.Manifest{CreatedAt: a.Store.Now(), KuraVersion: Version, SchemaVersion: schema, WithImages: o.WithImages, WithKey: o.WithKey}, sources)
}

// BackupToFile writes a backup to path. The archive appears under its name
// only when it is complete: it is written beside it and renamed.
func (a *App) BackupToFile(ctx context.Context, path string, o BackupOptions) (backup.Manifest, error) {
	var m backup.Manifest
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return m, err
	}
	tmp := path + ".partial-" + randomSuffix()
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //kura:allow-content-io writes a backup archive of Kura's own state to a path the operator chose or to the backups directory
	if err != nil {
		return m, err
	}
	m, err = a.Backup(ctx, f, o)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return m, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return m, err
	}
	return m, a.Store.Emit(ctx, a.Store.Q(), "backup.created", map[string]any{"name": filepath.Base(path), "files": len(m.Files), "with_images": o.WithImages, "with_key": o.WithKey})
}

// ListBackups lists the archives in the backups directory, newest first.
func (a *App) ListBackups() ([]BackupInfo, error) {
	entries, err := os.ReadDir(a.BackupsDir())
	if errors.Is(err, os.ErrNotExist) {
		return []BackupInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []BackupInfo{}
	for _, e := range entries {
		if !e.Type().IsRegular() || !ValidBackupName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, BackupInfo{Name: e.Name(), Size: info.Size(), Modified: store.FormatTime(info.ModTime())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

// BackupJobResult is the stored result of a backup job.
type BackupJobResult struct {
	Name          string   `json:"name"`
	Size          int64    `json:"size"`
	Files         int      `json:"files"`
	SchemaVersion int      `json:"schema_version"`
	WithImages    bool     `json:"with_images"`
	Pruned        []string `json:"pruned"`
	Keep          int64    `json:"keep"`
}

type backupPayload struct {
	WithImages bool `json:"with_images,omitempty"`
}

// EnqueueBackup queues a backup into the backups directory. The key file is
// never part of it: an archive with the key is made on the command line
// only, by someone who can read the data directory anyway.
func (a *App) EnqueueBackup(ctx context.Context, withImages bool) (int64, bool, error) {
	return a.enqueue(ctx, KindBackup, KindBackup, backupPayload{WithImages: withImages}, store.EnqueueOptions{})
}

func (a *App) runBackup(ctx context.Context, j worker.Job) (any, error) {
	var p backupPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	return a.BackupNow(ctx, p.WithImages)
}

// BackupNow writes one archive into the backups directory and applies the
// retention: of the archives Kura wrote there, the newest backup.keep stay.
func (a *App) BackupNow(ctx context.Context, withImages bool) (BackupJobResult, error) {
	res := BackupJobResult{WithImages: withImages, Pruned: []string{}, Keep: a.SettingInt(ctx, SettingBackupKeep)}
	res.Name = "kura-" + a.Store.Clock().UTC().Format("20060102T150405Z")
	if withImages {
		res.Name += "-images"
	}
	res.Name += ".tar"
	path := filepath.Join(a.BackupsDir(), res.Name)
	m, err := a.BackupToFile(ctx, path, BackupOptions{WithImages: withImages})
	if err != nil {
		return res, err
	}
	res.Files, res.SchemaVersion = len(m.Files), m.SchemaVersion
	if info, err := os.Lstat(path); err == nil {
		res.Size = info.Size()
	}
	list, err := a.ListBackups()
	if err != nil {
		return res, err
	}
	if res.Keep < 1 {
		res.Keep = 1
	}
	for i, b := range list { // newest first
		if int64(i) < res.Keep || b.Name == res.Name {
			continue
		}
		// Only names Kura wrote, only inside its own backups directory.
		if err := os.Remove(filepath.Join(a.BackupsDir(), b.Name)); err != nil {
			a.Log.Warn("old backup not removed", "name", b.Name, "error", err)
			continue
		}
		res.Pruned = append(res.Pruned, b.Name)
	}
	return res, nil
}

func (a *App) backupSchedules(ctx context.Context) []worker.Schedule {
	if h := a.SettingInt(ctx, SettingBackupSchedule); h > 0 {
		return []worker.Schedule{{Kind: KindBackup, DedupeKey: KindBackup, Payload: backupPayload{}, Every: time.Duration(h) * time.Hour}}
	}
	return nil
}

// ErrDataDirNotEmpty reports a restore into a data directory that already
// holds something, without the force flag.
var ErrDataDirNotEmpty = errors.New("the data directory is not empty; a restore replaces its database (pass --force to do that)")

// RestoreResult describes a finished restore.
type RestoreResult struct {
	Manifest backup.Manifest `json:"manifest"`
	// SchemaVersion is the version after the migrations ran forward.
	SchemaVersion int `json:"schema_version"`
	// Replaced lists what was in the data directory and was moved aside.
	Replaced []string `json:"replaced"`
}

// Restore puts a backup into a data directory. It refuses a directory that
// is not empty unless force is set; then the database that is there (with
// its WAL files) and a key file the archive replaces are moved aside under
// a ".replaced-<time>" name, never deleted. The archive is extracted into a
// staging directory inside the data directory and verified against its
// manifest before anything is put in place, and the migrations then run
// forward. No server may be running on the data directory.
func Restore(ctx context.Context, dataDir string, r io.Reader, force bool) (RestoreResult, error) {
	res := RestoreResult{Replaced: []string{}}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return res, err
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return res, err
	}
	if len(entries) > 0 && !force {
		return res, ErrDataDirNotEmpty
	}
	stage := filepath.Join(dataDir, ".restore-"+randomSuffix())
	defer os.RemoveAll(stage)
	m, err := backup.Extract(r, stage)
	if err != nil {
		return res, err
	}
	res.Manifest = m
	latest, err := store.LatestVersion()
	if err != nil {
		return res, err
	}
	if m.SchemaVersion > latest {
		return res, fmt.Errorf("the backup is at schema version %d (Kura %s); this build knows only %d and cannot read it", m.SchemaVersion, m.KuraVersion, latest)
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	aside := func(name string) error {
		p := filepath.Join(dataDir, name)
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		res.Replaced = append(res.Replaced, name)
		return os.Rename(p, p+".replaced-"+stamp)
	}
	// The WAL of the old database must never meet the new one.
	for _, name := range []string{backup.DatabaseName, backup.DatabaseName + "-wal", backup.DatabaseName + "-shm"} {
		if err := aside(name); err != nil {
			return res, err
		}
	}
	for _, f := range m.Files {
		if f.Path == backup.KeyName {
			if err := aside(backup.KeyName); err != nil {
				return res, err
			}
		}
		dst := filepath.Join(dataDir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return res, err
		}
		if err := os.Rename(filepath.Join(stage, filepath.FromSlash(f.Path)), dst); err != nil {
			return res, err
		}
	}
	st, err := store.Open(ctx, filepath.Join(dataDir, backup.DatabaseName))
	if err != nil {
		return res, fmt.Errorf("the restored database does not open: %w", err)
	}
	defer st.Close()
	if res.SchemaVersion, err = st.SchemaVersion(ctx); err != nil {
		return res, err
	}
	// Nothing is written to the restored database here, not even an event:
	// what comes back is exactly what was backed up, plus the migrations.
	return res, nil
}

// RebuildPresentation re-creates the published tree of a presentation from
// the database on an empty root: after a restore onto a machine where the
// tree does not exist. The records of what Kura published describe a tree
// that is not there, so they are dropped and the presentation is published
// again; the stored show folders, season numbers and file-name titles make
// the new tree the same as the old one. It refuses a root that holds
// anything, because dropping the records of a tree that does exist would
// turn Kura's own links into entries it no longer knows.
func (a *App) RebuildPresentation(ctx context.Context, name string) (PublishOutcome, error) {
	pres, err := a.PresentationByName(ctx, name)
	if err != nil {
		return PublishOutcome{}, err
	}
	if err := os.MkdirAll(pres.RootPath, 0o755); err != nil {
		return PublishOutcome{}, err
	}
	entries, err := a.realFS.ReadDir(ctx, pres.RootPath)
	if err != nil {
		return PublishOutcome{}, err
	}
	if len(entries) > 0 {
		return PublishOutcome{}, fmt.Errorf("the root of presentation %q holds %d entries; a rebuild needs an empty root (use publish for a tree that exists)", name, len(entries))
	}
	q := a.Store.Q()
	l := a.pubLock(pres.ID)
	l.Lock()
	var dropped int64
	err = func() error {
		defer l.Unlock()
		if n, err := q.DeletePublishJournalOf(ctx, pres.ID); err != nil {
			return err
		} else if n > 0 {
			a.Log.Info("dropped the publish journal of a tree that is gone", "presentation", name, "entries", n)
		}
		for _, del := range []func(context.Context, int64) (int64, error){q.DeletePublishedLinksOf, q.DeletePublishedFilesOf, q.DeletePublishedDirsOf} {
			n, err := del(ctx, pres.ID)
			if err != nil {
				return err
			}
			dropped += n
		}
		return nil
	}()
	if err != nil {
		return PublishOutcome{}, err
	}
	out, err := a.Publish(ctx, pres, PublishOptions{Force: true})
	if err != nil {
		return out, err
	}
	return out, a.Store.Emit(ctx, q, "publish.rebuilt", map[string]any{"presentation": name, "records_dropped": dropped, "result": out.Result.Counts})
}
