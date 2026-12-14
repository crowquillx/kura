package library

import (
	"fmt"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/publish"
)

// StoredShow is a show a franchise presentation has published before.
type StoredShow struct {
	ID     int64
	Folder string
	Title  string
	Year   int
	// IDMode overrides the presentation's show ID mode for this show; ""
	// means "as the presentation says".
	IDMode string
	// SyntheticIMDb is the show's stored synthetic IMDb ID, "" until one
	// was assigned.
	SyntheticIMDb string
	// SeasonOrder is the show's order mode: SeasonOrderRelease ("" means
	// the same) or SeasonOrderManual.
	SeasonOrder string
}

// Season order modes (ADR 0026). A presentation is in mode release (the
// default) or frozen; a show is in mode release (the default) or manual.
// In mode release a plan renumbers a show whose season numbers are not in
// the order of release; frozen is the behaviour of ADR 0015, where only the
// explicit renumber does; manual is an order a person set, which no plan
// changes.
const (
	SeasonOrderRelease = "release"
	SeasonOrderFrozen  = "frozen"
	SeasonOrderManual  = "manual"
)

// ValidPresentationSeasonOrder reports whether mode is a presentation's
// season order mode.
func ValidPresentationSeasonOrder(mode string) bool {
	return mode == SeasonOrderRelease || mode == SeasonOrderFrozen
}

// StoredSeason is the stored placement of one anime.
type StoredSeason struct {
	AnimeID int64
	ShowID  int64
	Season  int
	// Title is the title the anime's file names carry.
	Title string
}

// Layout is what a franchise presentation has stored.
type Layout struct {
	Shows   []StoredShow
	Seasons []StoredSeason
}

// NewShow is a show a plan created. Ref numbers the new shows of one plan
// from 1; NewSeason.ShowRef points at it.
type NewShow struct {
	Ref    int    `json:"ref"`
	Folder string `json:"folder_name"`
	Title  string `json:"title"`
	Year   int    `json:"year"`
}

// NewSeason is a season a plan assigned: in the stored show ShowID, or in
// the new show ShowRef.
type NewSeason struct {
	AnimeID int64  `json:"anime_id"`
	AID     int    `json:"aid"`
	ShowID  int64  `json:"show_id,omitempty"`
	ShowRef int    `json:"show_ref,omitempty"`
	Season  int    `json:"season"`
	Title   string `json:"title"`
}

// SeasonOrder is one season of a show whose numbers do not follow the order
// of first airing. Position is the place the anime has in that order,
// counted from 1.
type SeasonOrder struct {
	ShowID   int64  `json:"show_id"`
	Show     string `json:"show"`
	AnimeID  int64  `json:"anime_id"`
	AID      int    `json:"aid"`
	Title    string `json:"title"`
	Season   int    `json:"season"`
	Position int    `json:"chronological_position"`
}

// SeasonMove is one stored season a plan renumbered.
type SeasonMove struct {
	AnimeID int64  `json:"anime_id"`
	AID     int    `json:"aid"`
	Title   string `json:"title"`
	From    int    `json:"from"`
	To      int    `json:"to"`
}

// ShowReorder is a stored show whose seasons a plan put into the order of
// release (ADR 0026). Moves lists the stored seasons whose number changed;
// a member this plan placed is in NewSeasons with its final number.
type ShowReorder struct {
	ShowID int64        `json:"show_id"`
	Show   string       `json:"show"`
	Moves  []SeasonMove `json:"moves"`
}

// OrderHeld is a show in mode release whose seasons are not in the order
// of release and that a plan did not renumber, and why.
type OrderHeld struct {
	ShowID int64  `json:"show_id"`
	Show   string `json:"show"`
	Reason string `json:"reason"`
}

// TitleChange is a stored title that differs from what the metadata gives
// now. AnimeID is 0 for the title or the year of the show itself.
type TitleChange struct {
	ShowID  int64  `json:"show_id"`
	Show    string `json:"show"`
	AnimeID int64  `json:"anime_id,omitempty"`
	What    string `json:"what"` // "show" or "season"
	Stored  string `json:"stored"`
	Current string `json:"current"`
}

// MemberTitle is the title of an anime as a season: the title the metadata
// gives in the preferred language, else the stored main title.
func MemberTitle(a *Anime) string {
	if a.Meta != nil && a.Meta.Title != "" {
		return a.Meta.Title
	}
	return a.Title
}

