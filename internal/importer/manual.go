package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store/db"
)

// ErrReferenceTarget reports a file inside a reference library. Such a
// library is listed and nothing else: nothing in it is imported.
var ErrReferenceTarget = errors.New("importer: a file is inside a reference library")

// PreviewFile is what the identifier makes of one file a person may import,
// before anything is recorded.
type PreviewFile struct {
	// Path is the content path as given; Root and Rel place it.
	Path   string `json:"path"`
	RootID int64  `json:"root_id"`
	Root   string `json:"root"`
	Rel    string `json:"rel_path"`
	Size   int64  `json:"size"`
	// AssetID is the asset already recorded for the file, 0 for none.
	AssetID int64 `json:"asset_id"`
	// Current is the status of the asset's current identification and
	// Manual whether a person made it; both empty for a new file.
	Current string `json:"current"`
	Manual  bool   `json:"manual"`
	// Result is what the identifier says now, from the names alone.
	Result identify.Result `json:"result"`
	// Release is the parse of the file's release name.
	Release parse.Result `json:"-"`
}

// ManualFile is one file a person imports, with the episodes they chose.
type ManualFile struct {
	Path string
	Size int64
	Refs []domain.EpisodeRef
}

// ManualAsset is the outcome for one file of ImportManual.
type ManualAsset struct {
	AssetID int64               `json:"asset_id"`
	Path    string              `json:"path"`
	New     bool                `json:"new"`
	Refs    []domain.EpisodeRef `json:"refs"`
}

type placedFile struct {
	root db.StorageRoot
	rel  string
	path string
	size int64
}

// place maps content paths through import.path_map onto storage roots.
// A path under no root is ErrUnmappedTarget, one in a reference library
// ErrReferenceTarget.
func (e *Engine) place(ctx context.Context, s *session, files []AcquiredFile) ([]placedFile, error) {
	var pairs []fsmeta.Mapping
	if _, err := e.setting(ctx, SettingPathMap, &pairs); err != nil {
		return nil, fmt.Errorf("setting %s: %w", SettingPathMap, err)
	}
	pathMap, err := fsmeta.NewPathMap(pairs...)
	if err != nil {
		return nil, err
	}
	out := make([]placedFile, 0, len(files))
	for _, f := range files {
		abs := path.Clean(f.Path)
		if mapped, err := pathMap.Forward(abs); err == nil {
			abs = mapped
		}
		root, rel, ok := rootFor(s.roots, abs)
		switch {
		case !ok:
			return nil, fmt.Errorf("%w: %s", ErrUnmappedTarget, f.Path)
		case root.Kind == RootReference:
			return nil, fmt.Errorf("%w: %s", ErrReferenceTarget, f.Path)
		}
		out = append(out, placedFile{root: root, rel: rel, path: f.Path, size: f.Size})
	}
	return out, nil
}

