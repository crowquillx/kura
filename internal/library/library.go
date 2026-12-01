// Package library plans the published tree of a presentation. For mode
// "anidb" that is one show folder per AniDB anime, with episodes numbered as
// AniDB numbers them, each a symlink straight to the content in the media
// server's namespace. The package produces a publish.Desired; the publisher
// applies it.
package library

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/publish"
)

// DefaultMissingGrace is how long the link of a missing asset is kept.
const DefaultMissingGrace = 72 * time.Hour

// Anime is one show as the planner sees it.
type Anime struct {
	ID int64
	// AID is 0 for a provisional entry: an anime a person created for a
	// show the datasets do not know. It is published like any other, under
	// a folder without an AniDB tag, and keeps that folder when it is later
	// bound to an AniDB anime.
	AID           int
	Title         string
	OriginalTitle string
	Year          int
	// FolderName is the stored folder name, empty until first publish.
	FolderName string
	// Last is the highest known episode number per kind (datasets and the
	// episodes table); it fixes the zero padding.
	Last map[domain.EpKind]int
	// Meta is the anime's AniDB metadata, nil until it was fetched. It
	// changes sidecar files only: no link name, link target or folder name
	// is derived from it.
	Meta *Meta
}

// Item is one (asset, episode) pair with a current auto or confirmed
// identification.
type Item struct {
	AssetID      int64
	AnimeID      int64
	Kind         domain.EpKind
	Number       int
	Target       string // content path in the media server's namespace
	State        string // available, missing, mount_unavailable
	MissingSince time.Time
	Resolution   int
	Version      int
	Size         int64
	Manual       bool
	// Score is the quality score the asset's release got from a profile;
	// HasScore is false for an asset that was never scored.
	Score    int64
	HasScore bool
}

// Inputs is everything Plan reads. Plan is a pure function of it.
type Inputs struct {
	Anime        []Anime
	Items        []Item
	Now          time.Time
	MissingGrace time.Duration // 0 means DefaultMissingGrace
}

// Alternate lists the assets that cover an episode but are not published.
type Alternate struct {
	AID        int     `json:"aid"`
	Episodes   string  `json:"episodes"`
	Published  int64   `json:"published_asset"`
	Alternates []int64 `json:"alternate_assets"`
}

// Note is something the plan could not express in the tree.
type Note struct {
	AID     int    `json:"aid"`
	AssetID int64  `json:"asset_id"`
	What    string `json:"what"`
}

// Report explains a plan.
type Report struct {
	Shows    int `json:"shows"`
	Links    int `json:"links"`
	Sidecars int `json:"sidecars"`
	// Alternates: assets covering an episode another asset is published for.
	Alternates []Alternate `json:"alternates,omitempty"`
	// UnpublishedKinds counts identified episodes of kinds this slice does
	// not publish: credits, trailers, parodies, others.
	UnpublishedKinds map[string]int `json:"unpublished_kinds,omitempty"`
	// MissingKept: links kept for missing assets inside the grace period.
	// MissingExpired: assets dropped because the grace period passed.
	// MountUnavailableKept: links kept while their mount is down.
	MissingKept          int `json:"missing_kept"`
	MissingExpired       int `json:"missing_expired"`
	MountUnavailableKept int `json:"mount_unavailable_kept"`
	// Provisional counts items skipped because their anime row is unknown
	// to the planner. Provisional anime are published since 2026-11-30 and
	// are counted in ProvisionalShows.
	Provisional      int    `json:"provisional_anime_skipped"`
	ProvisionalShows int    `json:"provisional_anime"`
	Notes            []Note `json:"notes,omitempty"`
	// NewFolderNames holds folder names assigned by this plan, by anime row
	// ID. They must be stored before the plan is applied.
	NewFolderNames map[int64]string `json:"new_folder_names,omitempty"`
}

