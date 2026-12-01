package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/publish"
)

// TestWriteTreeForSilo writes a franchise tree with every kind of sidecar
// through the real publisher into $KURA_SILO_TREE/library, with link
// targets that exist under $KURA_SILO_TREE/targets. It is the input of the
// check against Silo's own code described in docs/silo-integration.md, and
// is skipped unless the variable is set. Everything in it is invented.
func TestWriteTreeForSilo(t *testing.T) {
	base := os.Getenv("KURA_SILO_TREE")
	if base == "" {
		t.Skip("KURA_SILO_TREE is not set")
	}
	root, targets := filepath.Join(base, "library"), filepath.Join(base, "targets")
	for _, d := range []string{root, targets} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	jpg := Image{Data: append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 64)...), Ext: "jpg"}
	png := Image{Data: append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...), Ext: "png"}
	eps := func(title string, n int) map[EpisodeKey]EpisodeMeta {
		out := map[EpisodeKey]EpisodeMeta{}
		for i := 1; i <= n; i++ {
			out[EpisodeKey{"R", i}] = EpisodeMeta{EID: 1000 + i, Title: fmt.Sprintf("%s episode %d: A & B", title, i), AirDate: fmt.Sprintf("2002-10-%02d", i),
				Plot: fmt.Sprintf("What happens in %s %d.\nSecond line.", title, i), Runtime: 23, Thumb: jpg}
		}
		out[EpisodeKey{"S", 1}] = EpisodeMeta{Title: title + " special", AirDate: "2003-05-24", Plot: "A special.", Runtime: 17, Thumb: png}
		out[EpisodeKey{"C", 1}] = EpisodeMeta{Title: "Opening 1"}
		return out
	}
	anime := []Anime{
		{ID: 1, AID: 239, Title: "Naruto", OriginalTitle: "ナルト", Year: 2002, Group: 239, Last: map[domain.EpKind]int{"R": 220},
			Meta: &Meta{Title: "Naruto", OriginalTitle: "NARUTO -ナルト-", Plot: "A boy <and> a fox & a village.\n\nSecond paragraph.", StartDate: "2002-10-03", EndDate: "2007-02-08", Status: "Ended",
				Genres: []string{"Action", "Adventure"}, Studios: []string{"Studio Pierrot"}, Rating: 7.9, RatingSource: "anilist",
				Poster: jpg.Data, PosterExt: "jpg", Fanart: jpg, Banner: png, Episodes: eps("Naruto", 3)}},
		{ID: 2, AID: 4880, Title: "Naruto Shippuuden", Year: 2007, Group: 239, Last: map[domain.EpKind]int{"R": 500},
			Meta: &Meta{Title: "Naruto: Shippuden", Plot: "Two and a half years later.", StartDate: "2007-02-15", EndDate: "2017-03-23", Status: "Ended",
				Genres: []string{"Action", "Comedy"}, Poster: png.Data, PosterExt: "png", Episodes: eps("Shippuden", 2)}},
		{ID: 3, AID: 12661, Title: "Boruto: Naruto Next Generations", Year: 2017, Group: 239, Last: map[domain.EpKind]int{"R": 293},
			Meta: &Meta{Title: "Boruto: Naruto Next Generations", Plot: "The next generation.", StartDate: "2017-04-05", Status: "Continuing",
				Poster: jpg.Data, PosterExt: "jpg", Episodes: eps("Boruto", 1)}},
		// No metadata at all: links and minimal sidecars.
		{ID: 4, AID: 144, Title: "Inuyasha", Year: 2000, Last: map[domain.EpKind]int{"R": 167}},
	}
	var items []Item
	asset := int64(0)
	add := func(animeID int64, kind domain.EpKind, numbers ...int) {
		asset++
		target := filepath.Join(targets, fmt.Sprintf("release-%d/file-%d.mkv", animeID, asset))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("not media"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, n := range numbers {
			items = append(items, Item{AssetID: asset, AnimeID: animeID, Kind: kind, Number: n, Target: target, State: "available", Size: 9})
		}
	}
	add(1, "R", 1)
	add(1, "R", 2, 3) // one file, two episodes
	add(1, "S", 1)
	add(1, "C", 1)
	add(2, "R", 1)
	add(2, "R", 2)
	add(2, "S", 1)
	add(3, "R", 1)
	add(4, "R", 1)
	des, rep := Plan(Inputs{Now: now, Mode: ModeFranchise, Anime: anime, Items: items})
	pub, err := publish.New(publish.Config{Root: root, AllowedTargets: []string{targets}})
	if err != nil {
		t.Fatal(err)
	}
	owned := publish.NewOwned()
	plan, err := pub.Plan(context.Background(), des, owned)
	if err != nil {
		t.Fatal(err)
	}
	res, err := pub.Apply(context.Background(), plan, publish.NewMemJournal(owned), publish.Options{})
	if err != nil || res.Counts.Failed != 0 {
		t.Fatalf("apply: %v %+v", err, res.Counts)
	}
	t.Logf("wrote %d shows, %d links, %d sidecars under %s", rep.Shows, rep.Links, rep.Sidecars, root)
}
