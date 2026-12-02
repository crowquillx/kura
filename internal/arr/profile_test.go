package arr_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/arr"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/testfakes"
)

// animeRemux is Kura's default profile with the arr section built from the
// real "Anime Remux" profile and its formats.
func animeRemux(t testing.TB) quality.Profile {
	t.Helper()
	var profiles []arr.QualityProfile
	var formats []arr.CustomFormat
	if err := json.Unmarshal(testfakes.SonarrProfileJSON, &profiles); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(testfakes.SonarrFormatsJSON, &formats); err != nil {
		t.Fatal(err)
	}
	section := arr.Build(quality.ArrOrigin{Instance: "sonarr", Kind: arr.KindSonarr}, profiles[0], formats, nil)
	if len(section.Skipped) != 0 {
		t.Fatalf("skipped formats: %+v", section.Skipped)
	}
	p := quality.Default()
	p.Arr = &section
	if bad := p.Validate(); len(bad) != 0 {
		t.Fatalf("the profile is not valid: %v", bad)
	}
	return p
}

func candidate(title string) quality.Candidate {
	rel := release.Release{Title: title, Protocol: release.Torrent}
	rel.Normalize()
	return quality.Candidate{Key: title, Title: title, Attrs: rel.Attrs, Coverage: []domain.EpisodeRef{{AID: 1, Kind: domain.KindRegular, Number: 1}}}
}

func codes(d quality.Decision) string {
	var out []string
	for _, r := range d.Rejections {
		out = append(out, r.Code)
	}
	return strings.Join(out, ",")
}

func formats(d quality.Decision) string {
	var out []string
	for _, f := range d.Arr.Formats {
		out = append(out, f.Name)
	}
	return strings.Join(out, ",")
}

