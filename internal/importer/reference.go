package importer

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// RootReference is the storage-root kind of a reference library: a library
// another tool owns. Kura lists its directories and nothing else.
const RootReference = "reference"

// ReferenceJobKind is the jobs.kind of a scan of one reference root.
const ReferenceJobKind = "scan_reference"

// ReferenceDedupeKey is the jobs.dedupe_key of a scan of one reference root.
func ReferenceDedupeKey(rootID int64) string { return fmt.Sprintf("%s:%d", ReferenceJobKind, rootID) }

// referenceDepth is how many directory levels below the root are listed:
// the root, its show folders and their season folders.
const referenceDepth = 2

// Lister is the whole of what a reference scan may do to a filesystem. A
// reference library is somebody else's: its links are never read and what
// they point at is never statted, so the scanner is not handed the methods
// that would.
type Lister interface {
	ReadDir(ctx context.Context, path string) ([]fsmeta.Entry, error)
}

// ReferenceReport describes one scan of a reference root.
type ReferenceReport struct {
	Root        string   `json:"root"`
	Directories int      `json:"directories_listed"`
	Names       int      `json:"names_seen"`
	Entries     int      `json:"entries"`
	Added       int      `json:"added"`
	Removed     int      `json:"removed"`
	WalkErrors  []string `json:"walk_errors,omitempty"`
	// Held says why entries that were not seen again were kept: a listing
	// failed, or the root came back empty, which is what a library on a
	// mount that is down looks like.
	Held string `json:"held,omitempty"`
}

// Changed reports whether the scan wrote anything but its run record.
func (r ReferenceReport) Changed() bool { return r.Added+r.Removed > 0 }

// ReferenceAID reads the AniDB ID out of one file or folder name: the tags
// "[AniDB Anime=N]", "[anidb-N]", "{anidb-N}" and the other spellings the
// release-name parser knows. 0 means the name carries none.
func ReferenceAID(name string) int {
	if !strings.Contains(strings.ToLower(name), "anidb") {
		return 0
	}
	aid, err := strconv.Atoi(parse.Parse(name).IDs["anidb"])
	if err != nil || aid <= 0 {
		return 0
	}
	return aid
}

type refKey struct {
	aid          int
	show, season string
}

// walkReference lists a reference tree and returns the (anime, show folder,
// season folder) triples its names carry. Only directories are descended
// into: a symlink is a name and nothing more.
func walkReference(ctx context.Context, fsys Lister, root string, rep *ReferenceReport) (map[refKey]bool, error) {
	found := map[refKey]bool{}
	var walk func(dir string, parts []string) error
	walk = func(dir string, parts []string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := fsys.ReadDir(ctx, dir)
		if err != nil {
			if len(parts) == 0 {
				return fmt.Errorf("list reference root: %w", err)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rep.WalkErrors = append(rep.WalkErrors, fmt.Sprintf("%s: %v", strings.Join(parts, "/"), err))
			return nil
		}
		rep.Directories++
		for _, e := range entries {
			rep.Names++
			here := append(append([]string(nil), parts...), e.Name)
			if aid := ReferenceAID(e.Name); aid > 0 {
				k := refKey{aid: aid, show: here[0]}
				switch {
				case len(here) == 2 && e.Type == fsmeta.TypeDir:
					k.season = here[1]
				case len(here) > 2:
					k.season = here[1]
				}
				found[k] = true
			}
			if e.Type == fsmeta.TypeDir && len(here) <= referenceDepth {
				if err := walk(path.Join(dir, e.Name), here); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return found, walk(root, nil)
}

// ScanReference lists one reference root and makes reference_entries equal
// to what its names say. It is idempotent: an unchanged tree writes nothing
// but the root's last_scan_at. Entries are only removed after a walk in
// which every listing answered and the root was not empty.
func ScanReference(ctx context.Context, fsys Lister, st *store.Store, rootName string) (ReferenceReport, error) {
	rep := ReferenceReport{Root: rootName}
	root, err := st.Q().GetStorageRootByName(ctx, rootName)
	if err != nil {
		return rep, fmt.Errorf("importer: storage root %q: %w", rootName, err)
	}
	if root.Kind != RootReference {
		return rep, fmt.Errorf("importer: %q is not a reference storage root", rootName)
	}
	found, err := walkReference(ctx, fsys, root.Path, &rep)
	if err != nil {
		return rep, err
	}
	rep.Entries = len(found)
	err = st.Tx(ctx, func(q *db.Queries) error {
		old, err := q.ListReferenceEntriesOfRoot(ctx, root.ID)
		if err != nil {
			return err
		}
		switch {
		case len(rep.WalkErrors) > 0:
			rep.Held = "a directory could not be listed"
		case rep.Names == 0 && len(old) > 0:
			rep.Held = "the root is empty"
		}
		have := map[refKey]bool{}
		now := st.Now()
		for _, o := range old {
			k := refKey{aid: int(o.AnidbAid), show: o.ShowFolder, season: o.SeasonFolder}
			have[k] = true
			if found[k] || rep.Held != "" {
				continue
			}
			if err := q.DeleteReferenceEntry(ctx, o.ID); err != nil {
				return err
			}
			rep.Removed++
		}
		for _, k := range sortedRefKeys(found) {
			if have[k] {
				continue
			}
			if err := q.InsertReferenceEntry(ctx, db.InsertReferenceEntryParams{StorageRootID: root.ID, AnidbAid: int64(k.aid), ShowFolder: k.show,
				SeasonFolder: k.season, FirstSeenAt: now}); err != nil {
				return err
			}
			rep.Added++
		}
		if rep.Changed() {
			if err := st.Emit(ctx, q, "reference.scanned", map[string]any{"root": root.Name, "root_id": root.ID, "entries": rep.Entries,
				"added": rep.Added, "removed": rep.Removed}); err != nil {
				return err
			}
		}
		return q.SetStorageRootScanned(ctx, db.SetStorageRootScannedParams{LastScanAt: store.NullString(now), ID: root.ID})
	})
	return rep, err
}

func sortedRefKeys(m map[refKey]bool) []refKey {
	out := make([]refKey, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.show != b.show:
			return a.show < b.show
		case a.season != b.season:
			return a.season < b.season
		}
		return a.aid < b.aid
	})
	return out
}