// Preview identifies files from their names, as a scan would, and records
// nothing. A file already recorded is identified with its stored hints and
// present library links. The release-folder consensus is applied among the
// previewed files of one folder, the way a scan applies it among the
// recorded ones.
func (e *Engine) Preview(ctx context.Context, files []AcquiredFile) ([]PreviewFile, error) {
	s, err := e.newSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.loadLookups(ctx); err != nil {
		return nil, err
	}
	placed, err := e.place(ctx, s, files)
	if err != nil {
		return nil, err
	}
	q := e.Store.R()
	out := make([]PreviewFile, len(placed))
	rows := make([]assetRow, len(placed))
	links := make([][]string, len(placed))
	for i, p := range placed {
		row := assetRow{rootID: p.root.ID, rel: p.rel, size: p.size, state: StateAvailable}
		cur, err := q.GetAssetByPath(ctx, db.GetAssetByPathParams{StorageRootID: p.root.ID, RelPath: p.rel})
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return nil, err
		default:
			row.id, row.hints = cur.ID, cur.IdentHints
			srcs, err := q.ListAssetSourcesOfAsset(ctx, cur.ID)
			if err != nil {
				return nil, err
			}
			for _, src := range srcs {
				if src.Present != 0 {
					links[i] = append(links[i], src.LinkPath)
				}
			}
		}
		rows[i] = row
		out[i] = PreviewFile{Path: p.path, RootID: p.root.ID, Root: p.root.Name, Rel: p.rel, Size: p.size, AssetID: row.id,
			Result: identify.Identify(s.input(row, links[i]), e.Data.Index, e.Titles, s.opt), Release: s.parse(releaseName(p.root, p.rel))}
		if row.id == 0 {
			continue
		}
		if c, ok, err := s.ident(ctx, q, row.id); err != nil {
			return nil, err
		} else if ok {
			out[i].Current, out[i].Manual = c.status, c.manual
		}
	}
	groups := map[string][]int{}
	for i := range out {
		if k := s.folderKey(rows[i]); k != "" && s.folderOn() {
			groups[k] = append(groups[k], i)
		}
	}
	for _, at := range groups {
		results := make([]identify.Result, len(at))
		candidate := false
		for n, i := range at {
			results[n] = out[i].Result
			candidate = candidate || s.folderCandidate(rows[i], out[i].Result)
		}
		if !candidate {
			continue
		}
		first := at[0]
		settled := identify.FolderConsensus(ReleaseFolder(s.roots[rows[first].rootID], rows[first].rel), results, s.folderOpt)
		for n, i := range at {
			if s.folderCandidate(rows[i], out[i].Result) {
				out[i].Result = settled[n]
			}
		}
	}
	return out, nil
}

// ImportManual records files a person chose and the episodes they chose
// for each, in one transaction: an asset per file (or the known one, marked
// available), and a manual identification, the decision Confirm records,
// which no later run replaces. It makes no filesystem call; the caller
// resolved the files. Every file needs at least one episode: a file the
// person could not decide is left out by the caller, not guessed here.
func (e *Engine) ImportManual(ctx context.Context, files []ManualFile, note string) ([]ManualAsset, error) {
	in := make([]AcquiredFile, len(files))
	for i, f := range files {
		if len(f.Refs) == 0 {
			return nil, fmt.Errorf("importer: %s has no episode", f.Path)
		}
		in[i] = AcquiredFile{Path: f.Path, Size: f.Size}
	}
	s, err := e.newSession(ctx)
	if err != nil {
		return nil, err
	}
	placed, err := e.place(ctx, s, in)
	if err != nil {
		return nil, err
	}
	out := make([]ManualAsset, 0, len(files))
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		for i, p := range placed {
			_, err := q.GetAssetByPath(ctx, db.GetAssetByPathParams{StorageRootID: p.root.ID, RelPath: p.rel})
			isNew := errors.Is(err, sql.ErrNoRows)
			if err != nil && !isNew {
				return err
			}
			row, err := e.recordFile(ctx, q, s, p.root, p.rel, p.size, "{}", map[string]any{"by": "manual_import"})
			if err != nil {
				return err
			}
			refs := files[i].Refs
			res := manualResult(refs, note)
			if err := s.persist(ctx, q, row.id, res, res.Hash(), true, nil); err != nil {
				return fmt.Errorf("identification of %s: %w", p.rel, err)
			}
			out = append(out, ManualAsset{AssetID: row.id, Path: path.Join(p.root.Path, p.rel), New: isNew, Refs: refs})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// manualResult is the identification a person's decision records.
func manualResult(refs []domain.EpisodeRef, note string) identify.Result {
	return identify.Result{Status: identify.StatusConfirmed, Tier: domain.TierInferred, Confidence: 1, Refs: refs,
		Summary: "confirmed by a person: " + identify.RefsLabel(refs),
		Evidence: []identify.Evidence{{Kind: "manual", Provenance: "user", Verdict: identify.VerdictSupports, Weight: 1,
			Detail: map[string]any{"note": note}, Readings: []identify.Reading{{Via: "manual", Refs: refs}}}}}
}
