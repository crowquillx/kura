package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

func rootDTO(r db.StorageRoot) M {
	return M{"id": r.ID, "name": r.Name, "kind": r.Kind, "path": r.Path, "media_path": r.MediaPath, "managed": r.Managed != 0, "sentinel": r.Sentinel,
		"allow_same_device": r.AllowSameDevice != 0, "last_scan_at": nullStr(r.LastScanAt), "created_at": r.CreatedAt}
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)

// checkPath validates a directory path given by a client: absolute, clean,
// not the filesystem root.
func checkPath(p string) string {
	switch {
	case p == "":
		return "required"
	case len(p) > 4096 || strings.ContainsRune(p, 0):
		return "not a valid path"
	case !path.IsAbs(p):
		return "must be absolute"
	case path.Clean(p) != p:
		return "must be clean: no trailing slash, no . or .. component, no doubled slash"
	case p == "/":
		return "must not be the filesystem root"
	}
	return ""
}

// mustBeDir checks through a metadata-only filesystem that a path is an
// existing directory.
func mustBeDir(ctx context.Context, fsys fsmeta.FS, p string) string {
	info, err := fsys.Stat(ctx, p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "does not exist"
	case err != nil:
		return "cannot be inspected: " + err.Error()
	case info.Type != fsmeta.TypeDir:
		return "is not a directory"
	}
	return ""
}

func (s *Server) rootByID(r *http.Request) (db.StorageRoot, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return db.StorageRoot{}, err
	}
	root, err := s.app.Store.Q().GetStorageRoot(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return root, errNotFound("storage root")
	}
	return root, err
}

