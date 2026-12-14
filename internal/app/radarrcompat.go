package app

import (
	"sort"
	"strconv"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
)

// Requests by TMDB movie: the Radarr-compatible API (ADR 0034) names a
// film the way Radarr does, as a TMDB movie. Kura has no movie code path
// (ADR 0002): a film is an AniDB anime, and a TMDB movie is the AniDB
// episodes the datasets tie to it, usually the one regular episode of a
// film, sometimes one part of an anime that holds several films.

// OriginRadarrCompat marks a monitor made by the Radarr-compatible API.
// It is the origin of the Sonarr-compatible API, a request manager's
// request (monitors.origin allows no other); the reference tells the two
// apart: "tmdb_movie:<id>" here, "tvdb:<id>" there.
const OriginRadarrCompat = OriginSonarrCompat

// MovieOriginRef is the monitors.origin_ref of a request for a TMDB movie.
func MovieOriginRef(tmdbID int) string { return "tmdb_movie:" + strconv.Itoa(tmdbID) }

// TMDBMovie is what the datasets say about one TMDB movie.
type TMDBMovie struct {
	TMDBID int `json:"tmdb_id"`
	// Refs are the AniDB episodes of the movie, in AniDB order.
	Refs []domain.EpisodeRef `json:"refs"`
	// AIDs are the anime those episodes belong to, sorted.
	AIDs []int `json:"aids"`
	// Conflict is true when the datasets disagree about part of it; the
	// answer is the winning dataset's (ADR 0003).
	Conflict bool `json:"conflict"`
}

// Known reports whether the datasets tie any AniDB episode to the movie.
func (m TMDBMovie) Known() bool { return len(m.AIDs) > 0 }

// MovieOfTMDB reads a TMDB movie out of the mapping index. It is pure.
func MovieOfTMDB(ix *mapping.Index, tmdbID int) TMDBMovie {
	out := TMDBMovie{TMDBID: tmdbID, Refs: []domain.EpisodeRef{}, AIDs: []int{}}
	id := strconv.Itoa(tmdbID)
	seenRef, seenAID := map[domain.EpisodeRef]bool{}, map[int]bool{}
	for _, m := range ix.FromEntry("tmdb", mapping.ObjMovie, id, 0) {
		out.Conflict = out.Conflict || m.Confidence == mapping.ConfConflict
		for _, ref := range m.Refs {
			if !seenRef[ref] {
				out.Refs, seenRef[ref] = append(out.Refs, ref), true
			}
			if !seenAID[ref.AID] {
				out.AIDs, seenAID[ref.AID] = append(out.AIDs, ref.AID), true
			}
		}
	}
	// A movie tied to an anime by a link and no segment is the whole
	// anime's regular episodes; the anime is known, its episodes are not
	// listed.
	for _, aid := range ix.AnimeByExternalKind("tmdb", mapping.ObjMovie, id) {
		if !seenAID[aid] {
			out.AIDs, seenAID[aid] = append(out.AIDs, aid), true
		}
	}
	sort.Ints(out.AIDs)
	sort.Slice(out.Refs, func(i, j int) bool {
		a, b := out.Refs[i], out.Refs[j]
		if a.AID != b.AID {
			return a.AID < b.AID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Number < b.Number
	})
	return out
}

// TMDBMoviesOf lists the TMDB movies an AniDB anime is tied to, by the
// datasets' links and entry placements.
func TMDBMoviesOf(ix *mapping.Index, aid int) []int {
	seen := map[int]bool{}
	for _, l := range ix.Links(aid) {
		if l.Provider == "tmdb" && l.ObjKind == mapping.ObjMovie {
			if n, err := strconv.Atoi(l.ExternalID); err == nil && n > 0 {
				seen[n] = true
			}
		}
	}
	out := make([]int, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}
