package app

import (
	"slices"
	"testing"
)

// TestResolveReadsTMDBNumbers: a request manager may send TMDB's season
// numbers as TVDB's, so a number is read in both layouts. Agreement or a
// season only TVDB has takes TVDB's anime; a season only TMDB has takes
// TMDB's; two readings that name different anime pick nothing.
func TestResolveReadsTMDBNumbers(t *testing.T) {
	season := func(n int, aids ...int) TVDBSeason { return TVDBSeason{Number: n, AIDs: aids} }
	// TVDB: season 1 is a split cour (anime 1 and 2), season 2 anime 3.
	// TMDB: season 1 is anime 1, season 2 anime 2, season 3 anime 3.
	split := TVDBSeries{TVDBID: 100, Seasons: []TVDBSeason{season(1, 1, 2), season(2, 3)}, AIDs: []int{1, 2, 3},
		TMDB: &TVDBSeries{Seasons: []TVDBSeason{season(1, 1), season(2, 2), season(3, 3)}}, TMDBID: "500"}
	// TVDB and TMDB agree.
	same := TVDBSeries{TVDBID: 101, Seasons: []TVDBSeason{season(1, 4), season(2, 5)}, AIDs: []int{4, 5},
		TMDB: &TVDBSeries{Seasons: []TVDBSeason{season(1, 4), season(2, 5)}}, TMDBID: "501"}
	// A long show: TVDB in absolute order only, TMDB in seasons.
	long := TVDBSeries{TVDBID: 102, Seasons: []TVDBSeason{}, Absolute: []int{6}, AIDs: []int{6},
		TMDB: &TVDBSeries{Seasons: []TVDBSeason{season(1, 6), season(2, 6), season(3, 6)}}, TMDBID: "502"}
	// No TMDB layout: as before.
	tvdbOnly := TVDBSeries{TVDBID: 103, Seasons: []TVDBSeason{season(1, 7)}, AIDs: []int{7}}

	for _, tc := range []struct {
		name    string
		series  TVDBSeries
		seasons []int
		aids    []int
		codes   []string
		holders []int
	}{
		{"layouts agree", same, []int{1, 2}, []int{4, 5}, nil, []int{4, 5}},
		{"different anime in season 1", split, []int{1}, nil, []string{"ambiguous"}, []int{1, 2}},
		{"different anime in season 2", split, []int{2}, nil, []string{"ambiguous"}, []int{2, 3}},
		{"a season only TMDB has", split, []int{3}, []int{3}, []string{"tmdb_season"}, []int{3}},
		{"ambiguous and TMDB-only together", split, []int{1, 3}, []int{3}, []string{"ambiguous", "tmdb_season"}, []int{1, 2, 3}},
		{"a long show's later season", long, []int{3}, []int{6}, nil, []int{6}},
		{"no TMDB layout", tvdbOnly, []int{1}, []int{7}, nil, []int{7}},
		{"no TMDB layout, unmapped", tvdbOnly, []int{4}, nil, []string{"unmapped"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			aids, problems := tc.series.Resolve(tc.seasons)
			var codes []string
			for _, p := range problems {
				codes = append(codes, p.Code)
			}
			if !slices.Equal(aids, tc.aids) || !slices.Equal(codes, tc.codes) {
				t.Fatalf("Resolve(%v) = %v %v, want %v %v (%+v)", tc.seasons, aids, codes, tc.aids, tc.codes, problems)
			}
			if got := tc.series.Holders(tc.seasons); !slices.Equal(got, tc.holders) && !(len(got) == 0 && len(tc.holders) == 0) {
				t.Fatalf("Holders(%v) = %v, want %v", tc.seasons, got, tc.holders)
			}
		})
	}

	only := func(s TVDBSeries) []int {
		var out []int
		for _, se := range s.TMDBOnlySeasons() {
			out = append(out, se.Number)
		}
		return out
	}
	if got := only(split); !slices.Equal(got, []int{3}) {
		t.Errorf("TMDB-only seasons of the split series: %v", got)
	}
	if got := only(long); !slices.Equal(got, []int{2, 3}) {
		t.Errorf("TMDB-only seasons of the long show: %v", got)
	}
	if got := only(same); len(got) != 0 {
		t.Errorf("TMDB-only seasons where the layouts agree: %v", got)
	}
}