func (s *Server) handleListRoots(w http.ResponseWriter, r *http.Request) error {
	roots, err := s.app.Store.R().ListStorageRoots(r.Context())
	if err != nil {
		return err
	}
	items := make([]M, 0, len(roots))
	for _, root := range roots {
		items = append(items, rootDTO(root))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}

type rootInput struct {
	Name            *string `json:"name"`
	Kind            *string `json:"kind"`
	Path            *string `json:"path"`
	MediaPath       *string `json:"media_path"`
	Sentinel        *string `json:"sentinel"`
	AllowSameDevice *bool   `json:"allow_same_device"`
}

// validateRoot checks the merged values of a root and that no other root
// has its name or path.
func (s *Server) validateRoot(ctx context.Context, root db.StorageRoot, pathChanged bool) error {
	fields := map[string]string{}
	if !nameRe.MatchString(root.Name) {
		fields["name"] = "1 to 64 characters: letters, digits, space, . _ -; starting with a letter or digit"
	}
	if root.Kind != "library" && root.Kind != "mount" && root.Kind != importer.RootReference {
		fields["kind"] = "one of library, mount, reference"
	}
	if msg := checkPath(root.Path); msg != "" {
		fields["path"] = msg
	}
	if msg := checkPath(root.MediaPath); msg != "" {
		fields["media_path"] = msg
	}
	if sen := root.Sentinel; sen != "" && (path.IsAbs(sen) || path.Clean(sen) != sen || sen == "." || strings.HasPrefix(sen, "..") || len(sen) > 1024) {
		fields["sentinel"] = "a clean relative path inside the root"
	}
	if root.Kind != "mount" && root.Sentinel != "" {
		fields["sentinel"] = "only a mount has a sentinel"
	}
	if len(fields) == 0 && pathChanged {
		fsys, err := s.app.FS()
		if err != nil {
			return err
		}
		if msg := mustBeDir(ctx, fsys, root.Path); msg != "" {
			fields["path"] = msg
		}
	}
	others, err := s.app.Store.Q().ListStorageRoots(ctx)
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.ID == root.ID {
			continue
		}
		if strings.EqualFold(o.Name, root.Name) {
			fields["name"] = "another storage root has this name"
		}
		if o.Path == root.Path {
			fields["path"] = "another storage root has this path"
		}
	}
	// A storage root that overlaps a presentation root would make the
	// publisher write inside a storage root, or links point into the
	// published tree: refused here as well as by the publisher.
	presentations, err := s.app.Store.Q().ListPresentations(ctx)
	if err != nil {
		return err
	}
	for _, p := range presentations {
		if field, why := app.RootOverlap(p.RootPath, root); why != "" {
			fields[field] = fmt.Sprintf("overlaps presentation %q: %s", p.Name, why)
		}
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	return nil
}

func (s *Server) handleCreateRoot(w http.ResponseWriter, r *http.Request) error {
	var in rootInput
	if err := decode(r, &in); err != nil {
		return err
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	root := db.StorageRoot{Name: str(in.Name), Kind: str(in.Kind), Path: str(in.Path), MediaPath: str(in.MediaPath), Sentinel: str(in.Sentinel)}
	if root.MediaPath == "" {
		root.MediaPath = root.Path
	}
	if in.AllowSameDevice != nil {
		root.AllowSameDevice = store.Bool(*in.AllowSameDevice)
	}
	ctx, st := r.Context(), s.app.Store
	if err := s.validateRoot(ctx, root, true); err != nil {
		return err
	}
	err := st.Tx(ctx, func(q *db.Queries) error {
		id, err := q.InsertStorageRoot(ctx, db.InsertStorageRootParams{Name: root.Name, Kind: root.Kind, Path: root.Path, MediaPath: root.MediaPath,
			Sentinel: root.Sentinel, AllowSameDevice: root.AllowSameDevice, CreatedAt: st.Now()})
		if err != nil {
			return err
		}
		root.ID = id
		return st.Emit(ctx, q, "storage_root.created", M{"root_id": id, "name": root.Name, "kind": root.Kind})
	})
	if err != nil {
		return err
	}
	s.app.RootsChanged(ctx)
	created, err := st.Q().GetStorageRoot(ctx, root.ID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, rootDTO(created))
}

func (s *Server) handleUpdateRoot(w http.ResponseWriter, r *http.Request) error {
	root, err := s.rootByID(r)
	if err != nil {
		return err
	}
	var in rootInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Kind != nil && *in.Kind != root.Kind {
		return errField("kind", "the kind of a storage root cannot be changed")
	}
	before := root
	if in.Name != nil {
		root.Name = *in.Name
	}
	if in.Path != nil {
		root.Path = *in.Path
	}
	if in.MediaPath != nil {
		root.MediaPath = *in.MediaPath
	}
	if in.Sentinel != nil {
		root.Sentinel = *in.Sentinel
	}
	if in.AllowSameDevice != nil {
		root.AllowSameDevice = store.Bool(*in.AllowSameDevice)
	}
	ctx, st := r.Context(), s.app.Store
	if err := s.validateRoot(ctx, root, root.Path != before.Path); err != nil {
		return err
	}
	err = st.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpdateStorageRootFull(ctx, db.UpdateStorageRootFullParams{Name: root.Name, Path: root.Path, MediaPath: root.MediaPath,
			Sentinel: root.Sentinel, AllowSameDevice: root.AllowSameDevice, ID: root.ID}); err != nil {
			return err
		}
		return st.Emit(ctx, q, "storage_root.updated", M{"root_id": root.ID, "name": root.Name})
	})
	if err != nil {
		return err
	}
	s.app.RootsChanged(ctx)
	return writeJSON(w, http.StatusOK, rootDTO(root))
}

// handleDeleteRoot removes a root that nothing refers to. Kura never deletes
// asset rows, so a root that has been scanned stays.
func (s *Server) handleDeleteRoot(w http.ResponseWriter, r *http.Request) error {
	root, err := s.rootByID(r)
	if err != nil {
		return err
	}
	ctx, st := r.Context(), s.app.Store
	err = st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountAssetsInRoot(ctx, root.ID)
		if err != nil {
			return err
		}
		if n > 0 {
			return errConflict("root_in_use", "assets, source links or I/O records refer to this storage root; it cannot be deleted")
		}
		if _, err := q.DeleteStorageRoot(ctx, root.ID); err != nil {
			return err
		}
		return st.Emit(ctx, q, "storage_root.deleted", M{"root_id": root.ID, "name": root.Name})
	})
	if err != nil {
		return err
	}
	s.app.RootsChanged(ctx)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleTestRoot runs the mount probe now and reports what it saw: the
