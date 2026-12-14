package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store/db"
)

// maxBrowseEntries bounds one folder listing; maxImportFiles one preview
// or import.
const (
	maxBrowseEntries = 2000
	maxImportFiles   = 1000
)

// checkRel validates a folder path inside a storage root: empty for the
// root itself, else clean, relative and without a ".." component.
func checkRel(field, rel string) (string, error) {
	switch {
	case rel == "":
		return "", nil
	case len(rel) > 4096 || strings.ContainsRune(rel, 0):
		return "", errField(field, "not a valid path")
	case path.IsAbs(rel):
		return "", errField(field, "a path inside the storage root, without a leading slash")
	case path.Clean(rel) != rel || rel == "." || rel == ".." || strings.HasPrefix(rel, "../"):
		return "", errField(field, "must be clean: no trailing slash, no . or .. component, no doubled slash")
	}
	return rel, nil
}

// realFolders checks that every component of rel is a real directory, so a
// listing never follows a link, out of the root or at all. In a reference
// root, where nothing but ReadDir may be called, each parent is listed;
// elsewhere each component gets one Lstat.
func realFolders(ctx context.Context, fsys fsmeta.FS, root db.StorageRoot, rel string) error {
	if rel == "" {
		return nil
	}
	cur := root.Path
	for _, part := range strings.Split(rel, "/") {
		next := path.Join(cur, part)
		typ := fsmeta.TypeOther
		if root.Kind == importer.RootReference {
			entries, err := fsys.ReadDir(ctx, cur)
			if err != nil {
				return err
			}
			found := false
			for _, e := range entries {
				if e.Name == part {
					typ, found = e.Type, true
					break
				}
			}
			if !found {
				return fs.ErrNotExist
			}
		} else {
			info, err := fsys.Lstat(ctx, next)
			if err != nil {
				return err
			}
			typ = info.Type
		}
		if typ != fsmeta.TypeDir {
			return errConflict("not_a_folder", fmt.Sprintf("%q is not a folder; a link is not followed", part))
		}
		cur = next
	}
	return nil
}

// folderError turns a filesystem error of a listing into an API error.
func folderError(err error) error {
	var apiErr *Error
	switch {
	case errors.As(err, &apiErr):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return errNotFound("folder")
	}
	return errConflict("cannot_list", "the folder could not be listed: "+err.Error())
}

func rootBrief(r db.StorageRoot) M {
	return M{"id": r.ID, "name": r.Name, "kind": r.Kind, "path": r.Path}
}

// handleBrowseRoot is GET /storage/roots/{id}/browse?path=: a ReadDir of a
// folder inside a storage root, after realFolders checked the way there.
// No entry is stated, followed or opened, so a reference library is listed
// the same way: there, every call is a ReadDir.
func (s *Server) handleBrowseRoot(w http.ResponseWriter, r *http.Request) error {
	root, err := s.rootByID(r)
	if err != nil {
		return err
	}
	rel, err := checkRel("path", r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	fsys, err := s.app.RootFS(root.ID)
	if err != nil {
		return err
	}
	if err := realFolders(r.Context(), fsys, root, rel); err != nil {
		return folderError(err)
	}
	entries, err := fsys.ReadDir(r.Context(), path.Join(root.Path, rel))
	if err != nil {
		return folderError(err)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		di, dj := entries[i].Type == fsmeta.TypeDir, entries[j].Type == fsmeta.TypeDir
		if di != dj {
			return di
		}
		return entries[i].Name < entries[j].Name
	})
	truncated := len(entries) > maxBrowseEntries
	if truncated {
		entries = entries[:maxBrowseEntries]
	}
	items := make([]M, 0, len(entries))
	videos := 0
	for _, e := range entries {
		video := (e.Type == fsmeta.TypeFile || e.Type == fsmeta.TypeSymlink) && importer.IsVideo(e.Name)
		if video {
			videos++
		}
		items = append(items, M{"name": e.Name, "path": path.Join(rel, e.Name), "type": e.Type.String(), "video": video})
	}
	var parent any
	if rel != "" {
		if parent = path.Dir(rel); parent == "." {
			parent = ""
		}
	}
	return writeJSON(w, http.StatusOK, M{"root": rootBrief(root), "path": rel, "parent": parent, "items": items, "total": len(items),
		"videos": videos, "truncated": truncated, "importable": root.Kind != importer.RootReference})
}

