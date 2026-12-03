package app

import (
	"context"
	"sort"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
)

// SettingAirDelay is how long after an episode aired it becomes wanted.
const SettingAirDelay = "monitor.air_delay_hours"

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: SettingAirDelay, Type: "number", Default: 3.0, Min: 0, Max: 168,
			Description: "Hours after an episode aired before a monitor wants it and searches for it. Releases of a simulcast appear within hours; searching earlier finds nothing or a fake. An episode whose metadata gives only a date counts as aired at the end of that day (UTC). An RSS sync takes a release of an episode from the moment it aired, without the delay. Episodes of an anime no metadata dates are wanted as before, by the datasets' count."},
	)
}

// AirDelay reads monitor.air_delay_hours.
func (a *App) AirDelay(ctx context.Context) time.Duration {
	h, ok := a.settingValue(ctx, SettingAirDelay).(float64)
	if !ok || h < 0 {
		return 0
	}
	return time.Duration(h * float64(time.Hour))
}

// airWindow is how far an exact air time may lie from an episode's air
// date and still be taken as the time of that date: a broadcaster's local
// date is up to a day ahead of the UTC one, and a late-night slot is
// listed under the evening before.
const airWindowBefore, airWindowAfter = 24 * time.Hour, 48 * time.Hour

// AiringSchedule returns what stored metadata says about when the episodes
// of an anime air: the air date of each episode merged in the order of
// metadata.source_order (ani.zip, AniList, AniDB by default), the exact
// time ani.zip gives where it agrees with that date, AniList's next
// episode to air, and whether a source says the anime has finished. It
// reads what is stored and sends nothing.
//
// AniList's next episode is read in AniList's numbering of its entry, and
// is used only when the anime is tied to exactly one AniList entry: then
// the numbers are taken to be AniDB's regular episode numbers.
func (a *App) AiringSchedule(ctx context.Context, aid int) monitor.Schedule {
	var out monitor.Schedule
	if aid <= 0 {
		return out
	}
	q := a.Store.Q()
	now := a.Store.Clock()
	var base *library.Meta
	aniDBEnded := false
	if row, err := q.GetAniDBAnime(ctx, int64(aid)); err == nil {
		base = &library.Meta{Episodes: map[library.EpisodeKey]library.EpisodeMeta{}}
		if eps, err := q.ListAniDBEpisodesOf(ctx, int64(aid)); err == nil {
			for _, e := range eps {
				base.Episodes[library.EpisodeKey{Kind: domain.EpKind(e.Kind), Number: int(e.Number)}] = library.EpisodeMeta{AirDate: e.AirDate}
			}
		}
		if end, ok := parseDay(row.EndDate); ok && end.Add(24*time.Hour).Before(now) {
			aniDBEnded = true
		}
	}
	var zip *anizip.Mapping
	zipFinished := false
	if row, err := q.GetAniZipCache(ctx, int64(aid)); err == nil && row.NotFound == 0 {
		if m, err := anizip.Parse([]byte(row.Body)); err == nil {
			zip, zipFinished = m, row.Finished != 0
		}
	}
	var ids []int
	if st, err := q.GetMetadataState(ctx, int64(aid)); err == nil {
		ids = decodeIDs(st.AnilistIds)
	}
	if len(ids) == 0 {
		var data *datasets.Loaded
		if d, _, err := a.Data(ctx); err == nil {
			data = d
		}
		ids = animeLinks(data, aid)
	}
	ext := &externalMeta{media: map[int]*anilist.Media{}}
	for _, id := range ids {
		if r, err := q.GetAniListMedia(ctx, int64(id)); err == nil && r.NotFound == 0 {
			if m, err := anilist.Decode([]byte(r.Body)); err == nil && m.ID > 0 {
				ext.media[m.ID] = m
			}
		}
	}
	own := ext.primary(ids)
	before, after := orderLayers(a.sourceOrder(ctx), own, zip)
	order, _ := library.TitleOrder(ctx, a.Store)
	merged := library.MergeOrdered(base, order, before, after)

	exact := map[library.EpisodeKey]time.Time{}
	if zip != nil {
		for _, e := range zip.Episodes {
			if t, err := time.Parse(time.RFC3339, e.AirTime); err == nil {
				exact[library.EpisodeKey{Kind: domain.EpKind(e.Kind), Number: e.Number}] = t
			}
		}
	}
	by := map[library.EpisodeKey]monitor.Airing{}
	if merged != nil {
		for k, e := range merged.Episodes {
			if k.Kind != domain.KindRegular && k.Kind != domain.KindSpecial {
				continue
			}
			air := monitor.Airing{Kind: k.Kind, Number: k.Number}
			if d, ok := parseDay(e.AirDate); ok {
				air.At, air.Day = d, true
				if t, ok := exact[k]; ok && !t.Before(d.Add(-airWindowBefore)) && t.Before(d.Add(airWindowAfter)) {
					air.At, air.Day = t, false
				}
			} else if t, ok := exact[k]; ok {
				air.At = t
			}
			by[k] = air
		}
	}
	if own != nil && len(ids) == 1 {
		if next := own.NextAiringEpisode; next != nil && next.Episode >= 1 && !next.At().IsZero() {
			// AniList knows the schedule as it stands: its time beats a
			// date from elsewhere, and every earlier episode has aired.
			k := library.EpisodeKey{Kind: domain.KindRegular, Number: next.Episode}
			by[k] = monitor.Airing{Kind: domain.KindRegular, Number: next.Episode, At: next.At()}
			for n := 1; n < next.Episode; n++ {
				k := library.EpisodeKey{Kind: domain.KindRegular, Number: n}
				if cur, ok := by[k]; !ok || cur.At.IsZero() {
					by[k] = monitor.Airing{Kind: domain.KindRegular, Number: n, Aired: true}
				}
			}
		}
	}
	for _, air := range by {
		out.Episodes = append(out.Episodes, air)
	}
	sort.Slice(out.Episodes, func(i, j int) bool {
		x, y := out.Episodes[i], out.Episodes[j]
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		return x.Number < y.Number
	})
	switch {
	case own != nil:
		out.Finished = own.Finished()
	default:
		out.Finished = zipFinished || aniDBEnded
	}
	return out
}

// parseDay reads a full date, "2006-01-02", as midnight UTC. A year or a
// year and a month is not a day.
func parseDay(s string) (time.Time, bool) {
	if len(s) != 10 {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", s)
	return t, err == nil
}
