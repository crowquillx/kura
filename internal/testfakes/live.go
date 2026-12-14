package testfakes

import (
	"fmt"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/mapping"
)

// Facts from the first live interactive search, on 2026-12-01: AniDB anime
// 23 (Cowboy Bebop, 26 regular episodes, AniList 1) searched through a
// Prowlarr whose indexers are debrid scraper Torznab feeds. The release
// titles, sizes and info hashes below are what those indexers returned;
// every one of them reported files=0. The dataset is cut down to the one
// anime, and its TVDB mapping is simplified to one linear season.
const (
	AIDBebop     = 23
	AniListBebop = 1
	YearBebop    = 1998
	// HashBebopSeaDex is the info hash of SeaDex's best pick. The indexer
	// listed it under the name and size of one arbitrary file.
	HashBebopSeaDex = "db5f8030511da8a9a59fe78c939b96415b6d3894"
	// BebopSeaDexBytes and BebopSeaDexFiles are the totals of that SeaDex
	// record.
	BebopSeaDexBytes = 226_097_749_767
	BebopSeaDexFiles = 274
)

const liveAnimeLists = `<?xml version="1.0" encoding="utf-8"?>
<anime-list>
  <anime anidbid="23" tvdbid="76885" defaulttvdbseason="1" episodeoffset="" tmdbtv="30991" tmdbseason="1" tmdboffset="" tmdbid="" imdbid="">
    <name>Cowboy Bebop</name>
  </anime>
</anime-list>`

const liveAnimap = `{
  "version": 2,
  "generated_at": "2026-11-30T00:00:00Z",
  "sources": {"note": "one anime of the real datasets, with a simplified TVDB mapping"},
  "attribution": {"license": "ODbL-1.0"},
  "anime": [
    {"anidb_id": 23, "type": "TV", "tvdb_id": 76885, "mal_ids": [1],
     "last": {"regular": 26, "special": 14},
     "episodes": [{"kind": "regular", "start": 1, "end": 26, "tvdb": [{"season": 1, "episode": 1}]}]}
  ],
  "entries": [
    {"anilist_id": 1, "type": "TV", "ids": {"anidb": [23], "mal": [1]}, "parts": [{"anidb_id": 23, "kind": "regular"}]}
  ]
}`

// LiveIndex is the mapping index and the title index of the live-search
// fixture. The datasets give no year for the anime; withYear adds the one a
// metadata source stores (1998) and the anime's Japanese and Chinese titles,
// as the application's title index does once the anime's metadata was
// fetched.
func LiveIndex(withYear bool) (*mapping.Index, *identify.TitleIndex) {
	al, err := mapping.ParseAnimeLists(strings.NewReader(liveAnimeLists))
	if err != nil {
		panic(err)
	}
	am, err := mapping.ParseAnimap(strings.NewReader(liveAnimap))
	if err != nil {
		panic(err)
	}
	eff := mapping.Merge(al, am)
	var years map[int]int
	var extra map[int][]domain.Title
	if withYear {
		years = map[int]int{AIDBebop: YearBebop}
		extra = map[int][]domain.Title{AIDBebop: {
			{Lang: "ja", Type: "official", Value: "カウボーイビバップ"},
			{Lang: "zh-Hans", Type: "official", Value: "星际牛仔"},
		}}
	}
	return mapping.NewIndex(eff), identify.NewTitleIndexMeta(eff.Anime, extra, years)
}

// LiveRelease is one result of the live search as the indexer gave it.
type LiveRelease struct {
	Title    string
	Size     int64
	InfoHash string
}

