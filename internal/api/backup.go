package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/crowquillx/kura/internal/app"
)

// handleListBackups lists the archives in the backups directory and the
// settings that govern the scheduled ones.
func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) error {
	list, err := s.app.ListBackups()
	if err != nil {
		return err
	}
	ctx := r.Context()
	items := make([]M, 0, len(list))
	for _, b := range list {
		items = append(items, M{"name": b.Name, "size": b.Size, "modified_at": b.Modified, "download_url": Prefix + "/backups/" + b.Name})
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items), "schedule_hours": s.app.SettingInt(ctx, app.SettingBackupSchedule),
		"keep": s.app.SettingInt(ctx, app.SettingBackupKeep), "secrets": s.app.SecretsStatus().State,
		// The key file is never in an archive made through the API.
		"with_key": false})
}

// handleCreateBackup queues a backup into the backups directory.
func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		WithImages bool `json:"with_images"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	id, created, err := s.app.EnqueueBackup(r.Context(), in.WithImages)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
}

// handleDownloadBackup streams one archive. The name must be one Kura
// wrote: nothing else in the directory, and nothing outside it, is served.
func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	if !app.ValidBackupName(name) {
		return errNotFound("backup")
	}
	path := filepath.Join(s.app.BackupsDir(), name)
	f, err := os.Open(path) //kura:allow-content-io serves a backup archive of Kura's own state from its backups directory to the signed-in administrator; never media
	if err != nil {
		return errNotFound("backup")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errNotFound("backup")
	}
	h := w.Header()
	h.Set("Content-Type", "application/x-tar")
	h.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	// A large archive over a slow line: the deadline moves with the data.
	rc := http.NewResponseController(w)
	buf := make([]byte, 256<<10)
	for {
		_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))
		n, rerr := f.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return nil // the client went away
			}
		}
		if rerr != nil {
			// The end of the file, or an error after the headers are sent:
			// then the short body tells the client.
			return nil
		}
	}
}
