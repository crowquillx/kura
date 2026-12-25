package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store/db"
)

const dateLayout = "2006-01-02"

// maxCalendarDays bounds one calendar request: a year is more than any
// view shows.
const maxCalendarDays = 366

// The status of an episode on the calendar, in the order they are decided.
const (
	calInFlight      = "in_flight"
	calUpgradeWanted = "upgrade_wanted"
	calHave          = "have"
	calNotAired      = "not_aired"
	calMissing       = "missing"
)

// calendarEntry is one episode with an air date in the range.
type calendarEntry struct {
	AnimeID      any    `json:"anime_id"`
	AID          int    `json:"aid"`
	Title        string `json:"title"`
	PosterURL    any    `json:"poster_url"`
	Monitored    bool   `json:"monitored"`
	MonitorID    any    `json:"monitor_id"`
	Kind         string `json:"kind"`
	Number       int    `json:"number"`
	Label        string `json:"label"`
	EpisodeTitle string `json:"episode_title"`
	AirDate      string `json:"air_date"`
	// AirTime is always null: no source Kura stores gives a time of day.
	AirTime any    `json:"air_time"`
	Status  string `json:"status"`
}

// calendarRange reads start and end (dates, end included). When they are
// absent the default is used; a range is at most maxCalendarDays long.
func calendarRange(r *http.Request, today time.Time, before, after int, required bool) (time.Time, time.Time, error) {
	read := func(name string, def time.Time) (time.Time, error) {
		v := r.URL.Query().Get(name)
		if v == "" {
			if required {
				return time.Time{}, errField(name, "required, as YYYY-MM-DD")
			}
			return def, nil
		}
		t, err := time.Parse(dateLayout, v)
		if err != nil {
			return time.Time{}, errField(name, "a date as YYYY-MM-DD")
		}
		return t, nil
	}
	start, err := read("start", today.AddDate(0, 0, -before))
	if err != nil {
		return start, start, err
	}
	end, err := read("end", today.AddDate(0, 0, after))
	if err != nil {
		return start, end, err
	}
	if end.Before(start) {
		return start, end, errField("end", "on or after start")
	}
	if end.Sub(start) >= maxCalendarDays*24*time.Hour {
		return start, end, errField("end", fmt.Sprintf("at most %d days after start", maxCalendarDays-1))
	}
	return start, end, nil
}

// today is the server's local date, as a time at midnight UTC so that it
// compares with parsed dates.
func (s *Server) today() time.Time {
	t, _ := time.Parse(dateLayout, s.app.Store.Clock().In(time.Local).Format(dateLayout))
	return t
}

// calendar lists the episodes of the library's and the monitored anime
// whose stored air date is in [start, end], oldest first. Everything comes
// from what is stored: merged metadata for dates and titles, the assets and
// acquisitions for the status. Nothing asks a service.
func (s *Server) calendar(ctx context.Context, start, end, today time.Time, monitoredOnly bool) ([]calendarEntry, error) {
	monitors, err := s.app.Store.R().ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	view, err := s.loadMetaView(ctx, monitoredAIDs(monitors), !monitoredOnly)
	if err != nil {
		return nil, err
	}
	monitorOf := map[int]db.Monitor{}
	for _, m := range monitors {
		monitorOf[int(m.AnidbAid)] = m
	}
	aids := map[int]bool{}
	for aid := range monitorOf {
		aids[aid] = true
	}
	if !monitoredOnly {
		for aid := range view.inLib {
			aids[int(aid)] = true
		}
	}
	from, to, now := start.Format(dateLayout), end.Format(dateLayout), today.Format(dateLayout)
	var engine *acquire.Engine
	out := []calendarEntry{}
	for aid := range aids {
		meta := view.merged[aid]
		if meta == nil {
			continue
		}
		var keys []library.EpisodeKey
		for k, e := range meta.Episodes {
			if d := e.AirDate; len(d) == len(dateLayout) && d >= from && d <= to {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			continue
		}
		have, flying, upgrade, err := s.episodeStates(ctx, aid, monitorOf, &engine)
		if err != nil {
			return nil, err
		}
		m, monitored := monitorOf[aid]
		title := view.title(s, ctx, aid)
		for _, k := range keys {
			ref := domain.EpisodeRef{AID: aid, Kind: k.Kind, Number: k.Number}
			e := meta.Episodes[k]
			status := calMissing
			switch {
			case flying[ref]:
				status = calInFlight
			case upgrade[ref]:
				status = calUpgradeWanted
			case have[ref]:
				status = calHave
			case e.AirDate > now:
				status = calNotAired
			}
			ent := calendarEntry{AnimeID: view.animeID(aid), AID: aid, Title: title, PosterURL: view.poster(aid), Monitored: monitored && m.Enabled != 0,
				Kind: string(k.Kind), Number: k.Number, Label: ref.Label(), EpisodeTitle: e.Title, AirDate: e.AirDate, Status: status}
			if monitored {
				ent.MonitorID = m.ID
			}
			out = append(out, ent)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.AirDate != b.AirDate {
			return a.AirDate < b.AirDate
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		if a.AID != b.AID {
			return a.AID < b.AID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Number < b.Number
	})
	return out, nil
}

// episodeStates says which episodes of an anime the library has, which are
// on their way and, for a monitored anime, which its monitor wants as an
// upgrade.
func (s *Server) episodeStates(ctx context.Context, aid int, monitors map[int]db.Monitor, engine **acquire.Engine) (have, flying, upgrade map[domain.EpisodeRef]bool, err error) {
	have, flying, upgrade = map[domain.EpisodeRef]bool{}, map[domain.EpisodeRef]bool{}, map[domain.EpisodeRef]bool{}
	if m, ok := monitors[aid]; ok {
		if *engine == nil {
			if *engine, err = s.app.AcquireEngine(ctx); err != nil {
				return
			}
		}
		// Without datasets there is nothing to want; the rest still holds.
		if wants, _, lib, werr := (*engine).WantedOf(ctx, m); werr == nil {
			for ref := range lib.Have {
				have[ref] = true
			}
			for ref := range lib.InFlight {
				flying[ref] = true
			}
			for _, w := range wants {
				if w.Reason == monitor.ReasonUpgrade && !w.InFlight {
					upgrade[w.Ref] = true
				}
			}
			return
		}
	}
	q := s.app.Store.R()
	rows, err := q.ListEpisodeAssets(ctx, sql.NullInt64{Int64: int64(aid), Valid: true})
	if err != nil {
		return
	}
	for _, r := range rows {
		if r.State != importer.StateMissing {
			have[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(r.Kind), Number: int(r.Number)}] = true
		}
	}
	fl, err := q.ListInFlightEpisodes(ctx, int64(aid))
	if err != nil {
		return
	}
	for _, f := range fl {
		flying[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(f.Kind), Number: int(f.Number)}] = true
	}
	return
}

// handleCalendar is GET /calendar?start&end[&monitored_only].
func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request) error {
	today := s.today()
	start, end, err := calendarRange(r, today, 0, 0, true)
	if err != nil {
		return err
	}
	only, _, err := queryBool(r, "monitored_only")
	if err != nil {
		return err
	}
	items, err := s.calendar(r.Context(), start, end, today, only)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"start": start.Format(dateLayout), "end": end.Format(dateLayout), "today": today.Format(dateLayout),
		"items": items, "total": len(items)})
}