// importTargets resolves the video files of a folder in a storage root that
// files may be imported from: ReadDir, Readlink and Stat, through the
// root's counting filesystem, on a root whose probe is healthy.
func (s *Server) importTargets(ctx context.Context, root db.StorageRoot, rel string) ([]acquire.Target, error) {
	if root.Kind == importer.RootReference {
		return nil, errConflict("reference_root", "a reference library is listed and never imported from")
	}
	if pr := s.app.ProbeRoot(ctx, root); !pr.Health.OK() {
		return nil, errConflict("root_unhealthy", "the storage root is not healthy: "+pr.Reason)
	}
	fsys, err := s.app.RootFS(root.ID)
	if err != nil {
		return nil, err
	}
	if err := realFolders(ctx, fsys, root, rel); err != nil {
		return nil, folderError(err)
	}
	targets, err := acquire.ResolveFolder(ctx, fsys, path.Join(root.Path, rel), s.app.TargetMapper(ctx))
	switch {
	case errors.Is(err, acquire.ErrNotReady) && err.Error() != acquire.ErrNotReady.Error():
		// A link in the folder points at nothing: on a debrid mount, an
		// entry the mount is not showing.
		return nil, errConflict("dangling_link", strings.TrimPrefix(err.Error(), acquire.ErrNotReady.Error()+": "))
	case errors.Is(err, acquire.ErrNotReady):
		return nil, errNotFound("folder")
	case err != nil:
		return nil, errConflict("cannot_list", "the folder could not be read: "+err.Error())
	case len(targets) == 0:
		return nil, errConflict("no_media_files", "the folder holds no video file")
	case len(targets) > maxImportFiles:
		return nil, errConflict("too_many_files", fmt.Sprintf("the folder holds %d video files; choose a folder with at most %d", len(targets), maxImportFiles))
	}
	return targets, nil
}

// importError turns the importer's refusals into API errors.
func importError(err error) error {
	switch {
	case errors.Is(err, importer.ErrReferenceTarget):
		return errConflict("reference_root", "a file points into a reference library, which is never imported from")
	case errors.Is(err, importer.ErrUnmappedTarget):
		return errConflict("unmapped_target", "a file is under no storage root; add the mount it lives on as a storage root, or translate its path with import.path_map")
	}
	return err
}

type importPathInput struct {
	Path string `json:"path"`
}

func refsDTO(refs []domain.EpisodeRef) any {
	if len(refs) == 0 {
		return nil
	}
	out := make([]M, len(refs))
	for i, r := range refs {
		out[i] = M{"aid": r.AID, "kind": string(r.Kind), "number": r.Number, "label": r.Label()}
	}
	return out
}

// handleImportPreview is POST /storage/roots/{id}/import/preview: what the
// identifier makes of each video file of a folder, from names alone.
// Nothing is recorded.
func (s *Server) handleImportPreview(w http.ResponseWriter, r *http.Request) error {
	root, err := s.rootByID(r)
	if err != nil {
		return err
	}
	var in importPathInput
	if err := decode(r, &in); err != nil {
		return err
	}
	rel, err := checkRel("path", in.Path)
	if err != nil {
		return err
	}
	ctx := r.Context()
	e, _, err := s.engine(ctx)
	if err != nil {
		return err
	}
	targets, err := s.importTargets(ctx, root, rel)
	if err != nil {
		return err
	}
	files := make([]importer.AcquiredFile, len(targets))
	for i, t := range targets {
		files[i] = importer.AcquiredFile{Path: t.Path, Size: t.Size}
	}
	prev, err := e.Preview(ctx, files)
	if err != nil {
		return importError(err)
	}
	titles := M{}
	title := func(aid int) {
		if k := fmt.Sprint(aid); titles[k] == nil {
			titles[k] = s.animeTitle(ctx, aid)
		}
	}
	out := make([]M, len(prev))
	for i, p := range prev {
		res := p.Result
		var proposed []domain.EpisodeRef
		if res.Status == identify.StatusAuto {
			proposed = res.Refs
		}
		cands := []candidate{}
		for _, c := range res.Candidates {
			cands = append(cands, candidate{Refs: c.Refs, Label: identify.RefsLabel(c.Refs), Via: append([]string{}, c.SupportedBy...)})
			for _, ref := range c.Refs {
				title(ref.AID)
			}
		}
		for _, ref := range proposed {
			title(ref.AID)
		}
		parsed := p.Release
		numbers := []int{}
		for _, ep := range parsed.Episodes {
			for n := ep.Start; n <= ep.End && len(numbers) < 200; n++ {
				numbers = append(numbers, n)
			}
		}
		name := targets[i].Name
		var link any
		if targets[i].LinkPath != "" {
			link = strings.TrimPrefix(targets[i].LinkPath, root.Path+"/")
		}
		out[i] = M{"name": name, "link_path": link, "content_path": p.Path, "root": p.Root, "rel_path": p.Rel, "size": p.Size,
			"asset_id": nullIfZero(p.AssetID), "current": p.Current, "manual": p.Manual,
			"status": res.Status, "tier": string(res.Tier), "tier_label": tierLabel(string(res.Tier)), "confidence": res.Confidence,
			"reason": res.Reason, "summary": res.Summary, "proposed": refsDTO(proposed), "candidates": cands,
			"parsed": M{"title": parsed.Title, "episodes": numbers, "kind": parsed.EpisodeKind}}
	}
	return writeJSON(w, http.StatusOK, M{"root": rootBrief(root), "path": rel, "files": out, "total": len(out), "titles": titles})
}