// ReleaseDate is the best known start date of an anime, and where it came
// from: "" when nothing is known.
//
// The merged start date comes first; it follows metadata.source_order, the
// first source that has one supplies it. When it is only a year or a year
// and a month, or missing, the air date of the anime's earliest regular
// episode (merged in the same order) refines it if it falls in that period,
// or stands in for it. For a film, which AniDB lists with one regular
// episode, that is the release date. Last comes the year the datasets
// record. The source is the merged field's ("anidb", "anilist", "ani.zip"),
// "first_episode" for an episode's air date, or "dataset".
func ReleaseDate(a *Anime) (date, source string) {
	var start, startSrc, first string
	if m := a.Meta; m != nil {
		if len(m.StartDate) >= 4 && yearOf(m.StartDate) > 0 {
			start, startSrc = m.StartDate, m.Sources["start_date"]
		}
		for k, e := range m.Episodes {
			if k.Kind == domain.KindRegular && isoDate.MatchString(e.AirDate) && (first == "" || e.AirDate < first) {
				first = e.AirDate
			}
		}
	}
	switch {
	case isoDate.MatchString(start):
		return start, startSrc
	case first != "" && (start == "" || strings.HasPrefix(first, start)):
		return first, "first_episode"
	case start != "":
		return start, startSrc
	case a.Year > 0:
		return fmt.Sprintf("%04d", a.Year), "dataset"
	}
	return "", ""
}

// startKey orders anime by release: the best known start date, which may
// be a full date, a year and a month, or a year. An anime without any sorts
// last.
func startKey(a *Anime) string {
	if d, _ := ReleaseDate(a); d != "" {
		return d
	}
	return "9999"
}

// Before reports whether a aired before b: by start date, then by AniDB ID
// (an anime without one last), then by row ID.
func Before(a, b *Anime) bool {
	ka, kb := startKey(a), startKey(b)
	if ka != kb {
		return ka < kb
	}
	if a.AID != b.AID {
		if a.AID == 0 || b.AID == 0 {
			return b.AID == 0
		}
		return a.AID < b.AID
	}
	return a.ID < b.ID
}

// Chronological sorts anime by first airing.
func Chronological(members []*Anime) {
	sort.SliceStable(members, func(i, j int) bool { return Before(members[i], members[j]) })
}

// ShowNaming derives the title and the year of a show from its members: the
// title of the member that aired first, and the year it started in.
func ShowNaming(members []*Anime) (title string, year int) {
	if len(members) == 0 {
		return "", 0
	}
	sorted := append([]*Anime(nil), members...)
	Chronological(sorted)
	first := sorted[0]
	if k := startKey(first); k != "9999" {
		year = yearOf(k)
	}
	return MemberTitle(first), year
}

// Renumber gives the members of one show the season numbers 1 to n in the
// order of first airing.
func Renumber(members []*Anime) map[int64]int {
	sorted := append([]*Anime(nil), members...)
	Chronological(sorted)
	out := map[int64]int{}
	for i, a := range sorted {
		out[a.ID] = i + 1
	}
	return out
}

// groupKey names the franchise of an anime: its Group, or itself.
func groupKey(a *Anime) string {
	if a.Group != 0 {
		return fmt.Sprintf("g%d", a.Group)
	}
	return fmt.Sprintf("a%d", a.ID)
}

// fshow is one show while a franchise plan is built.
type fshow struct {
	id     int64 // 0 for a show this plan creates
	ref    int
	folder string
	title  string
	year   int
	// idMode and synthetic are the stored show ID mode and synthetic ID.
	idMode    string
	synthetic string
	// order is the stored season order mode of the show.
	order string
	// season number -> anime row ID, for every anime placed in the show,
	// published now or not.
	seasons map[int]int64
}

