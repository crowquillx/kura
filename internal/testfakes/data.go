package testfakes

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"

	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/mapping"
)

// The synthetic dataset every acquisition test runs on. Three invented
// anime: "Kura no Shiro" (aid 800001, 4 episodes, AniList 880001), its
// sequel "Kura no Shiro Zoku" (aid 800002, 4 episodes, the second season of
// the same TVDB series) and "Nagai Tabi (2019)" (aid 800003, 30 episodes in
// two TVDB seasons).
const (
	AIDShiro     = 800001
	AIDShiroZoku = 800002
	AIDNagai     = 800003
	AniListShiro = 880001
)

// AnimeListsXML and AnimapJSON are the fixture files, for tests that import
// them through the dataset manager.
var (
	//go:embed testdata/anime-lists.xml
	AnimeListsXML string
	//go:embed testdata/animap.json
	AnimapJSON string
)

// Index parses and merges the fixture.
func Index() (*mapping.Index, *identify.TitleIndex) {
	al, err := mapping.ParseAnimeLists(strings.NewReader(AnimeListsXML))
	if err != nil {
		panic(err)
	}
	am, err := mapping.ParseAnimap(strings.NewReader(AnimapJSON))
	if err != nil {
		panic(err)
	}
	eff := mapping.Merge(al, am)
	return mapping.NewIndex(eff), identify.NewTitleIndex(eff.Anime)
}

// WriteDatasets writes the fixture files into dir and returns their paths,
// for tests that import them through the dataset manager.
func WriteDatasets(dir string) (animeLists, animap string, err error) {
	animeLists, animap = filepath.Join(dir, "anime-lists.xml"), filepath.Join(dir, "animap.json")
	if err = os.WriteFile(animeLists, []byte(AnimeListsXML), 0o644); err != nil {
		return
	}
	err = os.WriteFile(animap, []byte(AnimapJSON), 0o644)
	return
}