// verdict, the reason, and a bounded sample of the root's entries. Only
// metadata calls are made.
func (s *Server) handleTestRoot(w http.ResponseWriter, r *http.Request) error {
	root, err := s.rootByID(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	out := rootDTO(root)
	pr := s.app.ProbeRoot(ctx, root)
	for k, v := range healthDTO(pr) {
		out[k] = v
	}
	saw := M{"exists": false, "is_directory": false, "is_mountpoint": nil, "entries": 0, "sample": []M{}, "sentinel_present": nil}
	fsys, err := s.app.RootFS(root.ID)
	if err != nil {
		return err
	}
	if info, err := fsys.Stat(ctx, root.Path); err == nil {
		saw["exists"], saw["is_directory"] = true, info.Type == fsmeta.TypeDir
		if parent, err := fsys.Stat(ctx, path.Dir(root.Path)); err == nil {
			saw["is_mountpoint"] = parent.Dev != info.Dev
		}
		if entries, err := fsys.ReadDir(ctx, root.Path); err == nil {
			saw["entries"] = len(entries)
			sample := []M{}
			for _, e := range entries[:min(len(entries), 10)] {
				sample = append(sample, M{"name": e.Name, "type": e.Type.String()})
			}
			saw["sample"] = sample
		}
		if root.Sentinel != "" {
			_, err := fsys.Stat(ctx, path.Join(root.Path, root.Sentinel))
			saw["sentinel_present"] = err == nil
		}
	}
	out["saw"] = saw
	out["checked_at"] = s.app.Store.Now()
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRootHealth(w http.ResponseWriter, r *http.Request) error {
	root, err := s.rootByID(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	out := M{"id": root.ID, "name": root.Name, "kind": root.Kind, "last_scan_at": nullStr(root.LastScanAt), "checked_at": s.app.Store.Now()}
	for k, v := range healthDTO(s.app.ProbeRoot(ctx, root)) {
		out[k] = v
	}
	rows, err := s.app.Store.ReadDB().QueryContext(ctx, `SELECT state, COUNT(*) FROM media_assets WHERE storage_root_id = ? GROUP BY state`, root.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	states := M{}
	for rows.Next() {
		var st string
		var n int64
		if err := rows.Scan(&st, &n); err != nil {
			return err
		}
		states[st] = n
	}
	out["assets_by_state"] = states
	if root.Kind == importer.RootReference {
		n, err := s.app.Store.R().CountReferenceEntriesOfRoot(ctx, root.ID)
		if err != nil {
			return err
		}
		out["reference_entries"] = n
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleScanRoot(w http.ResponseWriter, r *http.Request) error {
	root, err := s.rootByID(r)
	if err != nil {
		return err
	}
	if root.Kind == importer.RootReference {
		// A reference root is listed, never imported.
		id, created, err := s.app.EnqueueReferenceScan(r.Context(), root)
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
	}
	if root.Kind != "library" {
		return errConflict("not_a_library_root", "only library and reference roots are scanned; a mount is read through the links that point into it")
	}
	id, created, err := s.app.EnqueueScan(r.Context(), root)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
}

// handleDeletePresentation removes a presentation that owns nothing, or,
// with unpublish, removes what Kura published under its root first.
func (s *Server) handleDeletePresentation(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	var in struct {
		Unpublish bool `json:"unpublish"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if v, present, err := queryBool(r, "unpublish"); err != nil {
		return err
	} else if present {
		in.Unpublish = v
	}
	_, err = s.app.DeletePresentation(r.Context(), p, in.Unpublish)
	var inUse *app.ErrPresentationInUse
	switch {
	case errors.As(err, &inUse):
		return &Error{Status: http.StatusConflict, Code: "presentation_in_use",
			Message: "the presentation owns published entries; send unpublish: true to remove Kura's links and sidecars under its root first",
			Details: M{"links": inUse.Links, "sidecars": inUse.Files, "directories": inUse.Dirs}}
	case errors.Is(err, app.ErrNoTargets), errors.Is(err, publish.ErrRootUnavailable), errors.Is(err, publish.ErrConfig):
		return errConflict("unpublish_failed", err.Error())
	case err != nil && in.Unpublish && strings.HasPrefix(err.Error(), "unpublish left"):
		return errConflict("unpublish_incomplete", err.Error())
	case err != nil:
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func presentationDTO(p db.Presentation) M {
	return M{"id": p.ID, "name": p.Name, "root_path": p.RootPath, "mode": p.Mode, "show_id_mode": p.ShowIDMode, "season_order": p.SeasonOrder, "naming_options": rawJSON(p.NamingOptions), "created_at": p.CreatedAt}
}

func (s *Server) presentationByID(r *http.Request) (db.Presentation, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return db.Presentation{}, err
	}
	p, err := s.app.Store.Q().GetPresentation(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errNotFound("presentation")
	}
	return p, err
}

func (s *Server) handleListPresentations(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.R().ListPresentations(r.Context())
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, p := range rows {
		items = append(items, presentationDTO(p))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}

// validatePresentation checks the name and root of a presentation. The root
// must be an existing directory on local disk that no storage root contains
// or lies inside: Kura writes there, and never writes under a mount.
func (s *Server) validatePresentation(ctx context.Context, p db.Presentation, checkRoot bool) error {
	fields := map[string]string{}
	if !nameRe.MatchString(p.Name) {
		fields["name"] = "1 to 64 characters: letters, digits, space, . _ -; starting with a letter or digit"
	}
	if !library.ValidMode(p.Mode) {
		fields["mode"] = "franchise or anidb"
	}
	if msg := checkPath(p.RootPath); msg != "" {
		fields["root_path"] = msg
	} else if checkRoot {
		if msg := mustBeDir(ctx, s.app.LocalFS(), p.RootPath); msg != "" {
			fields["root_path"] = msg
		}
		roots, err := s.app.Store.Q().ListStorageRoots(ctx)
		if err != nil {
			return err
		}
		for _, root := range roots {
			if _, why := app.RootOverlap(p.RootPath, root); why != "" {
				fields["root_path"] = fmt.Sprintf("overlaps storage root %q; the published tree must be a separate directory (%s)", root.Name, why)
			}
		}
	}
	others, err := s.app.Store.Q().ListPresentations(ctx)
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.ID == p.ID {
			continue
		}
		if strings.EqualFold(o.Name, p.Name) {
			fields["name"] = "another presentation has this name"
		}
		if o.RootPath == p.RootPath {
			fields["root_path"] = "another presentation has this root"
		}
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	return nil
}

func (s *Server) handleCreatePresentation(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name     string `json:"name"`
		RootPath string `json:"root_path"`
		Mode     string `json:"mode"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	// One show per franchise is the default for a new presentation.
	if in.Mode == "" {
		in.Mode = library.ModeFranchise
	}
	p := db.Presentation{Name: in.Name, RootPath: in.RootPath, Mode: in.Mode, NamingOptions: "{}"}
	ctx, st := r.Context(), s.app.Store
	if err := s.validatePresentation(ctx, p, true); err != nil {
		return err
	}
	err := st.Tx(ctx, func(q *db.Queries) error {
		id, err := q.InsertPresentation(ctx, db.InsertPresentationParams{Name: p.Name, RootPath: p.RootPath, Mode: p.Mode, NamingOptions: "{}", CreatedAt: st.Now()})
		if err != nil {
			return err
		}
		p.ID = id
		return st.Emit(ctx, q, "presentation.created", M{"presentation_id": id, "name": p.Name})
	})
	if err != nil {
		return err
	}
	created, err := st.Q().GetPresentation(ctx, p.ID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, presentationDTO(created))
}

// handleUpdatePresentation renames a presentation, or moves its root while
// nothing has been published under the old one.
func (s *Server) handleUpdatePresentation(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	var in struct {
		Name        *string `json:"name"`
		RootPath    *string `json:"root_path"`
		ShowIDMode  *string `json:"show_id_mode"`
		SeasonOrder *string `json:"season_order"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.SeasonOrder != nil && !library.ValidPresentationSeasonOrder(*in.SeasonOrder) {
		return errField("season_order", "one of release, frozen")
	}
	if in.ShowIDMode != nil {
		switch {
		case !library.ValidShowIDMode(*in.ShowIDMode):
			return errField("show_id_mode", "one of none, synthetic_imdb, tmdb")
		case *in.ShowIDMode != library.ShowIDNone && p.Mode != library.ModeFranchise:
			return layoutError(app.ErrNotFranchise)
		}
	}
	before := p
	if in.Name != nil {
		p.Name = *in.Name
	}
	if in.RootPath != nil {
		p.RootPath = *in.RootPath
	}
	ctx, st := r.Context(), s.app.Store
	if err := s.validatePresentation(ctx, p, p.RootPath != before.RootPath); err != nil {
		return err
	}
	err = st.Tx(ctx, func(q *db.Queries) error {
		if p.RootPath != before.RootPath {
			n, err := q.CountPublishedEntries(ctx, p.ID)
			if err != nil {
				return err
			}
			if n > 0 {
				return errConflict("presentation_published", "this presentation has published entries; its root cannot be moved")
			}
		}
		if err := q.UpdatePresentation(ctx, db.UpdatePresentationParams{Name: p.Name, RootPath: p.RootPath, NamingOptions: p.NamingOptions, ID: p.ID}); err != nil {
			return err
		}
		return st.Emit(ctx, q, "presentation.updated", M{"presentation_id": p.ID, "name": p.Name})
	})
	if err != nil {
		return err
	}
	// The show ID mode last: it is the part that can assign IDs, and it
	// must not be half of a change whose other half was refused.
	if in.ShowIDMode != nil {
		if p, err = s.app.SetShowIDMode(ctx, p, *in.ShowIDMode); err != nil {
			return layoutError(err)
		}
	}
	if in.SeasonOrder != nil {
		if p, err = s.app.SetSeasonOrder(ctx, p, *in.SeasonOrder); err != nil {
			return layoutError(err)
		}
	}
	return writeJSON(w, http.StatusOK, presentationDTO(p))
}

// handlePlan is a dry run of a publish: it reads the tree and the database
// and changes neither.
func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	if err := decodeOptional(r, &struct{}{}); err != nil {
		return err
	}
	out, err := s.app.Publish(r.Context(), p, app.PublishOptions{DryRun: true})
	if err != nil {
		if errors.Is(err, app.ErrNoTargets) {
			return errConflict("no_targets", err.Error())
		}
		return errConflict("plan_failed", err.Error())
	}
	const sample = 50
	ops := []M{}
	for _, op := range out.Plan.Ops[:min(len(out.Plan.Ops), sample)] {
		ops = append(ops, M{"kind": op.Kind, "rel_path": op.RelPath, "old_rel_path": op.OldRelPath, "key": op.Key, "target": op.Target, "old_target": op.OldTarget})
	}
	foreign := []M{}
	for _, f := range out.Plan.Foreign[:min(len(out.Plan.Foreign), sample)] {
		foreign = append(foreign, M{"rel_path": f.RelPath, "type": f.Type.String()})
	}
	held := []M{}
	for _, h := range out.Plan.Held[:min(len(out.Plan.Held), sample)] {
		held = append(held, M{"kind": h.Op.Kind, "rel_path": h.Op.RelPath, "target": h.Target, "health": h.Health})
	}
	issues := func(list []struct{ RelPath, Key, Reason string }) []M {
		items := []M{}
		for _, i := range list[:min(len(list), sample)] {
			items = append(items, M{"rel_path": i.RelPath, "key": i.Key, "reason": i.Reason})
		}
		return items
	}
	conflicts := make([]struct{ RelPath, Key, Reason string }, 0, len(out.Plan.Conflicts))
	for _, c := range out.Plan.Conflicts {
		conflicts = append(conflicts, struct{ RelPath, Key, Reason string }{c.RelPath, c.Key, c.Reason})
	}
	drifted := make([]struct{ RelPath, Key, Reason string }, 0, len(out.Plan.Drifted))
	for _, c := range out.Plan.Drifted {
		drifted = append(drifted, struct{ RelPath, Key, Reason string }{c.RelPath, c.Key, c.Reason})
	}
	lib := out.Library
	alternates := lib.Alternates[:min(len(lib.Alternates), sample)]
	if alternates == nil {
		alternates = []library.Alternate{}
	}
	notes := lib.Notes
	if notes == nil {
		notes = []library.Note{}
	}
	return writeJSON(w, http.StatusOK, M{
		"presentation": presentationDTO(p), "dry_run": true,
		"desired":   M{"shows": lib.Shows, "links": lib.Links, "sidecars": lib.Sidecars, "new_folder_names": len(lib.NewFolderNames) + len(lib.NewShows)},
		"op_counts": out.OpCounts, "ops_total": len(out.Plan.Ops), "ops_sample": ops,
		"removals": out.Plan.Removals(), "remove_fraction": out.Plan.RemoveFraction(), "owned_links": out.Plan.OwnedLinks,
		"foreign_total": len(out.Plan.Foreign), "foreign_sample": foreign,
		"held_total": len(out.Plan.Held), "held_sample": held,
		"conflicts_total": len(out.Plan.Conflicts), "conflicts": issues(conflicts),
		"drifted_total": len(out.Plan.Drifted), "drifted": issues(drifted),
		"alternates_total": len(lib.Alternates), "alternates": alternates,
		"unpublished_kinds": lib.UnpublishedKinds, "missing_kept": lib.MissingKept, "missing_expired": lib.MissingExpired, "missing_replaced": lib.MissingReplaced,
		"mount_unavailable_kept": lib.MountUnavailableKept, "provisional_anime_skipped": lib.Provisional, "notes": notes,
		"mounts": out.Mounts,
		// Mode "franchise": what this plan would assign, and what a person
		// may want to act on (renumber a show, rename a show).
		"new_shows": orEmpty(lib.NewShows), "new_seasons": orEmpty(lib.NewSeasons),
		"out_of_order_seasons": orEmpty(lib.OutOfOrder), "title_changes": orEmpty(lib.TitleChanges),
		// Shows this plan would put into the order of release (ADR 0026),
		// and shows out of order that it holds back, with the reason.
		"reordered_shows": orEmpty(lib.Reordered), "order_held": orEmpty(lib.OrderHeld),
		// Shows whose show ID mode gives their tvshow.nfo no ID, and why.
		"show_id_errors": orEmpty(lib.ShowIDErrors),
		// New anime held back until their relations are known.
		"deferred_new_shows": orEmpty(lib.Deferred),
	})
}

// handlePublish queues a publish job. Force lifts the mass-removal gate and
// must be confirmed by typing the presentation's name.
func (s *Server) handlePublish(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	var in struct {
		Force   bool   `json:"force"`
		Confirm string `json:"confirm"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if want := "force publish " + p.Name; in.Force && in.Confirm != want {
		return errField("confirm", fmt.Sprintf("force lifts the mass-removal gate; send confirm = %q to proceed", want))
	}
	id, created, err := s.app.EnqueuePublish(r.Context(), p.ID, in.Force)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created,
		// A request that joined a job already queued did not change that job.
		"force": in.Force && created})
}