// planFranchise lays out mode "franchise": one show per franchise, one
// season per anime, every non-regular episode in the show's Season 00.
//
// A show and a season are assigned once. An anime that is not placed yet
// joins the show of the earliest placed member of its franchise, or starts
// a new show. It gets the season number of its place in the order of first
// airing when that number is free and lies between its neighbours; when
// taking that place would renumber a published season, it is appended and
// the show is reported in OutOfOrder.
func planFranchise(in Inputs, ids []int64, animeByID map[int64]*Anime, sels map[int64]selection, des *publish.Desired, rep *Report) {
	shows := map[int64]*fshow{} // stored shows by ID
	var all []*fshow
	takenFolders := map[string]bool{}
	for _, s := range in.Layout.Shows {
		sh := &fshow{id: s.ID, folder: s.Folder, title: s.Title, year: s.Year, idMode: s.IDMode, synthetic: s.SyntheticIMDb, order: s.SeasonOrder, seasons: map[int]int64{}}
		shows[s.ID] = sh
		all = append(all, sh)
		takenFolders[s.Folder] = true
	}
	type placed struct {
		show   *fshow
		season int
		title  string
	}
	where := map[int64]placed{}
	for _, s := range in.Layout.Seasons {
		sh := shows[s.ShowID]
		if sh == nil {
			continue
		}
		sh.seasons[s.Season] = s.AnimeID
		where[s.AnimeID] = placed{sh, s.Season, s.Title}
	}

	// Only an anime that has a link to publish is placed.
	groups := map[string][]*Anime{}
	for _, id := range ids {
		if len(sels[id].published) == 0 {
			continue
		}
		a := animeByID[id]
		groups[groupKey(a)] = append(groups[groupKey(a)], a)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		Chronological(groups[k])
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := groups[keys[i]][0], groups[keys[j]][0]
		return Before(a, b)
	})
	for _, k := range keys {
		members := groups[k]
		var target *fshow
		var fresh []*Anime
		for _, m := range members {
			if p, ok := where[m.ID]; ok {
				if target == nil {
					target = p.show
				}
			} else {
				fresh = append(fresh, m)
			}
		}
		if len(fresh) == 0 {
			continue
		}
		if target == nil && allPending(members) {
			// Nothing tells yet whether these belong to a stored show:
			// a show, once stored, is never moved by a plan, so it waits.
			for _, m := range members {
				rep.Deferred = append(rep.Deferred, DeferredAnime{AnimeID: m.ID, AID: m.AID, Title: MemberTitle(m)})
			}
			continue
		}
		if target == nil {
			title, year := ShowNaming(members)
			folder := RootSegment(title, year)
			if takenFolders[folder] {
				// Two franchises with one title and one year: the later
				// one carries the AniDB ID of its first member.
				first := members[0]
				tag := fmt.Sprintf(" [anidb-%d]", first.AID)
				if first.AID == 0 {
					tag = fmt.Sprintf(" [provisional-%d]", first.ID)
				}
				folder = truncateBytes(folder, MaxNameBytes-len(tag)) + tag
			}
			takenFolders[folder] = true
			target = &fshow{ref: len(rep.NewShows) + 1, folder: folder, title: title, year: year, seasons: map[int]int64{}}
			all = append(all, target)
			rep.NewShows = append(rep.NewShows, NewShow{Ref: target.ref, Folder: folder, Title: title, Year: year})
		}
		for _, m := range fresh {
			// The seasons of the neighbours in the order of first airing.
			prev, next, highest := 0, 0, 0
			for n, other := range target.seasons {
				if n > highest {
					highest = n
				}
				o := animeByID[other]
				if o == nil {
					continue
				}
				if Before(o, m) {
					if n > prev {
						prev = n
					}
				} else if next == 0 || n < next {
					next = n
				}
			}
			season := prev + 1
			if (next != 0 && season >= next) || target.seasons[season] != 0 {
				season = highest + 1
			}
			target.seasons[season] = m.ID
			title := FileTitle(MemberTitle(m))
			where[m.ID] = placed{target, season, title}
			rep.NewSeasons = append(rep.NewSeasons, NewSeason{AnimeID: m.ID, AID: m.AID, ShowID: target.id, ShowRef: target.ref, Season: season, Title: title})
		}
	}

	// Release order (ADR 0026). A stored show in mode release whose season
	// numbers do not follow the order of release is renumbered 1 to n here,
	// links and Season 00 numbers with it, unless the presentation is
	// frozen or a link of the show points at a mount that is not healthy:
	// the publisher holds back the operations of such a link, and the show
	// would be half moved. A season whose anime no longer exists keeps a
	// number after the others, as in the explicit renumber.
	if in.SeasonOrder != SeasonOrderFrozen {
		for _, sh := range all {
			if sh.id == 0 || sh.order == SeasonOrderManual || inReleaseOrder(sh, animeByID) {
				continue
			}
			if why := orderHeld(sh, animeByID, sels, in.TargetHealthy); why != "" {
				rep.OrderHeld = append(rep.OrderHeld, OrderHeld{ShowID: sh.id, Show: sh.folder, Reason: why})
				continue
			}
			var known []*Anime
			var gone []int
			for n, id := range sh.seasons {
				if a := animeByID[id]; a != nil {
					known = append(known, a)
				} else {
					gone = append(gone, n)
				}
			}
			numbers := Renumber(known)
			sort.Ints(gone)
			for _, n := range gone {
				numbers[sh.seasons[n]] = len(numbers) + 1
			}
			fresh := map[int64]int{}
			for i, ns := range rep.NewSeasons {
				if ns.ShowID == sh.id {
					fresh[ns.AnimeID] = i
				}
			}
			ro := ShowReorder{ShowID: sh.id, Show: sh.folder, Moves: []SeasonMove{}}
			seasons := map[int]int64{}
			for old, id := range sh.seasons {
				to := numbers[id]
				seasons[to] = id
				p := where[id]
				where[id] = placed{p.show, to, p.title}
				if i, ok := fresh[id]; ok {
					rep.NewSeasons[i].Season = to
					continue
				}
				if to != old {
					mv := SeasonMove{AnimeID: id, Title: p.title, From: old, To: to}
					if a := animeByID[id]; a != nil {
						mv.AID = a.AID
					}
					ro.Moves = append(ro.Moves, mv)
				}
			}
			sh.seasons = seasons
			sort.Slice(ro.Moves, func(i, j int) bool { return ro.Moves[i].To < ro.Moves[j].To })
			if len(ro.Moves) > 0 {
				rep.Reordered = append(rep.Reordered, ro)
			}
		}
	}

	// Links, and what each show needs for its sidecars.
	type member struct {
		a      *Anime
		season int
	}
	active := map[*fshow][]member{}
	seasonsOf := map[*fshow]map[int]bool{}
	used := map[string]bool{}
	for _, id := range ids {
		a := animeByID[id]
		p, ok := where[id]
		if !ok {
			continue
		}
		pl := place{folder: p.show.folder, title: p.title, tagged: true, number: func(kind domain.EpKind, n int) (int, int, int, bool) {
			if kind == domain.KindRegular {
				return p.season, n, width(a.Last[kind]), true
			}
			num, ok := SeasonZeroNumber(p.season, kind, n)
			return 0, num, 2, ok
		}}
		out := emit(a, pl, sels[id], des, rep, used)
		if out.links == 0 {
			continue
		}
		active[p.show] = append(active[p.show], member{a, p.season})
		if seasonsOf[p.show] == nil {
			seasonsOf[p.show] = map[int]bool{}
		}
		for s := range out.seasons {
			seasonsOf[p.show][s] = true
		}
		if a.AID == 0 {
			rep.ProvisionalShows++
		}
	}
	for _, sh := range all {
		ms := active[sh]
		if len(ms) == 0 {
			continue
		}
		rep.Shows++
		sort.Slice(ms, func(i, j int) bool { return ms[i].season < ms[j].season })
		members := make([]*Anime, len(ms))
		for i, m := range ms {
			members[i] = m.a
		}
		key := "show:" + sh.folder
		ids, problem := showUniqueIDs(in.ShowIDMode, sh, members)
		if problem != "" {
			mode := sh.idMode
			if mode == "" {
				mode = in.ShowIDMode
			}
			rep.ShowIDErrors = append(rep.ShowIDErrors, ShowIDError{ShowID: sh.id, Show: sh.folder, Mode: mode, Error: problem})
		}
		des.Files = append(des.Files, publish.Sidecar{RelPath: sh.folder + "/tvshow.nfo", Content: FranchiseNFO(sh.title, sh.year, members, in.Now, ids...), Key: "nfo:" + key})
		lead := members[0].Meta
		for _, art := range []struct {
			name string
			img  Image
		}{{"poster", lead.poster()}, {"fanart", lead.fanart()}, {"banner", lead.banner()}, {"clearlogo", lead.logo()}} {
			if art.img.ok() {
				des.Files = append(des.Files, publish.Sidecar{RelPath: sh.folder + "/" + art.name + "." + art.img.Ext, Content: art.img.Data, Key: art.name + ":" + key})
			}
		}
		if seasonsOf[sh][0] {
			dir := sh.folder + "/Season 00"
			des.Files = append(des.Files, publish.Sidecar{RelPath: dir + "/season.nfo", Content: SeasonNFO(0, nil), Key: "nfo:season:" + key + ":0"})
			// The specials season shows TMDB's poster of the first member's
			// specials, and without one the show's own poster, as in the
			// library this mode mirrors.
			if img := lead.specialsPoster(); img.ok() {
				des.Files = append(des.Files, publish.Sidecar{RelPath: dir + "/poster." + img.Ext, Content: img.Data, Key: "poster:" + key + ":0"})
			}
		}
		for _, m := range ms {
			if !seasonsOf[sh][m.season] {
				continue // the member has specials only
			}
			dir := fmt.Sprintf("%s/Season %02d", sh.folder, m.season)
			des.Files = append(des.Files, publish.Sidecar{RelPath: dir + "/season.nfo", Content: MemberSeasonNFO(m.season, m.a), Key: fmt.Sprintf("nfo:season:%s:%d", key, m.season)})
			if img := m.a.Meta.seasonPoster(); img.ok() {
				des.Files = append(des.Files, publish.Sidecar{RelPath: dir + "/poster." + img.Ext, Content: img.Data, Key: fmt.Sprintf("poster:%s:%d", key, m.season)})
			}
		}
	}

	// What a person may want to act on: seasons out of order, and stored
	// titles the metadata no longer gives.
	for _, sh := range all {
		type row struct {
			a      *Anime
			season int
		}
		var rows []row
		for n, id := range sh.seasons {
			if a := animeByID[id]; a != nil {
				rows = append(rows, row{a, n})
			}
		}
		if len(rows) == 0 {
			continue
		}
		sort.Slice(rows, func(i, j int) bool { return Before(rows[i].a, rows[j].a) })
		// A manual order is what a person chose: it is not reported.
		if sh.order != SeasonOrderManual && !inReleaseOrder(sh, animeByID) {
			for i, r := range rows {
				rep.OutOfOrder = append(rep.OutOfOrder, SeasonOrder{ShowID: sh.id, Show: sh.folder, AnimeID: r.a.ID, AID: r.a.AID,
					Title: MemberTitle(r.a), Season: r.season, Position: i + 1})
			}
		}
		if sh.id == 0 {
			continue
		}
		members := make([]*Anime, len(rows))
		for i, r := range rows {
			members[i] = r.a
		}
		if title, year := ShowNaming(members); title != sh.title || year != sh.year {
			rep.TitleChanges = append(rep.TitleChanges, TitleChange{ShowID: sh.id, Show: sh.folder, What: "show",
				Stored: RootSegment(sh.title, sh.year), Current: RootSegment(title, year)})
		}
		for _, r := range rows {
			if cur := FileTitle(MemberTitle(r.a)); cur != where[r.a.ID].title {
				rep.TitleChanges = append(rep.TitleChanges, TitleChange{ShowID: sh.id, Show: sh.folder, AnimeID: r.a.ID, What: "season",
					Stored: where[r.a.ID].title, Current: cur})
			}
		}
	}
}

