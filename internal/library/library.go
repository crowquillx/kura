// Package library plans the published tree of a presentation. Mode
// "franchise" is one show folder per franchise with one season per AniDB
// anime in it; mode "anidb" is one show folder per AniDB anime. Episodes
// are numbered as AniDB numbers them, each a symlink straight to the
// content in the media server's namespace. The package produces a
// publish.Desired; the publisher applies it.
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
	// AddedAt is when the anime row was made (anime.created_at).
	AddedAt string
	// Pending is true while the anime's relations are not known yet: no
	// metadata refresh has read it. A plan in mode "franchise" starts no
	// new show whose members are all pending; they wait for a later
	// publish, as their relations may put them into a stored show. The
	// application sets it only for a while after AddedAt.
	Pending bool
	// Last is the highest known episode number per kind (datasets and the
	// episodes table); it fixes the zero padding.
	Last map[domain.EpKind]int
	// Meta is the anime's metadata, merged from the sources Kura has; nil
	// until something was fetched. In mode "anidb" it changes sidecar files
	// only. In mode "franchise" its title and start date are also read when
	// a show or a season is assigned for the first time; what was assigned
	// is stored and no later change of the metadata moves it.
	Meta *Meta
	// Group is the franchise the anime belongs to: anime with the same
	// non-zero Group form one show in mode "franchise". 0 means the anime
	// is a show of its own.
	Group int
	// TMDBSeries is the TMDB series the datasets tie the anime to, "" when
	// they name none. Only show ID mode "tmdb" reads it.
	TMDBSeries string
	// TMDBSeason is the season of TMDBSeries that holds every regular
	// episode of the anime under its AniDB number and nothing else
	// (mapping.Index.TMDBSeasonExact); 0 when none does. TMDBPlaced is
	// true when the datasets place a regular episode of the anime in a
	// numbered season of TMDBSeries at all, and TMDBSeasons lists the
	// numbered seasons of TMDBSeries they place regular episodes in. Mode
	// tmdb reads them (TMDBLayoutProblem).
	TMDBSeason  int
	TMDBPlaced  bool
	TMDBSeasons []int
	// OwnedBy names the reference library that holds the anime or a member
	// of its franchise, "" when none does. Only show ID mode "tmdb" reads
	// it.
	OwnedBy string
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
	// Unreferenced: no link of an external library points at the asset any
	// more and Kura did not acquire it, so the manager of that library has
	// stopped using the file.
	Unreferenced bool
	// Broken: the asset's backend still reports it broken after a recheck
	// and a re-add of the same release, and a replacement is wanted. It
	// keeps its link until another available asset of the episode exists.
	Broken bool
}

// The presentation modes.
const (
	ModeAniDB     = "anidb"
	ModeFranchise = "franchise"
)

// ValidMode reports whether mode names a presentation mode.
func ValidMode(mode string) bool { return mode == ModeAniDB || mode == ModeFranchise }

