package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/arr"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store/db"
)

// The import from Sonarr: read the series of a registered Arr source, map
// each TVDB series and its monitored seasons to AniDB anime, and show what
// monitors that would make. Nothing is written until rows are applied, and
// then only monitors are (origin "sonarr_import"). Sonarr is only read.

// SonarrImportOptions select what an import reads and proposes.
type SonarrImportOptions struct {
	// Source is the Arr source, by name; empty means the only one.
	Source string `json:"source"`
	// Filter is "anime" (series of type anime; the default) or "all".
	Filter string `json:"filter"`
	// Tag keeps only the series that carry this Sonarr tag (its label).
	Tag string `json:"tag"`
	// ProfileID is the Kura quality profile of the rows whose Sonarr
	// profile no Kura profile is synced from; 0 leaves them without one.
	ProfileID int64 `json:"profile_id"`
	// Mode is the mode proposed for an anime of a monitored season: "all"
	// (the default) or "missing".
	Mode string `json:"mode"`
}

// SonarrImportRow is one AniDB anime of one Sonarr series, or a series
// that maps to none (AID 0).
type SonarrImportRow struct {
	// Key names the row in an apply: "<series id>:<aid>".
	Key        string `json:"key"`
	SeriesID   int    `json:"series_id"`
	Title      string `json:"title"`
	TVDBID     int    `json:"tvdb_id"`
	SeriesType string `json:"series_type"`
	// Monitored is the series' state in Sonarr; MonitoredSeasons are its
	// monitored seasons.
	Monitored        bool   `json:"monitored"`
	MonitoredSeasons []int  `json:"monitored_seasons"`
	AID              int    `json:"aid"`
	AnimeTitle       string `json:"anime_title"`
	// Seasons are the TVDB seasons that hold the anime.
	Seasons []int `json:"seasons"`
	// Mode is the proposed Kura mode: the import's mode for an anime of a
	// monitored season, "none" for the others.
	Mode        string `json:"mode"`
	ProfileID   int64  `json:"profile_id"`
	ProfileName string `json:"profile_name"`
	// Status is "new", "already_monitored", "owned_elsewhere", "no_profile",
	// "unmapped" or "ambiguous". Only "new" rows can be applied.
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// Suggested rows are ticked by default: new, and in a monitored season.
	Suggested bool            `json:"suggested"`
	Problems  []SeasonProblem `json:"problems"`
	MonitorID int64           `json:"monitor_id,omitempty"`
}

// SonarrImportPreview is a dry run.
type SonarrImportPreview struct {
	Source string `json:"source"`
	// Series is how many series Sonarr has; Considered how many passed
	// the filter.
	Series     int               `json:"series"`
	Considered int               `json:"considered"`
	Rows       []SonarrImportRow `json:"rows"`
}

// SonarrImportResult is what an apply did, per selected row.
type SonarrImportResult struct {
	Source   string            `json:"source"`
	Created  int               `json:"created"`
	Rows     []SonarrImportRow `json:"rows"`
	Outcomes []MonitorOutcome  `json:"outcomes"`
	// Skipped names the selected keys that could not be applied.
	Skipped []string `json:"skipped"`
}

// ErrSonarrImport reports options that cannot be used.
var ErrSonarrImport = errors.New("invalid Sonarr import")

func (opt *SonarrImportOptions) normalise() error {
	if opt.Filter == "" {
		opt.Filter = "anime"
	}
	if opt.Filter != "anime" && opt.Filter != "all" {
		return fmt.Errorf("%w: filter must be anime or all", ErrSonarrImport)
	}
	if opt.Mode == "" {
		opt.Mode = monitor.ModeAll
	}
	if opt.Mode != monitor.ModeAll && opt.Mode != monitor.ModeMissing {
		return fmt.Errorf("%w: mode must be all or missing", ErrSonarrImport)
	}
	return nil
}

// sonarrProfiles maps a Sonarr quality profile ID to the Kura profile that
// is synced from it on this source (ADR 0024).
func (a *App) sonarrProfiles(ctx context.Context, src db.ArrSource, profiles []arr.QualityProfile) (map[int]db.QualityProfile, error) {
	q := a.Store.Q()
	links, err := q.ListArrLinks(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int]db.QualityProfile{}
	for _, l := range links {
		if l.SourceID != src.ID {
			continue
		}
		ref := l.ArrProfile
		if ref == "" {
			ref = src.Profile
		}
		p, err := arr.Pick(profiles, ref)
		if err != nil {
			continue
		}
		if kp, err := q.GetQualityProfile(ctx, l.ProfileID); err == nil {
			if _, taken := out[p.ID]; !taken {
				out[p.ID] = kp
			}
		}
	}
	return out, nil
}

