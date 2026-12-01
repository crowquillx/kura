package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Hints are what an acquisition knows about a file beyond its names. They
// are stored with the asset, so a later re-identification uses the same
// evidence the import did.
type Hints struct {
	// Context is the search the release was found by.
	Context *identify.Context `json:"context,omitempty"`
	// Manifest holds catalogue file-list entries of this exact name and
	// size (SeaDex, an external index).
	Manifest []identify.ManifestEntry `json:"manifest,omitempty"`
	// Attrs and SeaDex describe the release for the quality model; the
	// importer stores them and does not read them.
	Attrs  json.RawMessage `json:"attrs,omitempty"`
	SeaDex string          `json:"seadex,omitempty"`
}

func (h Hints) empty() bool {
	return h.Context == nil && len(h.Manifest) == 0 && len(h.Attrs) == 0 && h.SeaDex == ""
}

func (h Hints) encode() string {
	if h.empty() {
		return "{}"
	}
	b, err := json.Marshal(h)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// DecodeHints reads stored hints; a text that is not valid yields none.
func DecodeHints(text string) Hints {
	var h Hints
	if text != "" && text != "{}" {
		_ = json.Unmarshal([]byte(text), &h)
	}
	return h
}

// AcquiredFile is one media file a backend made available. Path is the
// content itself (the target of the backend's symlink, or the file), as the
// backend wrote it.
type AcquiredFile struct {
	Path string
	Size int64
}

// AcquiredInput describes the files of one acquisition.
type AcquiredInput struct {
	AcquisitionID int64
	InfoHash      string
	Files         []AcquiredFile
	Context       *identify.Context
	// Manifest returns the catalogue evidence for a file; nil means none.
	Manifest func(name string, size int64) []identify.ManifestEntry
	// Score is the quality score of the release under the profile it was
	// grabbed with; nil when there was no decision.
	Score  *int64
	Attrs  json.RawMessage
	SeaDex string
}

// AcquiredAsset is the outcome for one file.
type AcquiredAsset struct {
	AssetID    int64               `json:"asset_id"`
	Path       string              `json:"path"`
	Status     string              `json:"status"`
	Reason     string              `json:"reason,omitempty"`
	Confidence float64             `json:"confidence"`
	Refs       []domain.EpisodeRef `json:"refs,omitempty"`
}

// AcquiredReport is the outcome of ImportAcquired.
type AcquiredReport struct {
	Assets []AcquiredAsset `json:"assets"`
	// Unmapped are files whose content path is under no storage root.
	Unmapped []string `json:"unmapped,omitempty"`
	Identify IdentifyStats
}

// ErrUnmappedTarget reports acquired files that are under no storage root.
// The mount they live on must be a storage root, and when the backend sees
// it under another path, import.path_map must translate that path.
var ErrUnmappedTarget = errors.New("importer: an acquired file is under no storage root")

// ImportAcquired records the files of an acquisition as assets, with the
// info hash, the exact size, the acquisition and the quality score, and
// identifies each from its names, the search context and the manifest
// evidence. It is idempotent: the same input again changes nothing.
//
// It makes no filesystem call at all; the caller resolved the files.
func (e *Engine) ImportAcquired(ctx context.Context, in AcquiredInput) (AcquiredReport, error) {
	rep := AcquiredReport{Assets: []AcquiredAsset{}}
	s, err := e.newSession(ctx)
	if err != nil {
		return rep, err
	}
	var pairs []fsmeta.Mapping
	if _, err := e.Store.Setting(ctx, SettingPathMap, &pairs); err != nil {
		return rep, fmt.Errorf("setting %s: %w", SettingPathMap, err)
	}
	pathMap, err := fsmeta.NewPathMap(pairs...)
	if err != nil {
		return rep, err
	}
	type placed struct {
		root db.StorageRoot
		rel  string
		file AcquiredFile
	}
	var files []placed
	for _, f := range in.Files {
		abs := path.Clean(f.Path)
		if mapped, err := pathMap.Forward(abs); err == nil {
			abs = mapped
		}
		root, rel, ok := rootFor(s.roots, abs)
		if !ok {
			rep.Unmapped = append(rep.Unmapped, f.Path)
			continue
		}
		files = append(files, placed{root: root, rel: rel, file: f})
	}
	if len(rep.Unmapped) > 0 {
		return rep, fmt.Errorf("%w: %s", ErrUnmappedTarget, rep.Unmapped[0])
	}
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		now := e.Store.Now()
		for _, p := range files {
			hints := Hints{Context: in.Context, Attrs: in.Attrs, SeaDex: in.SeaDex}
			if in.Manifest != nil {
				hints.Manifest = in.Manifest(path.Base(p.rel), p.file.Size)
			}
			enc := hints.encode()
			row := assetRow{rootID: p.root.ID, rel: p.rel, size: p.file.Size, state: StateAvailable, hints: enc}
			cur, err := q.GetAssetByPath(ctx, db.GetAssetByPathParams{StorageRootID: p.root.ID, RelPath: p.rel})
			switch {
			case errors.Is(err, sql.ErrNoRows):
				rel := s.parse(releaseName(p.root, p.rel))
				row.id, err = q.InsertAsset(ctx, db.InsertAssetParams{StorageRootID: p.root.ID, RelPath: p.rel, Size: p.file.Size, State: StateAvailable,
					FirstSeenAt: now, LastSeenAt: now, Release: stored(rel, releaseName(p.root, p.rel)), Resolution: int64(rel.Resolution), ReleaseVersion: int64(rel.Version)})
				if err != nil {
					return fmt.Errorf("asset %s: %w", p.rel, err)
				}
				if err := e.Store.Emit(ctx, q, "asset.discovered", map[string]any{"asset_id": row.id, "root": p.root.Name, "rel_path": p.rel,
					"state": StateAvailable, "size": p.file.Size, "acquisition_id": in.AcquisitionID}); err != nil {
					return err
				}
			case err != nil:
				return err
			default:
				row.id = cur.ID
				if cur.State != StateAvailable || cur.Size != p.file.Size {
					if err := q.UpdateAssetObserved(ctx, db.UpdateAssetObservedParams{Size: p.file.Size, Mtime: cur.Mtime, State: StateAvailable, LastSeenAt: now, ID: cur.ID}); err != nil {
						return err
					}
				}
			}
			score := sql.NullInt64{}
			if in.Score != nil {
				score = sql.NullInt64{Int64: *in.Score, Valid: true}
			}
			if err := q.SetAssetAcquired(ctx, db.SetAssetAcquiredParams{InfoHash: in.InfoHash, AcquisitionID: store.NullInt(in.AcquisitionID),
				QualityScore: score, IdentHints: enc, ID: row.id}); err != nil {
				return err
			}
			// Library links that already point at the file count as before.
			var links []string
			srcs, err := q.ListAssetSourcesOfAsset(ctx, row.id)
			if err != nil {
				return err
			}
			for _, src := range srcs {
				if src.Present != 0 {
					links = append(links, src.LinkPath)
				}
			}
			if err := s.decide(ctx, q, row, links); err != nil {
				return err
			}
			out := AcquiredAsset{AssetID: row.id, Path: path.Join(p.root.Path, p.rel)}
			ident, err := q.GetCurrentIdentification(ctx, row.id)
			if err != nil {
				return err
			}
			out.Status, out.Reason, out.Confidence = ident.Status, ident.Reason, ident.Confidence
			eps, err := q.ListAssetEpisodesOf(ctx, row.id)
			if err != nil {
				return err
			}
			for _, ep := range eps {
				out.Refs = append(out.Refs, domain.EpisodeRef{AID: int(ep.AnidbAid.Int64), Kind: domain.EpKind(ep.Kind), Number: int(ep.Number)})
			}
			rep.Assets = append(rep.Assets, out)
		}
		return nil
	})
	rep.Identify = s.stats
	return rep, err
}