// inReleaseOrder reports whether the season numbers of a show follow the
// order of release of the anime that still exist.
func inReleaseOrder(sh *fshow, animeByID map[int64]*Anime) bool {
	type row struct {
		a      *Anime
		season int
	}
	var rows []row
	for n, id := range sh.seasons {
		if a := animeByID[id]; a != nil {
			rows = append(rows, row{a, n})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return Before(rows[i].a, rows[j].a) })
	for i := 1; i < len(rows); i++ {
		if rows[i].season < rows[i-1].season {
			return false
		}
	}
	return true
}

// orderHeld says why the seasons of a show must not be renumbered now: a
// link of a member points at a mount that is not healthy. "" when nothing
// holds them.
func orderHeld(sh *fshow, animeByID map[int64]*Anime, sels map[int64]selection, healthy func(string) bool) string {
	for _, id := range sh.seasons {
		if animeByID[id] == nil {
			continue
		}
		for _, u := range sels[id].published {
			if u.item.State == "mount_unavailable" || (healthy != nil && !healthy(u.item.Target)) {
				return "a mount the show's links point at is not healthy"
			}
		}
	}
	return ""
}

// allPending reports whether every member's relations are unknown.
func allPending(members []*Anime) bool {
	for _, m := range members {
		if !m.Pending {
			return false
		}
	}
	return len(members) > 0
}