// PreviewSonarrImport reads the series of a Sonarr instance and proposes a
// monitor per AniDB anime. It writes nothing.
func (a *App) PreviewSonarrImport(ctx context.Context, opt SonarrImportOptions) (SonarrImportPreview, error) {
	if err := opt.normalise(); err != nil {
		return SonarrImportPreview{}, err
	}
	q := a.Store.Q()
	src, err := a.arrSourceFor(ctx, q, opt.Source, nil)
	if err != nil {
		return SonarrImportPreview{}, err
	}
	out := SonarrImportPreview{Source: src.Name, Rows: []SonarrImportRow{}}
	var fallback *db.QualityProfile
	if opt.ProfileID != 0 {
		p, err := q.GetQualityProfile(ctx, opt.ProfileID)
		if errors.Is(err, sql.ErrNoRows) {
			return out, fmt.Errorf("%w: no Kura quality profile %d", ErrSonarrImport, opt.ProfileID)
		} else if err != nil {
			return out, err
		}
		fallback = &p
	}
	data, _, err := a.Data(ctx)
	if err != nil {
		return out, err
	}
	client := a.ArrClient(ctx, src)
	series, err := client.AllSeries(ctx)
	if err != nil {
		return out, err
	}
	profiles, err := client.Profiles(ctx)
	if err != nil {
		return out, err
	}
	byProfile, err := a.sonarrProfiles(ctx, src, profiles)
	if err != nil {
		return out, err
	}
	tagID := -1
	if opt.Tag != "" {
		tags, err := client.Tags(ctx)
		if err != nil {
			return out, err
		}
		for _, t := range tags {
			if strings.EqualFold(t.Label, opt.Tag) {
				tagID = t.ID
			}
		}
		if tagID < 0 {
			return out, fmt.Errorf("%w: the instance has no tag %q", ErrSonarrImport, opt.Tag)
		}
	}
	owned, err := a.OwnershipIndex(ctx)
	if err != nil {
		return out, err
	}
	refuse := a.OwnedPolicy(ctx) == OwnedRefuse
	out.Series = len(series)
	sort.Slice(series, func(i, j int) bool { return strings.ToLower(series[i].Title) < strings.ToLower(series[j].Title) })
	for _, s := range series {
		if opt.Filter == "anime" && s.SeriesType != "anime" {
			continue
		}
		if tagID >= 0 && !containsInt(s.Tags, tagID) {
			continue
		}
		out.Considered++
		base := SonarrImportRow{SeriesID: s.ID, Title: s.Title, TVDBID: s.TVDBID, SeriesType: s.SeriesType, Monitored: s.Monitored,
			MonitoredSeasons: []int{}, Seasons: []int{}, Problems: []SeasonProblem{}, Mode: monitor.ModeNone}
		var all []int
		for _, se := range s.Seasons {
			all = append(all, se.SeasonNumber)
			if se.Monitored && s.Monitored {
				base.MonitoredSeasons = append(base.MonitoredSeasons, se.SeasonNumber)
			}
		}
		if kp, ok := byProfile[s.QualityProfileID]; ok {
			base.ProfileID, base.ProfileName = kp.ID, kp.Name
		} else if fallback != nil {
			base.ProfileID, base.ProfileName = fallback.ID, fallback.Name
		}
		tv := SeriesOfTVDB(data.Index, s.TVDBID)
		if s.TVDBID <= 0 || !tv.Known() {
			row := base
			row.Key, row.Status = fmt.Sprintf("%d:0", s.ID), "unmapped"
			row.Reason = "the mapping datasets tie no AniDB anime to this TVDB series"
			out.Rows = append(out.Rows, row)
			continue
		}
		// Every anime of every season Sonarr lists; those of a monitored
		// season are proposed with the import's mode, the others with none.
		// Season 0 (specials) is left out unless Sonarr monitors it.
		var listed []int
		for _, n := range all {
			if n != 0 || containsInt(base.MonitoredSeasons, n) {
				listed = append(listed, n)
			}
		}
		if len(tv.Seasons) == 0 {
			listed = nil // the series is its one anime, or ambiguous
		}
		aids, problems := tv.Resolve(listed)
		wanted := map[int]bool{}
		if len(base.MonitoredSeasons) > 0 {
			on := base.MonitoredSeasons
			if len(tv.Seasons) == 0 {
				on = nil
			}
			monAIDs, monProblems := tv.Resolve(on)
			for _, aid := range monAIDs {
				wanted[aid] = true
			}
			problems = mergeProblems(problems, monProblems)
		}
		if len(aids) == 0 {
			row := base
			row.Key, row.Status, row.Problems = fmt.Sprintf("%d:0", s.ID), "unmapped", problems
			row.Reason = "no season of this series maps to an AniDB anime"
			for _, p := range problems {
				if p.Code == "ambiguous" {
					row.Status, row.Reason = "ambiguous", p.Message
				}
			}
			out.Rows = append(out.Rows, row)
			continue
		}
		for _, aid := range aids {
			row := base
			row.Key, row.AID, row.AnimeTitle, row.Problems = fmt.Sprintf("%d:%d", s.ID, aid), aid, DatasetTitle(data, aid), problems
			for _, se := range tv.Seasons {
				if containsInt(se.AIDs, aid) {
					row.Seasons = append(row.Seasons, se.Number)
				}
			}
			if wanted[aid] {
				row.Mode = opt.Mode
			}
			m, merr := q.GetMonitorByAID(ctx, int64(aid))
			switch {
			case merr == nil:
				row.Status, row.MonitorID = "already_monitored", m.ID
				row.Reason = fmt.Sprintf("Kura monitors it already (mode %s)", m.Mode)
			case !errors.Is(merr, sql.ErrNoRows):
				return out, merr
			case refuse && owned.Of(aid) != nil:
				o := owned.Of(aid)
				row.Status = "owned_elsewhere"
				row.Reason = fmt.Sprintf("the reference library %q holds it (%s) as %q", o.Root, o.Relation, o.ShowFolder)
			case row.ProfileID == 0:
				row.Status = "no_profile"
				row.Reason = "no Kura quality profile is synced from this series' Sonarr profile; choose one for the import"
			default:
				row.Status, row.Suggested = "new", row.Mode != monitor.ModeNone
			}
			out.Rows = append(out.Rows, row)
		}
	}
	return out, nil
}