func nullIfZero(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// importInput is the body of POST /storage/roots/{id}/import.
type importInput struct {
	Path  string `json:"path"`
	Files []struct {
		ContentPath string         `json:"content_path"`
		Episodes    []episodeInput `json:"episodes"`
	} `json:"files"`
	Note    string `json:"note"`
	Publish *bool  `json:"publish"`
}

// handleImport is POST /storage/roots/{id}/import: the files a person chose
// from a folder, each with the episodes they chose, recorded as manual
// identifications. The folder is resolved again; a file that is not one of
// its video files is refused. A file the request does not list is left out:
// nothing is guessed. Unless publish is false, a publish of every
// presentation is queued afterwards.
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) error {
	root, err := s.rootByID(r)
	if err != nil {
		return err
	}
	var in importInput
	if err := decode(r, &in); err != nil {
		return err
	}
	rel, err := checkRel("path", in.Path)
	if err != nil {
		return err
	}
	fields := map[string]string{}
	if len(in.Files) == 0 || len(in.Files) > maxImportFiles {
		fields["files"] = fmt.Sprintf("1 to %d files", maxImportFiles)
	}
	if len(in.Note) > 2000 {
		fields["note"] = "at most 2000 characters"
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	ctx := r.Context()
	e, data, err := s.engine(ctx)
	if err != nil {
		return err
	}
	targets, err := s.importTargets(ctx, root, rel)
	if err != nil {
		return err
	}
	byPath := map[string]acquire.Target{}
	for _, t := range targets {
		byPath[t.Path] = t
	}
	seen := map[string]bool{}
	files := make([]importer.ManualFile, 0, len(in.Files))
	for i, f := range in.Files {
		at := fmt.Sprintf("files[%d]", i)
		t, ok := byPath[f.ContentPath]
		switch {
		case !ok:
			fields[at+".content_path"] = "not a video file of this folder"
			continue
		case seen[f.ContentPath]:
			fields[at+".content_path"] = "listed twice"
			continue
		}
		seen[f.ContentPath] = true
		for _, ep := range f.Episodes {
			if ep.PercentStart != nil || ep.PercentEnd != nil {
				fields[at+".episodes"] = "a percent range is set in Review, after the import"
			}
		}
		refs, err := validateEpisodes(f.Episodes, data)
		var apiErr *Error
		if errors.As(err, &apiErr) {
			if d, isMap := apiErr.Details.(map[string]any); isMap {
				if fm, isFields := d["fields"].(map[string]string); isFields {
					for k, v := range fm {
						fields[at+"."+k] = v
					}
					continue
				}
			}
			fields[at+".episodes"] = apiErr.Message
			continue
		} else if err != nil {
			return err
		}
		files = append(files, importer.ManualFile{Path: t.Path, Size: t.Size, Refs: refs})
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	assets, err := e.ImportManual(ctx, files, in.Note)
	if err != nil {
		return importError(err)
	}
	jobs := []int64{}
	if in.Publish == nil || *in.Publish {
		pres, err := s.app.Store.Q().ListPresentations(ctx)
		if err != nil {
			return err
		}
		for _, p := range pres {
			id, _, err := s.app.EnqueuePublish(ctx, p.ID, false)
			if err != nil {
				return err
			}
			jobs = append(jobs, id)
		}
	}
	imported := make([]M, len(assets))
	created := 0
	for i, a := range assets {
		if a.New {
			created++
		}
		imported[i] = M{"asset_id": a.AssetID, "content_path": a.Path, "new": a.New, "episodes": refsDTO(a.Refs)}
	}
	return writeJSON(w, http.StatusOK, M{"root": rootBrief(root), "path": rel, "imported": imported, "created": created,
		"left_out": len(targets) - len(assets), "publish_job_ids": jobs})
}
