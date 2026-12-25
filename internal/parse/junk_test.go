package parse

import (
	"strings"
	"testing"
)

// TestSiteJunk: site banners and tracker tags are not part of a release
// name. The titles are from the first live search (2026-12-01).
func TestSiteJunk(t *testing.T) {
	cases := []struct {
		in       string
		stripped string
		title    string
		group    string
	}{
		{"www.UIndex.org    -    Cowboy Bebop S01 BluRay 1080i DTS-HD MA 5 1 AVC REMUX-FraMeSToR",
			"Cowboy Bebop S01 BluRay 1080i DTS-HD MA 5 1 AVC REMUX-FraMeSToR", "Cowboy Bebop", "FraMeSToR"},
		{"www.UIndex.org    -    Cowboy Bebop S01E17 Mushroom Samba 1080i DTS-HD MA 5 1 AVC REMUX-FraMeSToR",
			"Cowboy Bebop S01E17 Mushroom Samba 1080i DTS-HD MA 5 1 AVC REMUX-FraMeSToR", "Cowboy Bebop", "FraMeSToR"},
		{"Cowboy Bebop S01 1080p NF WEBRip DDP5 1 Atmos x264-AGLET[rartv]", "Cowboy Bebop S01 1080p NF WEBRip DDP5 1 Atmos x264-AGLET", "Cowboy Bebop", "AGLET"},
		{"Cowboy.BeBop.S01.JAPANESE.1080p.BluRay.REMUX.AVC.TrueHD.5.1-NOGRP[rartv]", "Cowboy.BeBop.S01.JAPANESE.1080p.BluRay.REMUX.AVC.TrueHD.5.1-NOGRP", "Cowboy BeBop", "NOGRP"},
		{"Cowboy Bebop S01E03 720p WEB H264-GGWP [eztv re]", "Cowboy Bebop S01E03 720p WEB H264-GGWP", "Cowboy Bebop", "GGWP"},
		{"Cowboy Bebop S01E03 720p WEB H264-GGWP[eztv]", "Cowboy Bebop S01E03 720p WEB H264-GGWP", "Cowboy Bebop", "GGWP"},
		{"Cowboy.Bebop.S01E03.1080p.WEB.H264-GGWP[TGx]", "Cowboy.Bebop.S01E03.1080p.WEB.H264-GGWP", "Cowboy Bebop", "GGWP"},
		{"Cowboy.Bebop.S01E03.1080p.WEB.H264-GGWP[rarbg]", "Cowboy.Bebop.S01E03.1080p.WEB.H264-GGWP", "Cowboy Bebop", "GGWP"},
		{"ONE PIECE S02E06 NAMI DEEREST 1080p NF WEB-DL DDP5 1 Atmos H 264-XEBEC[EZTVx.to].mkv",
			"ONE PIECE S02E06 NAMI DEEREST 1080p NF WEB-DL DDP5 1 Atmos H 264-XEBEC.mkv", "ONE PIECE", "XEBEC"},
		{"[Ex-torrenty.org]Cowboy.Bebop.720p.S01.PL.NF.WEBRip.DD5.1.XviD-H3Q", "Cowboy.Bebop.720p.S01.PL.NF.WEBRip.DD5.1.XviD-H3Q", "Cowboy Bebop", "H3Q"},
		{"[www.example-site.nom.es] Cowboy Bebop - 05 [720p]", "Cowboy Bebop - 05 [720p]", "Cowboy Bebop", ""},
		{"【高清剧集网发布 www.BBHDTV.com】Cowboy.Bebop.S01.2160p.NF.WEB-DL.DDP.5.1.Atmos.DV.H.265-BlackTV",
			"Cowboy.Bebop.S01.2160p.NF.WEB-DL.DDP.5.1.Atmos.DV.H.265-BlackTV", "Cowboy Bebop", "BlackTV"},
		{"Cowboy Bebop 1X5X6X7 HDTV XviD www.peliculasgratis.nom.es", "Cowboy Bebop 1X5X6X7 HDTV XviD", "", ""},
		{"[DVD5 ITA-JAP] Cowboy Bebop - The Movie [colombo-bt.org]", "[DVD5 ITA-JAP] Cowboy Bebop - The Movie", "", ""},

		// Kept: real groups, titles and tags that only look similar.
		{"[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", "", "Cowboy Bebop", "Arid"},
		{"[JySzE] Cowboy Bebop - 22 [v3].mkv", "", "Cowboy Bebop", "JySzE"},
		{"【喵萌奶茶屋】★04月新番★[Title Here][01][1080p][简日双语]", "", "", ""},
		{"【推しの子】 - 01 [1080p].mkv", "", "", ""},
		{"[SubsPlease] Sousou no Frieren - 03 (1080p) [8C5B2A1F].mkv", "", "Sousou no Frieren", "SubsPlease"},
		{"[Erai-raws] Title - 01 [1080p][Multiple Subtitle]", "", "Title", "Erai-raws"},
		{"Title.S01E01.1080p.WEB.H.264-GRP", "", "Title", "GRP"},
		{"[rartv]", "", "", ""},
		{"www.UIndex.org - ", "", "", ""},
	}
	for _, c := range cases {
		want := c.stripped
		if want == "" {
			want = c.in
		}
		// junkSpans reads a name without its extension.
		base, want := strings.TrimSuffix(c.in, ".mkv"), strings.TrimSuffix(want, ".mkv")
		if lead, trail := junkSpans(base); base[lead:trail] != want {
			t.Errorf("junkSpans(%q)\n keeps %q\n want  %q", base, base[lead:trail], want)
		}
		r := Parse(c.in)
		checkInvariants(t, c.in, r)
		if c.title != "" && r.Title != c.title {
			t.Errorf("Parse(%q).Title = %q, want %q", c.in, r.Title, c.title)
		}
		if c.group != "" && r.ReleaseGroup != c.group {
			t.Errorf("Parse(%q).ReleaseGroup = %q, want %q", c.in, r.ReleaseGroup, c.group)
		}
	}
	// The junk is recorded, with its span, and not as an unknown word.
	r := Parse("www.UIndex.org    -    Cowboy Bebop S01 1080p x264-AGLET[rartv]")
	var rules []string
	for _, tk := range r.Tokens {
		if tk.Class == ClassInfo {
			rules = append(rules, tk.Rule+"="+tk.Text)
		}
	}
	if len(rules) != 2 || rules[0] != "site_banner=www.UIndex.org" || rules[1] != "tracker_tag=[rartv]" {
		t.Errorf("info tokens %q", rules)
	}
}