func containsInt(l []int, v int) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func mergeProblems(a, b []SeasonProblem) []SeasonProblem {
	seen := map[string]bool{}
	out := []SeasonProblem{}
	for _, p := range append(append([]SeasonProblem{}, a...), b...) {
		k := strconv.Itoa(p.Season) + p.Code
		if !seen[k] {
			out, seen[k] = append(out, p), true
		}
	}
	return out
}

// ApplySonarrImport creates the monitors of the selected rows. It reads
// Sonarr again, so what is applied is what the preview shows at that
// moment; a selected row that is no longer "new" is skipped and named.
// Monitors are made with origin "sonarr_import"; one that exists is never
// changed.
func (a *App) ApplySonarrImport(ctx context.Context, opt SonarrImportOptions, keys []string, search bool) (SonarrImportResult, error) {
	prev, err := a.PreviewSonarrImport(ctx, opt)
	if err != nil {
		return SonarrImportResult{}, err
	}
	res := SonarrImportResult{Source: prev.Source, Rows: []SonarrImportRow{}, Outcomes: []MonitorOutcome{}, Skipped: []string{}}
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	found := map[string]bool{}
	for _, row := range prev.Rows {
		if !want[row.Key] {
			continue
		}
		found[row.Key] = true
		if row.Status != "new" {
			res.Skipped = append(res.Skipped, row.Key)
			continue
		}
		outcomes, err := a.RequestMonitors(ctx, MonitorRequest{AIDs: []int{row.AID}, Mode: row.Mode, ProfileID: row.ProfileID, Origin: OriginSonarrImport,
			OriginRef: fmt.Sprintf("sonarr:%s:%d", prev.Source, row.SeriesID), Search: search && row.Mode != monitor.ModeNone})
		if err != nil {
			return res, err
		}
		for _, o := range outcomes {
			if o.Action == "created" {
				res.Created++
				row.MonitorID = o.MonitorID
			}
			res.Outcomes = append(res.Outcomes, o)
		}
		res.Rows = append(res.Rows, row)
	}
	for _, k := range keys {
		if !found[k] {
			res.Skipped = append(res.Skipped, k)
		}
	}
	return res, nil
}
