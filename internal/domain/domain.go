// Package domain holds the small set of types shared by every Kura package.
// It has no dependencies and no behaviour beyond formatting and validation.
package domain

import "fmt"

// EpKind is an AniDB episode type. AniDB numbers each type separately, so an
// episode is addressed by (anime, kind, number), never by a season.
type EpKind string

const (
	KindRegular EpKind = "R" // 1, 2, 3
	KindSpecial EpKind = "S" // S1
	KindCredit  EpKind = "C" // C1: openings and endings
	KindTrailer EpKind = "T" // T1: trailers and promos
	KindParody  EpKind = "P" // P1
	KindOther   EpKind = "O" // O1
)

// ValidKind reports whether k is one of the six AniDB episode types.
func ValidKind(k EpKind) bool {
	switch k {
	case KindRegular, KindSpecial, KindCredit, KindTrailer, KindParody, KindOther:
		return true
	}
	return false
}

// EpisodeRef addresses one AniDB episode by coordinates. It is the canonical
// identity used across Kura; the AniDB episode ID (eid) is an attribute that
// may arrive later.
type EpisodeRef struct {
	AID    int    `json:"aid"`
	Kind   EpKind `json:"kind"`
	Number int    `json:"number"`
}

// Label returns the AniDB episode label: "7", "S2", "C1".
func (e EpisodeRef) Label() string {
	if e.Kind == KindRegular {
		return fmt.Sprintf("%d", e.Number)
	}
	return fmt.Sprintf("%s%d", e.Kind, e.Number)
}

// Segment is one linear run of an episode mapping from AniDB coordinates to a
// provider's coordinates. See docs/data-model.md for how each real-world case
// is expressed as segments.
type Segment struct {
	AID        int    `json:"aid"`
	Kind       EpKind `json:"kind"`
	SrcStart   int    `json:"src_start"`
	SrcEnd     int    `json:"src_end"`     // 0 = open ended
	Provider   string `json:"provider"`    // "tvdb", "tmdb", "anilist", "imdb"
	ObjKind    string `json:"obj_kind"`    // "series", "movie", "anime"
	ExternalID string `json:"external_id"` // provider object ID; may differ from the anime's main link
	Ordering   string `json:"ordering"`    // "aired", "absolute", "entry"
	Season     int    `json:"season"`      // meaningful only when HasSeason
	HasSeason  bool   `json:"has_season"`
	TgtStart   int    `json:"tgt_start"`
	TgtEnd     int    `json:"tgt_end"`
	// A step consumes SrcPerStep AniDB episodes and TgtPerStep provider
	// episodes. 1:1 is the usual case; 1:4 is one AniDB episode covering four
	// provider episodes; 3:1 is three AniDB parts in one provider episode.
	SrcPerStep int `json:"src_per_step"`
	TgtPerStep int `json:"tgt_per_step"`
	// State is "mapped", "absent" (the provider is known not to have these
	// episodes) or "default" (placement rests only on an inherited default).
	State string `json:"state"`
	// ProviderEpisodeIDs holds the provider's own episode IDs for the target
	// range, in order, when the dataset supplies them.
	ProviderEpisodeIDs []string `json:"provider_episode_ids,omitempty"`
	Source             string   `json:"source"` // dataset name
	Note               string   `json:"note,omitempty"`
}

// ProviderEpisode is a coordinate in a provider's numbering.
type ProviderEpisode struct {
	Provider   string `json:"provider"`
	ExternalID string `json:"external_id"`
	Ordering   string `json:"ordering"`
	Season     int    `json:"season"`
	Number     int    `json:"number"`
}

// AnimeLink ties an AniDB anime to an object at another provider.
type AnimeLink struct {
	Provider   string `json:"provider"`
	ObjKind    string `json:"obj_kind"`
	ExternalID string `json:"external_id"`
	Source     string `json:"source"`
}

// Title is one name of an anime.
type Title struct {
	Lang  string `json:"lang"` // "x-jat", "en", "ja", or "" when unknown
	Type  string `json:"type"` // "main", "official", "synonym", "short"
	Value string `json:"value"`
}

// AnimeRecord is what a dataset knows about one AniDB anime.
type AnimeRecord struct {
	AID    int            `json:"aid"`
	Type   string         `json:"type"` // "TV", "Movie", "OVA", "ONA", "Special", ...
	Titles []Title        `json:"titles"`
	Year   int            `json:"year"`
	Last   map[EpKind]int `json:"last"` // highest episode number per kind, when known
	Links  []AnimeLink    `json:"links"`
	Source string         `json:"source"`
}

// EpisodeRecord is what a dataset knows about one AniDB episode.
type EpisodeRecord struct {
	Ref    EpisodeRef `json:"ref"`
	EID    int        `json:"eid"` // AniDB episode ID, 0 when unknown
	Source string     `json:"source"`
}

// Tier ranks how an identification was reached. It is never upgraded by
// confidence alone; only a new kind of evidence moves a claim up a tier.
type Tier string

const (
	// TierVerified: an AniDB file record matched the exact size and an ED2K
	// hash supplied by an external index. Kura did not read the bytes.
	TierVerified Tier = "verified"
	// TierMatched: a candidate AniDB file or episode confirmed by at least two
	// independent facts (for example exact size and filename CRC32).
	TierMatched Tier = "matched"
	// TierInferred: derived from mappings, ID tags or a clean title parse.
	TierInferred Tier = "inferred"
	// TierWeak: a guess. Never applied automatically.
	TierWeak Tier = "weak"
)

// EpisodeKeyPrefix is the prefix of the stable key of an anime's published
// episode links: "ep:<aid>:" for an AniDB anime, and "ep:p<row ID>:" for a
// provisional anime, which has no AniDB ID yet and is addressed by its row
// in Kura's database. The library planner builds keys with it; promoting a
// provisional anime renames its keys from the second form to the first.
func EpisodeKeyPrefix(aid int, animeRowID int64) string {
	if aid > 0 {
		return fmt.Sprintf("ep:%d:", aid)
	}
	return fmt.Sprintf("ep:p%d:", animeRowID)
}
