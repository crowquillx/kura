package app

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// SettingOwnedElsewhere is what acquisition does with an anime that a
// reference library already holds, itself or through its franchise.
const SettingOwnedElsewhere = "acquire.owned_elsewhere"

// Values of acquire.owned_elsewhere.
const (
	OwnedAllow  = "allow"
	OwnedWarn   = "warn"
	OwnedRefuse = "refuse"
)

// KindScanReference is the job that lists one reference root.
const KindScanReference = importer.ReferenceJobKind

func init() {
	SettingDefs = append(SettingDefs, SettingDef{Key: SettingOwnedElsewhere, Type: "enum", Default: OwnedRefuse, Options: []string{OwnedAllow, OwnedWarn, OwnedRefuse},
		Description: "What acquisition does with an anime that a reference library already holds, itself or through its franchise. refuse: monitors and RSS skip it and an interactive grab needs an explicit override. warn: it is grabbed and the grab is recorded as a warning. allow: nothing is held back. The conflict is reported in every case."})
}

// OwnedPolicy returns the acquire.owned_elsewhere setting.
func (a *App) OwnedPolicy(ctx context.Context) string {
	v, _ := a.settingValue(ctx, SettingOwnedElsewhere).(string)
	if v == "" {
		return OwnedRefuse
	}
	return v
}

// ReferenceEntries lists what the reference roots hold, for showing.
func (a *App) ReferenceEntries(ctx context.Context) ([]library.ReferenceEntry, error) {
	return a.referenceEntries(ctx, a.Store.R())
}

func (a *App) referenceEntries(ctx context.Context, q *db.Queries) ([]library.ReferenceEntry, error) {
	rows, err := q.ListReferenceEntries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]library.ReferenceEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, library.ReferenceEntry{Root: r.RootName, RootID: r.StorageRootID, AID: int(r.AnidbAid), ShowFolder: r.ShowFolder, SeasonFolder: r.SeasonFolder})
	}
	return out, nil
}

// OwnershipIndex builds the ownership check over the stored reference
// entries and the franchise membership a franchise presentation is planned
// with (franchiseGroups). With no reference entry it reads nothing else.
//
// The membership is as good as the stored relations: an anime Kura has no
// metadata for is joined to a franchise only when the stored record of
// another anime names it.
//
// It decides what may be monitored and grabbed, so it reads on the writer
// connection. OwnershipView is the same index for showing.
func (a *App) OwnershipIndex(ctx context.Context) (*library.OwnershipIndex, error) {
	return a.ownershipIndex(ctx, a.Store.Q())
}

// OwnershipView is OwnershipIndex on the read pool, for an answer that only
// shows who holds what.
func (a *App) OwnershipView(ctx context.Context) (*library.OwnershipIndex, error) {
	return a.ownershipIndex(ctx, a.Store.R())
}

func (a *App) ownershipIndex(ctx context.Context, q *db.Queries) (*library.OwnershipIndex, error) {
	entries, err := a.referenceEntries(ctx, q)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return library.NewOwnershipIndex(nil, nil), nil
	}
	ext, err := a.loadExternal(ctx)
	if err != nil {
		return nil, err
	}
	var data *datasets.Loaded
	if d, _, derr := a.Data(ctx); derr == nil {
		data = d
	}
	groups, err := a.franchiseGroups(ctx, q, ext, data)
	if err != nil {
		return nil, err
	}
	return library.NewOwnershipIndex(groups, entries), nil
}

// OwnedElsewhere answers the ownership question for one AniDB anime: nil
// when neither it nor a member of its franchise is in a reference root. It
// is for showing; a decision asks OwnershipIndex.
func (a *App) OwnedElsewhere(ctx context.Context, aid int) (*library.Ownership, error) {
	ix, err := a.OwnershipView(ctx)
	if err != nil {
		return nil, err
	}
	return ix.Of(aid), nil
}

// OwnershipConflict is a library anime that is owned elsewhere.
type OwnershipConflict struct {
	AnimeID    int64             `json:"anime_id"`
	AID        int               `json:"aid"`
	Title      string            `json:"title"`
	Owned      library.Ownership `json:"owned_elsewhere"`
	DetectedAt string            `json:"detected_at"`
}

// OwnershipConflicts lists the library anime that are owned elsewhere, as
// the last refresh stored them.
func (a *App) OwnershipConflicts(ctx context.Context) ([]OwnershipConflict, error) {
	rows, err := a.Store.R().ListOwnershipConflicts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]OwnershipConflict, 0, len(rows))
	for _, r := range rows {
		out = append(out, OwnershipConflict{AnimeID: r.AnimeID, AID: int(r.AnidbAid), Title: r.MainTitle, DetectedAt: r.DetectedAt,
			Owned: library.Ownership{Root: r.RootName, RootID: r.StorageRootID, ShowFolder: r.ShowFolder, SeasonFolder: r.SeasonFolder, ViaAID: int(r.ViaAid), Relation: r.Relation}})
	}
	return out, nil
}

// OwnershipChange is what one refresh found.
type OwnershipChange struct {
	Conflicts int `json:"conflicts"`
	Raised    int `json:"raised"`
	Resolved  int `json:"resolved"`
}

