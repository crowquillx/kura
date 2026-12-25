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
	"github.com/crowquillx/kura/internal/parse"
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
	// size (SeaDex, an external index), or, for a file whose own name is
	// obfuscated, the entries of this exact size that acquiredManifests
	// accepted (MatchedBy "size").
	Manifest []identify.ManifestEntry `json:"manifest,omitempty"`
	// GrabFiles is the number of video files the acquisition had. It is
	// stored because the grab_coverage rule needs the whole acquisition
	// and a re-identification sees one asset.
	GrabFiles int `json:"grab_files,omitempty"`
	// Attrs and SeaDex describe the release for the quality model; the
	// importer stores them and does not read them.
	Attrs  json.RawMessage `json:"attrs,omitempty"`
	SeaDex string          `json:"seadex,omitempty"`
}

func (h Hints) empty() bool {
	return h.Context == nil && len(h.Manifest) == 0 && h.GrabFiles == 0 && len(h.Attrs) == 0 && h.SeaDex == ""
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
	// BySize returns every catalogue file-list entry of the acquisition's
	// anime with exactly this byte length, whatever its name; nil means
	// none. It is asked only about a file whose own name is obfuscated
	// and that Manifest has nothing for (see acquiredManifests).
	BySize func(size int64) []identify.ManifestEntry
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
	if err := s.loadLookups(ctx); err != nil {
		return rep, err
	}
	var pairs []fsmeta.Mapping
	if _, err := e.setting(ctx, SettingPathMap, &pairs); err != nil {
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
		s.judged = append(s.judged, assetRow{rootID: root.ID, rel: rel})
	}
	if len(rep.Unmapped) > 0 {
		return rep, fmt.Errorf("%w: %s", ErrUnmappedTarget, rep.Unmapped[0])
	}
	names, sizes := make([]string, len(files)), make([]int64, len(files))
	for i, p := range files {
		names[i], sizes[i] = path.Base(p.rel), p.file.Size
	}
	manifests := acquiredManifests(in, names, sizes)
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		for i, p := range files {
			hints := Hints{Context: in.Context, Manifest: manifests[i], GrabFiles: len(files), Attrs: in.Attrs, SeaDex: in.SeaDex}
			enc := hints.encode()
			row, err := e.recordFile(ctx, q, s, p.root, p.rel, p.file.Size, enc, map[string]any{"acquisition_id": in.AcquisitionID})
			if err != nil {
				return err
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

// acquiredManifests returns the manifest evidence of each file of an
// acquisition (names and sizes are parallel). A file keeps what
// in.Manifest gives for its name and size. A file whose own name the parser
// flags obfuscated, and for which that gives nothing, may be matched by its
// exact byte length alone, and only one-to-one:
//
//   - no other file of the acquisition has the same length (two files of one
//     length could each be either catalogue file), and
//   - the catalogue entries of that length carry one base name (one length,
//     two names could be either). Entries of one name from several records or
//     providers are one file and are all kept: an ED2K among them is recorded
//     for the later AniDB file lookup.
//
// Otherwise the file gets no size match. Sizes are file metadata: nothing
// is read.
func acquiredManifests(in AcquiredInput, names []string, sizes []int64) [][]identify.ManifestEntry {
	out := make([][]identify.ManifestEntry, len(names))
	count := map[int64]int{}
	for _, n := range sizes {
		count[n]++
	}
	for i, name := range names {
		if in.Manifest != nil {
			out[i] = in.Manifest(name, sizes[i])
		}
		if len(out[i]) > 0 || in.BySize == nil || sizes[i] <= 0 || count[sizes[i]] != 1 || !identify.Obfuscated(parse.Parse(name)) {
			continue
		}
		var keep []identify.ManifestEntry
		distinct := map[string]bool{}
		for _, m := range in.BySize(sizes[i]) {
			base := path.Base(m.Name)
			if m.Size != sizes[i] || base == "" || base == "." || base == "/" {
				continue
			}
			m.Name, m.MatchedBy = base, identify.MatchedBySize
			distinct[base] = true
			keep = append(keep, m)
		}
		if len(distinct) == 1 {
			out[i] = keep
		}
	}
	return out
}

// recordFile inserts the asset of a file that is present now, or marks a
// known one available with its size. extra goes into the asset.discovered
// event of a new asset.
func (e *Engine) recordFile(ctx context.Context, q *db.Queries, s *session, root db.StorageRoot, rel string, size int64, hints string, extra map[string]any) (assetRow, error) {
	now := e.Store.Now()
	row := assetRow{rootID: root.ID, rel: rel, size: size, state: StateAvailable, hints: hints}
	cur, err := q.GetAssetByPath(ctx, db.GetAssetByPathParams{StorageRootID: root.ID, RelPath: rel})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		parsed := s.parse(releaseName(root, rel))
		row.id, err = q.InsertAsset(ctx, db.InsertAssetParams{StorageRootID: root.ID, RelPath: rel, Size: size, State: StateAvailable,
			FirstSeenAt: now, LastSeenAt: now, Release: stored(parsed, releaseName(root, rel)), Resolution: int64(parsed.Resolution), ReleaseVersion: int64(parsed.Version)})
		if err != nil {
			return row, fmt.Errorf("asset %s: %w", rel, err)
		}
		payload := map[string]any{"asset_id": row.id, "root": root.Name, "rel_path": rel, "state": StateAvailable, "size": size}
		for k, v := range extra {
			payload[k] = v
		}
		if err := e.Store.Emit(ctx, q, "asset.discovered", payload); err != nil {
			return row, err
		}
	case err != nil:
		return row, err
	default:
		row.id = cur.ID
		if cur.State != StateAvailable || cur.Size != size {
			if err := q.UpdateAssetObserved(ctx, db.UpdateAssetObservedParams{Size: size, Mtime: cur.Mtime, State: StateAvailable, LastSeenAt: now, ID: cur.ID}); err != nil {
				return row, err
			}
		}
	}
	return row, nil
}