// calendarStatusText is the plain-language status in a calendar event.
var calendarStatusText = map[string]string{
	calInFlight:      "On its way.",
	calUpgradeWanted: "In the library; an upgrade is wanted.",
	calHave:          "In the library.",
	calNotAired:      "Not aired yet.",
	calMissing:       "Missing.",
}

// handleCalendarICS is GET /calendar.ics: the same episodes as all-day
// events, for a calendar application. It takes the API key in ?api_key=
// (a read:calendar key only), because such an application cannot send a
// header. By default it covers 30 days back and 120 ahead.
func (s *Server) handleCalendarICS(w http.ResponseWriter, r *http.Request) error {
	today := s.today()
	start, end, err := calendarRange(r, today, 30, 120, false)
	if err != nil {
		return err
	}
	only, _, err := queryBool(r, "monitored_only")
	if err != nil {
		return err
	}
	items, err := s.calendar(r.Context(), start, end, today, only)
	if err != nil {
		return err
	}
	stamp := s.app.Store.Clock().UTC().Format("20060102T150405Z")
	var b strings.Builder
	line := func(s string) { b.WriteString(foldICS(s)) }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//Kura//Episode calendar//EN")
	line("CALSCALE:GREGORIAN")
	line("METHOD:PUBLISH")
	line("X-WR-CALNAME:Kura")
	for _, it := range items {
		day, _ := time.Parse(dateLayout, it.AirDate)
		summary := it.Title + " – " + it.Label
		if it.EpisodeTitle != "" {
			summary += ": " + it.EpisodeTitle
		}
		line("BEGIN:VEVENT")
		line(fmt.Sprintf("UID:kura-anidb-%d-%s-%d", it.AID, it.Kind, it.Number))
		line("DTSTAMP:" + stamp)
		line("DTSTART;VALUE=DATE:" + day.Format("20060102"))
		line("DTEND;VALUE=DATE:" + day.AddDate(0, 0, 1).Format("20060102"))
		line("SUMMARY:" + escapeICS(summary))
		line("DESCRIPTION:" + escapeICS(fmt.Sprintf("AniDB %d, episode %s. %s", it.AID, it.Label, calendarStatusText[it.Status])))
		line("TRANSP:TRANSPARENT")
		line("END:VEVENT")
	}
	line("END:VCALENDAR")
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=900")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write([]byte(b.String()))
	return err
}

// escapeICS escapes a TEXT value (RFC 5545, 3.3.11).
func escapeICS(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`).Replace(s)
}

// foldICS ends a content line with CRLF, folding it at 75 octets without
// splitting a UTF-8 sequence (RFC 5545, 3.1).
func foldICS(s string) string {
	var b strings.Builder
	limit := 75
	for len(s) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		b.WriteString(s[:cut])
		b.WriteString("\r\n ")
		s = s[cut:]
		limit = 74 // the leading space counts
	}
	b.WriteString(s)
	b.WriteString("\r\n")
	return b.String()
}