// Inputs is everything Plan reads. Plan is a pure function of it.
type Inputs struct {
	Anime        []Anime
	Items        []Item
	Now          time.Time
	MissingGrace time.Duration // 0 means DefaultMissingGrace
	// Mode is the presentation mode; "" means ModeAniDB.
	Mode string
	// Layout is what a franchise presentation has stored: its shows and
	// the season of every anime placed so far.
	Layout Layout
	// ShowIDMode is the presentation's show ID mode (ShowIDNone,
	// ShowIDSyntheticIMDb or ShowIDTMDB); "" means ShowIDNone. Only mode
	// "franchise" reads it.
	ShowIDMode string
	// SeasonOrder is the presentation's season order mode
	// (SeasonOrderRelease or SeasonOrderFrozen); "" means release. Only
	// mode "franchise" reads it.
	SeasonOrder string
	// TargetHealthy reports whether a link target lies on a healthy
	// storage root. A show is put into release order only when every link
	// of it does. nil means every target is healthy.
	TargetHealthy func(target string) bool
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

// DeferredAnime is an anime a plan did not place yet (Report.Deferred).
type DeferredAnime struct {
	AnimeID int64  `json:"anime_id"`
	AID     int    `json:"aid"`
	Title   string `json:"title"`
}

// Report explains a plan.
type Report struct {
	Shows    int `json:"shows"`
	Links    int `json:"links"`
	Sidecars int `json:"sidecars"`
	// Alternates: assets covering an episode another asset is published for.
	Alternates []Alternate `json:"alternates,omitempty"`
	// UnpublishedKinds counts identified episodes that are not published:
	// in mode "anidb" credits, trailers, parodies and others; in mode
	// "franchise" an episode whose number does not fit its Season 00 range.
	UnpublishedKinds map[string]int `json:"unpublished_kinds,omitempty"`
	// MissingKept: links kept for missing assets inside the grace period.
	// MissingExpired: assets dropped because the grace period passed.
	// MountUnavailableKept: links kept while their mount is down.
	MissingKept    int `json:"missing_kept"`
	MissingExpired int `json:"missing_expired"`
	// MissingReplaced: missing assets inside the grace period that are not
	// published because available assets cover all their episodes.
	MissingReplaced      int `json:"missing_replaced"`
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
	// NewShows and NewSeasons are the shows and seasons this plan assigned
	// in mode "franchise". They must be stored before the plan is applied
	// (StoreLayout), and are then never assigned again.
	NewShows   []NewShow   `json:"new_shows,omitempty"`
	NewSeasons []NewSeason `json:"new_seasons,omitempty"`
	// Deferred lists the anime this plan did not place, because they would
	// have started a new show while their relations are not known
	// (Anime.Pending). Their links wait for a later publish.
	Deferred []DeferredAnime `json:"deferred_new_shows,omitempty"`
	// OutOfOrder lists the seasons of every show whose season numbers do
	// not follow the order of release and that this plan does not
	// renumber: the presentation's season order is frozen, or a mount the
	// show's links point at is not healthy (OrderHeld). A show in manual
	// order is not listed.
	OutOfOrder []SeasonOrder `json:"out_of_order_seasons,omitempty"`
	// Reordered lists the stored shows this plan put into the order of
	// release (ADR 0026). The moves must be stored before the plan is
	// applied (StoreLayout), as NewSeasons are.
	Reordered []ShowReorder `json:"reordered_shows,omitempty"`
	// OrderHeld lists the shows in mode release that are out of order and
	// that this plan did not renumber, and why.
	OrderHeld []OrderHeld `json:"order_held,omitempty"`
	// TitleChanges lists stored show and season titles that differ from
	// what the metadata gives now. Renaming is an explicit action.
	TitleChanges []TitleChange `json:"title_changes,omitempty"`
	// ShowIDErrors lists the shows whose show ID mode could not be
	// honoured: their tvshow.nfo carries no provider ID, and Error says
	// why.
	ShowIDErrors []ShowIDError `json:"show_id_errors,omitempty"`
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

// better reports whether a is preferred over b: a manual pin, then an
// available asset before one in any other state, then one its backend does
// not report broken past a recheck, then an asset a library
// link still points at before an unreferenced one, then the higher quality
// score when both assets have one, then the older heuristics: higher
// resolution, higher release version, larger size, lower asset ID. The
// score outranks the heuristics because it is the profile's own judgement
// of the release; an asset that was never scored is compared by the
// heuristics alone.
//
// An unreferenced asset is a file the external manager replaced: whatever
// its release looks like, the manager's current choice wins. (A missing
// asset that an available one can replace never gets here: Plan drops it.)
func better(a, b *unit) bool {
	aa, ba := a.item.State == "available", b.item.State == "available"
	switch {
	case a.item.Manual != b.item.Manual:
		return a.item.Manual
	case aa != ba:
		return aa
	case a.item.Broken != b.item.Broken:
		return !a.item.Broken
	case a.item.Unreferenced != b.item.Unreferenced:
		return !a.item.Unreferenced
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

// selection is what selectUnits decided for one anime.
type selection struct {
	published []*unit
	alts      map[*unit][]int64
}

// selectUnits picks the assets to publish for one anime: the best asset
// first, an asset being published when none of its episodes is already
// covered. A blocked asset that is the only one for some episode is
// published too, so no identified episode goes without a link.
func selectUnits(a *Anime, us []*unit, rep *Report) selection {
	for _, u := range us {
		sort.Ints(u.numbers)
	}
	sort.SliceStable(us, func(i, j int) bool { return better(us[i], us[j]) })
	type ek struct {
		kind domain.EpKind
		n    int
	}
	owner := map[ek]*unit{}
	sel := selection{alts: map[*unit][]int64{}}
	var blocked []*unit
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
		sel.published = append(sel.published, u)
	}
	for _, u := range blocked {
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
			sel.published = append(sel.published, u)
			rep.Notes = append(rep.Notes, Note{AID: a.AID, AssetID: u.item.AssetID,
				What: "multi-episode file overlaps a preferred single-episode file; both are published"})
			continue
		}
		o := owner[ek{u.kind, u.numbers[0]}]
		sel.alts[o] = append(sel.alts[o], u.item.AssetID)
	}
	return sel
}

// place says where the links of one anime go.
type place struct {
	folder string // show folder
	title  string // title in file names
	// tagged adds the AniDB identity tag after the SxxEyy token.
	tagged bool
	// number maps an AniDB episode to the season, the episode number and
	// the zero padding it is published with; ok is false for an episode
	// that is not published.
	number func(kind domain.EpKind, n int) (season, number, width int, ok bool)
}

// emitted is what emit wrote for one anime.
type emitted struct {
	links   int
	seasons map[int]bool
}

// emit writes the links of one anime, with the .nfo and the thumbnail of
// each episode that has metadata, into des.
func emit(a *Anime, pl place, sel selection, des *publish.Desired, rep *Report, used map[string]bool) emitted {
	out := emitted{seasons: map[int]bool{}}
	for _, u := range sel.published {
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
		season, first, w, ok := pl.number(u.kind, nums[0])
		if !ok {
			rep.UnpublishedKinds[string(u.kind)] += len(u.numbers)
			rep.Notes = append(rep.Notes, Note{AID: a.AID, AssetID: u.item.AssetID,
				What: fmt.Sprintf("episode %s has no number in Season 00; not published", episodesLabel(u.kind, nums[:1]))})
			continue
		}
		// Silo reads "S01E01-E02" as episodes 1 to 2 (nextEpisodeInRange
		// in its internal/naming/episode.go) and accepts up to five
		// digits after E.
		token := fmt.Sprintf(" - S%02dE%0*d", season, w, first)
		if len(nums) > 1 {
			if _, last, _, ok := pl.number(u.kind, nums[len(nums)-1]); ok && last == first+len(nums)-1 {
				token += fmt.Sprintf("-E%0*d", w, last)
			} else {
				nums = nums[:1]
			}
		}
		if pl.tagged {
			token += EpisodeTag(a.AID, episodesLabel(u.kind, nums))
		}
		ext := ".mkv"
		if i := strings.LastIndexByte(u.item.Target, '.'); i > strings.LastIndexByte(u.item.Target, '/') {
			ext = strings.ToLower(u.item.Target[i:])
		}
		// The title is cut, never the token: the numbers and the identity
		// always survive. The longest sidecar name is the stem plus
		// "-thumb.jpeg".
		const sidecarRoom = len("-thumb.jpeg")
		name := truncateBytes(pl.title, MaxNameBytes-len(token)-max(len(ext), sidecarRoom)) + token
		stem := fmt.Sprintf("%s/Season %02d/%s", pl.folder, season, name)
		if used[stem] {
			continue
		}
		used[stem] = true
		des.Links = append(des.Links, publish.Link{RelPath: stem + ext, Target: u.item.Target,
			Key: domain.EpisodeKeyPrefix(a.AID, a.ID) + episodesLabel(u.kind, nums)})
		out.links++
		out.seasons[season] = true
		// The episode's .nfo sits beside the link under the link's base
		// name, which is where Silo looks for it. A file that covers
		// several episodes gets the first one's: Silo reads one
		// <episodedetails> per file.
		if em, ok := a.Meta.episode(u.kind, nums[0]); ok {
			label := episodesLabel(u.kind, nums[:1])
			if em.worthAnNFO() {
				des.Files = append(des.Files, publish.Sidecar{RelPath: stem + ".nfo",
					Content: EpisodeNFO(season, first, em), Key: fmt.Sprintf("nfo:ep:%d:%s", a.AID, label)})
			}
			if em.Thumb.ok() {
				des.Files = append(des.Files, publish.Sidecar{RelPath: stem + "-thumb." + em.Thumb.Ext,
					Content: em.Thumb.Data, Key: fmt.Sprintf("thumb:ep:%d:%s", a.AID, label)})
			}
		}
		switch u.item.State {
		case "missing":
			rep.MissingKept++
		case "mount_unavailable":
			rep.MountUnavailableKept++
		}
		if l := sel.alts[u]; len(l) > 0 {
			sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
			rep.Alternates = append(rep.Alternates, Alternate{AID: a.AID, Episodes: episodesLabel(u.kind, u.numbers), Published: u.item.AssetID, Alternates: l})
		}
	}
	return out
}

// Plan builds the desired tree.
//
// Link names carry no release details, so replacing an asset with a better
// one retargets the same path. One asset is published per episode; the rest
// are reported as alternates. An asset on an unavailable mount keeps its
// link. A missing asset keeps it until the grace period has passed, but only
// while no available asset covers its episodes: the grace period exists to
// ride out a file that may come back, not to hold a dangling link when a
// replacement is there.
func Plan(in Inputs) (publish.Desired, Report) {
	grace := in.MissingGrace
	if grace == 0 {
		grace = DefaultMissingGrace
	}
	franchise := in.Mode == ModeFranchise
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
		// Mode "franchise" publishes every kind, as the plugin it mirrors
		// does; mode "anidb" publishes regular episodes and specials.
		if _, ok := seasonOf(it.Kind); !ok && !franchise {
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

	// A missing asset whose every episode an available asset covers is not
	// published, grace period or not.
	type ek struct {
		anime int64
		kind  domain.EpKind
		n     int
	}
	covered := map[ek]bool{}
	for k, u := range units {
		if u.item.State == "available" {
			for _, n := range u.numbers {
				covered[ek{k.anime, u.kind, n}] = true
			}
		}
	}
	for id, us := range perAnime {
		kept := us[:0]
		for _, u := range us {
			replaced := u.item.State == "missing"
			for _, n := range u.numbers {
				replaced = replaced && covered[ek{id, u.kind, n}]
			}
			if replaced {
				rep.MissingReplaced++
				continue
			}
			kept = append(kept, u)
		}
		perAnime[id] = kept
	}

	ids := make([]int64, 0, len(perAnime))
	for id := range perAnime {
		if animeByID[id] == nil {
			rep.Provisional++
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	sels := map[int64]selection{}
	for _, id := range ids {
		sels[id] = selectUnits(animeByID[id], perAnime[id], &rep)
	}
	if franchise {
		planFranchise(in, ids, animeByID, sels, &des, &rep)
	} else {
		planAniDB(in, ids, animeByID, sels, &des, &rep)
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

// planAniDB lays out mode "anidb": one show folder per anime, regular
// episodes in Season 01 and specials in Season 00.
func planAniDB(in Inputs, ids []int64, animeByID map[int64]*Anime, sels map[int64]selection, des *publish.Desired, rep *Report) {
	// Folder names already assigned, so a new untagged name cannot collide.
	takenFolders := map[string]bool{}
	for _, a := range in.Anime {
		if a.FolderName != "" {
			takenFolders[a.FolderName] = true
		}
	}
	used := map[string]bool{}
	for _, id := range ids {
		a := animeByID[id]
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
		pl := place{folder: folder, title: folderTitle(folder), number: func(kind domain.EpKind, n int) (int, int, int, bool) {
			season, ok := seasonOf(kind)
			return season, n, width(a.Last[kind]), ok
		}}
		out := emit(a, pl, sels[id], des, rep, used)
		if out.links == 0 {
			continue
		}
		rep.Shows++
		nfoKey := fmt.Sprintf("nfo:%d", a.AID)
		if a.AID == 0 {
			rep.ProvisionalShows++
			nfoKey = fmt.Sprintf("nfo:p%d", a.ID)
		}
		des.Files = append(des.Files, publish.Sidecar{RelPath: folder + "/tvshow.nfo", Content: tvShowNFO(*a, in.Now), Key: nfoKey})
		if a.Meta == nil {
			continue
		}
		for _, season := range []int{0, 1} {
			if !out.seasons[season] {
				continue
			}
			des.Files = append(des.Files, publish.Sidecar{RelPath: fmt.Sprintf("%s/Season %02d/season.nfo", folder, season),
				Content: SeasonNFO(season, a), Key: fmt.Sprintf("nfo:season:%d:%d", a.AID, season)})
			// A season folder has a poster only when TMDB has one for it;
			// otherwise the media server shows the show's.
			img := a.Meta.SeasonPoster
			if season == 0 {
				img = a.Meta.SpecialsPoster
			}
			if img.ok() {
				des.Files = append(des.Files, publish.Sidecar{RelPath: fmt.Sprintf("%s/Season %02d/poster.%s", folder, season, img.Ext),
					Content: img.Data, Key: fmt.Sprintf("poster:%d:%d", a.AID, season)})
			}
		}
		for _, art := range []struct {
			name string
			img  Image
		}{{"poster", a.Meta.poster()}, {"fanart", a.Meta.Fanart}, {"banner", a.Meta.Banner}, {"clearlogo", a.Meta.Logo}} {
			if art.img.ok() {
				des.Files = append(des.Files, publish.Sidecar{RelPath: folder + "/" + art.name + "." + art.img.Ext,
					Content: art.img.Data, Key: fmt.Sprintf("%s:%d", art.name, a.AID)})
			}
		}
	}
}