// RefreshOwnership makes ownership_conflicts equal to the library anime
// that are owned elsewhere now. A row that appears is the event
// ownership.conflict, one that goes away ownership.resolved; an unchanged
// state writes nothing. It never refuses anything: an anime an external
// manager placed in the library is imported whatever a reference library
// holds, and this is where the conflict is raised.
func (a *App) RefreshOwnership(ctx context.Context) (OwnershipChange, error) {
	var ch OwnershipChange
	ix, err := a.OwnershipIndex(ctx)
	if err != nil {
		return ch, err
	}
	st := a.Store
	err = st.Tx(ctx, func(q *db.Queries) error {
		ch = OwnershipChange{}
		cur, err := q.ListOwnershipConflicts(ctx)
		if err != nil {
			return err
		}
		if ix.Empty() && len(cur) == 0 {
			return nil
		}
		have := map[int64]db.ListOwnershipConflictsRow{}
		for _, c := range cur {
			have[c.AnimeID] = c
		}
		lib, err := q.ListLibraryAnime(ctx)
		if err != nil {
			return err
		}
		now := st.Now()
		for _, an := range lib {
			o := ix.Of(int(an.AnidbAid.Int64))
			if o == nil {
				continue
			}
			ch.Conflicts++
			old, known := have[an.ID]
			delete(have, an.ID)
			if known && old.StorageRootID == o.RootID && old.ShowFolder == o.ShowFolder && old.SeasonFolder == o.SeasonFolder &&
				int(old.ViaAid) == o.ViaAID && old.Relation == o.Relation && old.AnidbAid == an.AnidbAid.Int64 {
				continue
			}
			if err := q.UpsertOwnershipConflict(ctx, db.UpsertOwnershipConflictParams{AnimeID: an.ID, AnidbAid: an.AnidbAid.Int64, StorageRootID: o.RootID,
				ShowFolder: o.ShowFolder, SeasonFolder: o.SeasonFolder, ViaAid: int64(o.ViaAID), Relation: o.Relation, DetectedAt: now}); err != nil {
				return err
			}
			if known {
				continue // the same conflict, seen at another place
			}
			ch.Raised++
			if err := st.Emit(ctx, q, "ownership.conflict", map[string]any{"anime_id": an.ID, "aid": an.AnidbAid.Int64, "title": an.MainTitle,
				"root": o.Root, "show_folder": o.ShowFolder, "season_folder": o.SeasonFolder, "via_aid": o.ViaAID, "relation": o.Relation, "assets": an.Assets}); err != nil {
				return err
			}
		}
		gone := make([]db.ListOwnershipConflictsRow, 0, len(have))
		for _, c := range have {
			gone = append(gone, c)
		}
		sort.Slice(gone, func(i, j int) bool { return gone[i].AnimeID < gone[j].AnimeID })
		for _, c := range gone {
			if err := q.DeleteOwnershipConflict(ctx, c.AnimeID); err != nil {
				return err
			}
			ch.Resolved++
			if err := st.Emit(ctx, q, "ownership.resolved", map[string]any{"anime_id": c.AnimeID, "aid": c.AnidbAid, "title": c.MainTitle}); err != nil {
				return err
			}
		}
		return nil
	})
	return ch, err
}

// refreshOwnershipLogged is RefreshOwnership for callers whose own work
// already succeeded: a failure is logged, not returned.
func (a *App) refreshOwnershipLogged(ctx context.Context) {
	if ch, err := a.RefreshOwnership(ctx); err != nil {
		a.Log.Error("refresh ownership conflicts", "error", err)
	} else if ch.Raised > 0 {
		a.Log.Warn("library anime are owned by a reference library", "raised", ch.Raised, "conflicts", ch.Conflicts)
	}
}

// ReferenceScanResult is the stored result of a reference scan.
type ReferenceScanResult struct {
	importer.ReferenceReport
	Ownership OwnershipChange `json:"ownership"`
}

// ScanReference lists one reference root now and refreshes the conflicts.
func (a *App) ScanReference(ctx context.Context, rootName string) (ReferenceScanResult, error) {
	var out ReferenceScanResult
	root, err := a.Store.Q().GetStorageRootByName(ctx, rootName)
	if err != nil {
		return out, fmt.Errorf("storage root %q: %w", rootName, err)
	}
	fsys, err := a.RootFS(root.ID)
	if err != nil {
		return out, err
	}
	if out.ReferenceReport, err = importer.ScanReference(ctx, fsys, a.Store, rootName); err != nil {
		return out, err
	}
	out.Ownership, err = a.RefreshOwnership(ctx)
	return out, err
}

type referencePayload struct {
	RootID int64  `json:"root_id"`
	Root   string `json:"root"`
}

// EnqueueReferenceScan queues a listing of a reference root.
func (a *App) EnqueueReferenceScan(ctx context.Context, root db.StorageRoot) (int64, bool, error) {
	if root.Kind != importer.RootReference {
		return 0, false, fmt.Errorf("storage root %q is a %s root, not a reference root", root.Name, root.Kind)
	}
	return a.enqueue(ctx, KindScanReference, importer.ReferenceDedupeKey(root.ID), referencePayload{RootID: root.ID, Root: root.Name}, store.EnqueueOptions{})
}

func (a *App) runReferenceScan(ctx context.Context, j worker.Job) (any, error) {
	var p referencePayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	root, err := a.Store.Q().GetStorageRoot(ctx, p.RootID)
	if err != nil {
		return nil, worker.Permanent(fmt.Errorf("storage root %d: %w", p.RootID, err))
	}
	return a.ScanReference(ctx, root.Name)
}

// referenceSchedules: one listing per reference root per scan interval.
// Unlike a library scan it needs no dataset.
func (a *App) referenceSchedules(ctx context.Context, roots []db.StorageRoot, every time.Duration) []worker.Schedule {
	var out []worker.Schedule
	for _, r := range roots {
		if r.Kind == importer.RootReference {
			out = append(out, worker.Schedule{Kind: KindScanReference, DedupeKey: importer.ReferenceDedupeKey(r.ID),
				Payload: referencePayload{RootID: r.ID, Root: r.Name}, Every: every})
		}
	}
	return out
}