// SanitizeTitle makes a title safe as one path component on common
// filesystems: ": " becomes " - ", the characters <>:"/\|?* and control
// characters become spaces, runs of spaces collapse, and leading or trailing
// dots and spaces are removed.
func SanitizeTitle(title string) string {
	title = strings.ReplaceAll(title, ": ", " - ")
	var sb strings.Builder
	space := true
	for _, r := range title {
		if strings.ContainsRune(`<>:"/\|?*`, r) || unicode.IsControl(r) || unicode.IsSpace(r) {
			if !space {
				sb.WriteByte(' ')
				space = true
			}
			continue
		}
		sb.WriteRune(r)
		space = false
	}
	out := strings.Trim(sb.String(), " .")
	if out == "" {
		return "Anime"
	}
	return out
}

// FolderName is the show folder for an AniDB anime.
func FolderName(title string, aid int) string {
	return fmt.Sprintf("%s [anidb-%d]", SanitizeTitle(title), aid)
}

// folderTitle is the title part of a stored folder name.
func folderTitle(folder string) string {
	for _, tag := range []string{" [anidb-", " [provisional-"} {
		if i := strings.LastIndex(folder, tag); i > 0 {
			return folder[:i]
		}
	}
	return folder
}

func width(last int) int {
	if w := len(strconv.Itoa(last)); w > 2 {
		return w
	}
	return 2
}

// seasonOf maps an AniDB kind to the season it is published in.
func seasonOf(k domain.EpKind) (season int, ok bool) {
	switch k {
	case domain.KindRegular:
		return 1, true
	case domain.KindSpecial:
		return 0, true
	}
	return 0, false
}

type unit struct {
	item    Item // the asset's facts; Number is the first episode
	kind    domain.EpKind
	numbers []int
}

// better reports whether a is preferred over b: a present asset before a
// missing one, then a manual pin, then the higher quality score when both
// assets have one, then the older heuristics: higher resolution, higher
// release version, larger size, lower asset ID. The score outranks the
// heuristics because it is the profile's own judgement of the release; an
// asset that was never scored is compared by the heuristics alone.
func better(a, b *unit) bool {
	am, bm := a.item.State == "missing", b.item.State == "missing"
	switch {
	case am != bm:
		return !am
	case a.item.Manual != b.item.Manual:
		return a.item.Manual
	case a.item.HasScore && b.item.HasScore && a.item.Score != b.item.Score:
		return a.item.Score > b.item.Score
	case a.item.Resolution != b.item.Resolution:
		return a.item.Resolution > b.item.Resolution
	case a.item.Version != b.item.Version:
		return a.item.Version > b.item.Version
	case a.item.Size != b.item.Size:
		return a.item.Size > b.item.Size
	}
	return a.item.AssetID < b.item.AssetID
}

func episodesLabel(kind domain.EpKind, nums []int) string {
	first := domain.EpisodeRef{Kind: kind, Number: nums[0]}.Label()
	if len(nums) == 1 {
		return first
	}
	return first + "-" + domain.EpisodeRef{Kind: kind, Number: nums[len(nums)-1]}.Label()
}