func TestAnimeRemuxProfile(t *testing.T) {
	p := animeRemux(t)
	cases := []struct {
		name, title string
		seadex      string
		accepted    bool
		// rejections are codes that must be present; detail must appear
		// in the detail of one of them.
		rejections []string
		detail     string
		quality    string
		formats    string
		score      int
	}{
		// The owner's profile does not block Judas: its only two patterns
		// for the group are in "Anime BD Tier 08" (900) and "Remux
		// (vetted)". Sonarr accepts this release with it, and so does Kura.
		{name: "Judas is a tier 8 Blu-ray group in this profile", title: "[Judas] Black Clover 001-090 Special [BD 1080p][HEVC x265 10bit][Dual-Audio][Multi-Subs]",
			accepted: true, quality: "Bluray-1080p", formats: "Anime BD Tier 08,Anime Dual Audio,Multi-Sub", score: 900 + 100 + 1},
		{name: "VOSTFR, by the format and by Kura's language rule", title: "Black Clover E01-170 VOSTFR WEBRIP 720p HDTV",
			rejections: []string{"format_rejected", "subtitle_language_missing"}, detail: `"VOSTFR"`, formats: "VOSTFR", score: -100000},
		{name: "a tier 1 Blu-ray group with extras", title: "[sam] Kura no Shiro - 01 [BD 1080p FLAC] [Dual Audio] [Uncensored]", accepted: true,
			quality: "Bluray-1080p", formats: "Anime BD Tier 01,Anime Dual Audio,Uncensored", score: 1600 + 100 + 101},
		{name: "an unknown group with nothing else", title: "[Nobody] Kura no Shiro - 01 [BD 1080p]",
			rejections: []string{"format_score_too_low"}, detail: "no format matches", quality: "Bluray-1080p", formats: "", score: 0},
		{name: "an unknown group with dual audio reaches the minimum", title: "[Nobody] Kura no Shiro - 01 [BD 1080p] [Dual Audio]", accepted: true,
			quality: "Bluray-1080p", formats: "Anime Dual Audio", score: 100},
		{name: "AV1", title: "[sam] Kura no Shiro - 01 [BD 1080p AV1]", rejections: []string{"format_rejected"}, detail: `"AV1"`,
			formats: "AV1,Anime BD Tier 01", score: -100000 + 1600},
		{name: "1080i is Bad Source, a remux too", title: "[sam] Kura no Shiro - 01 [BD Remux 1080i FLAC]", rejections: []string{"format_rejected"}, detail: `"Bad Source"`,
			formats: "Anime BD Tier 01,Bad Source", score: -100000 + 1600},
		{name: "a SeaDex mark adds the best format once", title: "[Nobody] Kura no Shiro - 01 [BD 1080p]", seadex: quality.SeaDexBest, accepted: true,
			quality: "Bluray-1080p", formats: "SeaDex (best)", score: 28000},
		{name: "a marked remux reaches the cutoff", title: "[Nobody] Kura no Shiro - 01 [BD Remux 1080p]", seadex: quality.SeaDexBest, accepted: true,
			quality: "Bluray-1080p Remux", formats: "SeaDex (best),SeaDex Remux", score: 32000},
		{name: "a title tag and a mark do not count twice", title: "[Nobody] Kura no Shiro - 01 [BD 1080p] [SeaDex Best]", seadex: quality.SeaDexBest, accepted: true,
			formats: "SeaDex Best", score: 28000},
		{name: "an alternative pick", title: "[Nobody] Kura no Shiro - 01 [BD 1080p]", seadex: quality.SeaDexAlt, accepted: true, formats: "SeaDex (alt)", score: 12000},
		{name: "2160p Blu-ray is not allowed", title: "[sam] Kura no Shiro - 01 [BD 2160p]", rejections: []string{"quality_not_allowed"}, detail: "Bluray-2160p",
			quality: "Bluray-2160p", formats: "Anime BD Tier 01", score: 1600},
		{name: "nothing known is Sonarr's Unknown", title: "[sam] Kura no Shiro - 01", rejections: []string{"quality_not_allowed"}, detail: "Unknown", quality: "Unknown"},
		{name: "a resolution alone is HDTV, as in Sonarr", title: "[Nobody] Kura no Shiro - 01 (1080p) [Dual Audio]", accepted: true, quality: "HDTV-1080p", formats: "Anime Dual Audio", score: 100},
		{name: "a web tier needs a web source", title: "[Arg0] Kura no Shiro - 01 [WEB-DL 1080p]", accepted: true, quality: "WEBDL-1080p", formats: "Anime WEB Tier 01", score: 800},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := candidate(tc.title)
			c.SeaDex, c.SeaDexListed = tc.seadex, tc.seadex != ""
			d := quality.Evaluate(p, c)
			if d.Accepted != tc.accepted {
				t.Errorf("accepted = %v, want %v (rejections %s)", d.Accepted, tc.accepted, codes(d))
			}
			details := ""
			for _, r := range d.Rejections {
				details += r.Detail + "\n"
			}
			for _, want := range tc.rejections {
				if !strings.Contains(","+codes(d)+",", ","+want+",") {
					t.Errorf("rejections = %s, want %s among them", codes(d), want)
				}
			}
			if tc.detail != "" && !strings.Contains(details, tc.detail) {
				t.Errorf("no rejection names %s:\n%s", tc.detail, details)
			}
			if tc.quality != "" && d.Arr.Quality != tc.quality {
				t.Errorf("quality = %q, want %q", d.Arr.Quality, tc.quality)
			}
			if tc.formats != "" || tc.accepted {
				if got := formats(d); got != tc.formats {
					t.Errorf("formats = %q, want %q", got, tc.formats)
				}
				if d.Arr.FormatScore != tc.score {
					t.Errorf("format score = %d, want %d", d.Arr.FormatScore, tc.score)
				}
			}
			// Every matching format is a contribution with its score.
			n := 0
			for _, c := range d.Contributions {
				if c.Band == quality.BandArrFormat {
					n++
					if !strings.HasPrefix(c.Rule, "format:") || !strings.Contains(c.Note, "custom format score") {
						t.Errorf("contribution %+v does not name the format and its score", c)
					}
				}
			}
			if n != len(d.Arr.Formats) {
				t.Errorf("%d format contributions for %d formats", n, len(d.Arr.Formats))
			}
		})
	}
}

// TestJudasInAnimeLQ is the release the profile was meant to block. The
// real "Anime LQ" has no pattern for Judas (see the case above); with one
// added, as Profilarr would deliver it, the release is rejected and the
// rejection names the format.
func TestJudasInAnimeLQ(t *testing.T) {
	p := animeRemux(t)
	for i, f := range p.Arr.Formats {
		if f.Name == "Anime LQ" {
			f.Specifications = append(append([]quality.ArrSpec{}, f.Specifications...),
				quality.ArrSpec{Name: "Judas", Implementation: quality.ArrSpecTitle, Pattern: `\[Judas\]|-Judas\b`})
			p.Arr.Formats[i] = f
		}
	}
	d := quality.Evaluate(p, candidate("[Judas] Black Clover 001-090 Special [BD 1080p][HEVC x265 10bit][Dual-Audio][Multi-Subs]"))
	if d.Accepted || len(d.Rejections) != 1 || d.Rejections[0].Code != "format_rejected" || !strings.Contains(d.Rejections[0].Detail, `"Anime LQ" (score -100000)`) {
		t.Fatalf("decision = %+v", d.Rejections)
	}
	if got := d.Arr.FormatScore; got != -100000+900+100+1 {
		t.Errorf("format score = %d", got)
	}
}
