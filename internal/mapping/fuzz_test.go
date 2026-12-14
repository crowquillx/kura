package mapping

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

// exercise runs everything downstream of a parse on whatever it produced: a
// dataset that parses must also merge, index and resolve without panicking.
func exercise(ds *Dataset) {
	eff := Merge(ds, ds)
	ix := NewIndex(eff)
	for i := range eff.Segments {
		if i >= 64 {
			break
		}
		s := &eff.Segments[i].Segment
		for _, tg := range ix.ToProvider(domain.EpisodeRef{AID: s.AID, Kind: s.Kind, Number: s.SrcStart}, "", "") {
			for _, pe := range tg.Episodes {
				ix.FromProvider(pe.Provider, pe.ExternalID, pe.Season, pe.Number)
				ix.FromAbsolute(pe.Provider, pe.ExternalID, pe.Number)
				ix.FromEntry(pe.Provider, s.ObjKind, pe.ExternalID, pe.Number)
			}
		}
		ix.AnimeByExternal(s.Provider, s.ExternalID)
		ix.Links(s.AID)
	}
}

func FuzzParseAnimeLists(f *testing.F) {
	seed, err := os.ReadFile(filepath.Join("testdata", "anime-lists.xml"))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add([]byte(`<anime-list><anime anidbid="1" tvdbid="2" defaulttvdbseason="a" episodeoffset="-5" tmdbtv="3" tmdbseason="0" tmdboffset="9" tmdbid="1,2" imdbid="tt1"><mapping-list><mapping anidbseason="0" tvdbseason="0" start="1" offset="-3">;1-2+3;2-0;201-1;1-2;</mapping><mapping anidbseason="1" tmdbseason="1" start="5" end="1000000" offset="1000000"/></mapping-list></anime></anime-list>`))
	f.Add([]byte(`<anime-list><anime anidbid="7" tvdbid="movie" tmdbid="5"/><x/></anime-list>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		ds, err := ParseAnimeLists(bytes.NewReader(data))
		if err != nil {
			return
		}
		checkDataset(t, ds)
		exercise(ds)
	})
}

func FuzzParseAnimap(f *testing.F) {
	seed, err := os.ReadFile(filepath.Join("testdata", "animap.json"))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add([]byte(`{"version":2,"anime":[{"anidb_id":1,"tvdb_id":2,"last":{"regular":3},"episodes":[{"kind":"regular","start":1,"end":1,"anidb_episode_ids":[5],"tvdb":[{"season":1,"episode":1,"episode_ids":[9]},{"season":1,"episode":2},{"series":8,"season":0,"episode":0,"default":true}],"tmdb_movies":[4,4]},{"kind":"regular","start":2,"end":1000000,"tvdb":[{"season":1,"episode":1000000}]}]}],"entries":[{"anilist_id":3,"ids":{"anidb":[1,9],"mal":[4]},"parts":[{"anidb_id":1,"kind":"regular","start":2,"end":3},{"anidb_id":9,"kind":"special","combined":true}]}]}`))
	f.Add([]byte(`{"anime":[null,1,"x",{}],"entries":[[]],"version":2}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		ds, err := ParseAnimap(bytes.NewReader(data))
		if err != nil {
			return
		}
		checkDataset(t, ds)
		exercise(ds)
	})
}

// checkDataset asserts what every parsed dataset must satisfy, however bad
// the input was.
func checkDataset(t *testing.T, ds *Dataset) {
	for i := range ds.Segments {
		s := &ds.Segments[i]
		switch {
		case s.AID <= 0, !domain.ValidKind(s.Kind), s.SrcStart < 1, s.SrcEnd != 0 && s.SrcEnd < s.SrcStart,
			s.SrcEnd > maxEpisode, s.TgtStart < 0, s.SrcPerStep < 1, s.TgtPerStep < 1,
			s.Provider == "", s.Source != ds.Source,
			s.State != StateMapped && s.State != StateAbsent && s.State != StateDefault,
			s.State != StateAbsent && s.ExternalID == "",
			len(s.ProviderEpisodeIDs) > 0 && s.SrcEnd == 0:
			t.Fatalf("invalid segment: %+v", *s)
		}
	}
	for i := range ds.Episodes {
		if e := &ds.Episodes[i]; e.Ref.AID <= 0 || e.Ref.Number < 1 || !domain.ValidKind(e.Ref.Kind) {
			t.Fatalf("invalid episode record: %+v", *e)
		}
	}
	for i := range ds.Anime {
		if ds.Anime[i].AID <= 0 {
			t.Fatalf("invalid anime record: %+v", ds.Anime[i])
		}
	}
}