// LiveReleases is a sample of the 1096 results.
func LiveReleases() []LiveRelease {
	return []LiveRelease{
		// SeaDex's best pick, under the name and size of one stray file.
		{"[ZeroCool] Jolly rancher.mkv.mkv", 2_905_007, HashBebopSeaDex},
		// Complete batches with no episode number and no batch word.
		{"Cowboy Bebop 1998 1080i JPN Bluray Remux AVC DTS-HD - BluDragon", 213_488_041_239, "48f98b38e61a65957bf08ff966f1876841190778"},
		{"[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", 102_802_671_525, "4a4805a43652e1a23a32a9068e77980eec8a2db6"},
		// Complete batches with a season marker.
		{"Cowboy.Bebop.S01.1080p-Hi10p.BluRay.FLAC5.1.x264-CTR", 71_621_333_408, "39c39b54d6c4c39014d897c9f153bad1d011216b"},
		{"Cowboy Bebop S01 1080p NF WEBRip DDP5 1 Atmos x264-AGLET[rartv]", 16_223_982_447, "de793bf660cbe932abd0f9d339ff41720ab0571e"},
		// A complete batch that names its range.
		{"Cowboy Bebop 1-26 Complete 720p [Dual-Audio] [English Subbed] Neroextreme _ NTRG", 4_543_877_800, "9dcf9a6cfb896eeff6fb03411f7d3cbf213e393f"},
		// The 2021 live-action series of the same name.
		{"Cowboy Bebop (2021) - Temporada 1 [HDTV][Cap.102].avi", 465_758_098, "42a57c753cd6e13e0bef8002c01c9b48f9f3d99b"},
		// A patch and a bare title that are far too small to be the run.
		{"[JySzE] Cowboy Bebop [v4] OPTIONAL PATCH", 1_992_294, "9b74a4745d2d35c02bb663dca5f2a103802a6e7e"},
		{"[Polarwindz] Cowboy Bebop [BD 1080p x265 10bit Opus 5.1]", 1_159_641_169, "749be49a1464606b5355b30254d6d393b0ea34f8"},
		// Parts and single episodes: what the first plan was assembled from.
		{"Cowboy Bebop S01E01-06 BDRip 1080p Ita Jap x265-NAHOM", 833_957_267, "044859369041042cf2367119cad1943d7cd71077"},
		{"Cowboy Bebop S01E07-12 BDRip 1080p Ita Jap x265-NAHOM", 811_114_320, "c2210218ef3964b8b19b1402ee5d9386964b5041"},
		{"Cowboy Bebop S01E13-19 BDRip 1080p Ita Jap x265-NAHOM", 1_629_451_629, "5047df0218d6ae12a1fca2973d3fca9bd260e3ec"},
		{"Cowboy Bebop S01E20-26 BDRip 1080p Ita Jap x265-NAHOM", 1_864_705_284, "8422d896dc4193a46a5f577a508791161f902b6b"},
		{"Cowboy Bebop 01 [BDRemux 1080i].mkv", 7_623_566_950, "ba0858c3e2ad247fd087b00ae9d78bb01b4fd3d9"},
		{"Cowboy Bebop 26 [BDRemux 1080i].mkv", 8_009_602_720, "8e9a91929253e7d7800cfdadb8b01985c13af8bf"},
		{"[OZC]Cowboy Bebop Blu-ray Box E09 [1080p] (Blu-Ray Dual Audio)", 1_694_783_346, "873631b5c0ec2f50f34eac81e57887d72aec68e5"},
		{"[OZC]Cowboy Bebop Blu-ray Box E10 [1080p] (Blu-Ray Dual Audio)", 1_441_250_251, "c0233e82586c01ee5876dec51f9c0a164d3d6c0a"},
	}
}

// LiveSeaDexFiles is the file list of SeaDex's best record for the anime, in
// its real shape: 274 files that add up to BebopSeaDexBytes, 26 of them the
// episodes, named like "[JySzE] Cowboy Bebop - 22 [v3].mkv". The names of
// the other files and the split of the bytes are invented.
func LiveSeaDexFiles() map[string]int64 {
	out := map[string]int64{}
	var sum int64
	for n := 1; n <= 26; n++ {
		size := int64(8_000_000_000 + n*1_000_003)
		out[fmt.Sprintf("[JySzE] Cowboy Bebop - %02d [v3].mkv", n)] = size
		sum += size
	}
	for n := 1; n <= BebopSeaDexFiles-27; n++ {
		size := int64(40_000_000 + n)
		out[fmt.Sprintf("Extras/Scans/Booklet %03d.png", n)] = size
		sum += size
	}
	out["Extras/Bonus CDs.zip"] = BebopSeaDexBytes - sum
	return out
}