// Plan builds the desired tree.
//
// Link names carry no release details, so replacing an asset with a better
// one retargets the same path. One asset is published per episode; the rest
// are reported as alternates. An asset on an unavailable mount keeps its
// link, and a missing asset keeps it until the grace period has passed.
func Plan(in Inputs) (publish.Desired, Report) {
	grace := in.MissingGrace
	if grace == 0 {
		grace = DefaultMissingGrace
	}
	rep := Report{UnpublishedKinds: map[string]int{}, NewFolderNames: map[int64]string{}}
	var des publish.Desired
	animeByID := map[int64]*Anime{}
	for i := range in.Anime {
		animeByID[in.Anime[i].ID] = &in.Anime[i]
	}

	// Group items into units: one per (anime, asset, kind).
	type uk struct {
		anime, asset int64
		kind         domain.EpKind
	}
	units := map[uk]*unit{}
	perAnime := map[int64][]*unit{}
	expired := map[int64]bool{}
	for _, it := range in.Items {
		if it.State == "retired" {
			continue
		}
		if it.State == "missing" && !it.MissingSince.IsZero() && in.Now.Sub(it.MissingSince) > grace {
			expired[it.AssetID] = true
			continue
		}
		if _, ok := seasonOf(it.Kind); !ok {
			rep.UnpublishedKinds[string(it.Kind)]++
			continue
		}
		k := uk{it.AnimeID, it.AssetID, it.Kind}
		u := units[k]
		if u == nil {
			u = &unit{item: it, kind: it.Kind}
			units[k] = u
			perAnime[it.AnimeID] = append(perAnime[it.AnimeID], u)
		}
		u.numbers = append(u.numbers, it.Number)
	}
	rep.MissingExpired = len(expired)

	// Folder names already assigned, so a new untagged name cannot collide.
	takenFolders := map[string]bool{}
	for _, a := range in.Anime {
		if a.FolderName != "" {
			takenFolders[a.FolderName] = true
		}
	}
	ids := make([]int64, 0, len(perAnime))
	for id := range perAnime {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		a := animeByID[id]
		if a == nil {
			rep.Provisional++
			continue
		}
		folder := a.FolderName
		if folder == "" {
			if a.AID != 0 {
				folder = FolderName(a.Title, a.AID)
			} else {
				// No AniDB ID, so no tag. The name must not collide with
				// another show's folder; an AniDB folder always carries
				// its tag, so only another untagged one can.
				folder = SanitizeTitle(a.Title)
				if takenFolders[folder] {
					folder = fmt.Sprintf("%s [provisional-%d]", folder, a.ID)
				}
			}
			rep.NewFolderNames[a.ID] = folder
		}
		takenFolders[folder] = true
		title := folderTitle(folder)
		us := perAnime[id]
		for _, u := range us {
			sort.Ints(u.numbers)
		}
		sort.SliceStable(us, func(i, j int) bool { return better(us[i], us[j]) })

		// Best asset first; an asset is published when none of its episodes
		// is already covered.
		type ek struct {
			kind domain.EpKind
			n    int
		}
		owner := map[ek]*unit{}
		var published, blocked []*unit
		for _, u := range us {
			free := true
			for _, n := range u.numbers {
				if owner[ek{u.kind, n}] != nil {
					free = false
				}
			}
			if !free {
				blocked = append(blocked, u)
				continue
			}
			for _, n := range u.numbers {
				owner[ek{u.kind, n}] = u
			}
			published = append(published, u)
		}
		alts := map[*unit][]int64{}
		for _, u := range blocked {
			// A blocked asset that is the only one for some episode is
			// published too, so no identified episode goes without a link.
			uncovered := false
			for _, n := range u.numbers {
				if owner[ek{u.kind, n}] == nil {
					uncovered = true
				}
			}
			if uncovered {
				for _, n := range u.numbers {
					if owner[ek{u.kind, n}] == nil {
						owner[ek{u.kind, n}] = u
					}
				}
				published = append(published, u)
				rep.Notes = append(rep.Notes, Note{AID: a.AID, AssetID: u.item.AssetID,
					What: "multi-episode file overlaps a preferred single-episode file; both are published"})
				continue
			}
			o := owner[ek{u.kind, u.numbers[0]}]
			alts[o] = append(alts[o], u.item.AssetID)
		}

		used := map[string]bool{}
		seasons := map[int]bool{}
		for _, u := range published {
			season, _ := seasonOf(u.kind)
			w := width(a.Last[u.kind])
			nums := u.numbers
			consecutive := true
			for i := 1; i < len(nums); i++ {
				if nums[i] != nums[i-1]+1 {
					consecutive = false
				}
			}
			if !consecutive {
				rep.Notes = append(rep.Notes, Note{AID: a.AID, AssetID: u.item.AssetID,
					What: fmt.Sprintf("covers non-consecutive episodes %v; published under the first only", nums)})
				nums = nums[:1]
			}
			// Silo reads "S01E01-E02" as episodes 1 to 2 (nextEpisodeInRange
			// in its internal/naming/episode.go) and accepts up to five
			// digits after E.
			name := fmt.Sprintf("%s - S%02dE%0*d", title, season, w, nums[0])
			if len(nums) > 1 {
				name += fmt.Sprintf("-E%0*d", w, nums[len(nums)-1])
			}
			ext := ".mkv"
			if i := strings.LastIndexByte(u.item.Target, '.'); i > strings.LastIndexByte(u.item.Target, '/') {
				ext = strings.ToLower(u.item.Target[i:])
			}
			rel := fmt.Sprintf("%s/Season %02d/%s%s", folder, season, name, ext)
			if used[strings.TrimSuffix(rel, ext)] {
				continue
			}
			used[strings.TrimSuffix(rel, ext)] = true
			des.Links = append(des.Links, publish.Link{RelPath: rel, Target: u.item.Target,
				Key: domain.EpisodeKeyPrefix(a.AID, a.ID) + episodesLabel(u.kind, nums)})
			seasons[season] = true
			// The episode's .nfo sits beside the link under the link's
			// base name, which is where Silo looks for it. A file that
			// covers several episodes gets the first one's: Silo reads one
			// <episodedetails> per file.
			if em, ok := a.Meta.episode(u.kind, nums[0]); ok {
				des.Files = append(des.Files, publish.Sidecar{RelPath: strings.TrimSuffix(rel, ext) + ".nfo",
					Content: EpisodeNFO(season, nums[0], em), Key: fmt.Sprintf("nfo:ep:%d:%s", a.AID, episodesLabel(u.kind, nums[:1]))})
			}
			switch u.item.State {
			case "missing":
				rep.MissingKept++
			case "mount_unavailable":
				rep.MountUnavailableKept++
			}
			if l := alts[u]; len(l) > 0 {
				sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
				rep.Alternates = append(rep.Alternates, Alternate{AID: a.AID, Episodes: episodesLabel(u.kind, u.numbers), Published: u.item.AssetID, Alternates: l})
			}
		}
		if len(published) > 0 {
			rep.Shows++
			nfoKey := fmt.Sprintf("nfo:%d", a.AID)
			if a.AID == 0 {
				rep.ProvisionalShows++
				nfoKey = fmt.Sprintf("nfo:p%d", a.ID)
			}
			des.Files = append(des.Files, publish.Sidecar{RelPath: folder + "/tvshow.nfo", Content: tvShowNFO(*a, in.Now), Key: nfoKey})
			if a.Meta != nil {
				for _, season := range []int{0, 1} {
					if seasons[season] {
						des.Files = append(des.Files, publish.Sidecar{RelPath: fmt.Sprintf("%s/Season %02d/season.nfo", folder, season),
							Content: SeasonNFO(season, a.Meta), Key: fmt.Sprintf("nfo:season:%d:%d", a.AID, season)})
					}
				}
				if len(a.Meta.Poster) > 0 && a.Meta.PosterExt != "" {
					des.Files = append(des.Files, publish.Sidecar{RelPath: folder + "/poster." + a.Meta.PosterExt,
						Content: a.Meta.Poster, Key: fmt.Sprintf("poster:%d", a.AID)})
				}
			}
		}
	}
	sort.Slice(des.Links, func(i, j int) bool { return des.Links[i].RelPath < des.Links[j].RelPath })
	sort.Slice(des.Files, func(i, j int) bool { return des.Files[i].RelPath < des.Files[j].RelPath })
	sort.Slice(rep.Alternates, func(i, j int) bool {
		x, y := rep.Alternates[i], rep.Alternates[j]
		if x.AID != y.AID {
			return x.AID < y.AID
		}
		return x.Published < y.Published
	})
	rep.Links, rep.Sidecars = len(des.Links), len(des.Files)
	return des, rep
}
