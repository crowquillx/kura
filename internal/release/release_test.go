package release

import (
	"slices"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func TestNormalize(t *testing.T) {
	cases := []struct {
		name string
		in   Release
		want func(t *testing.T, r Release)
	}{
		{"hash from magnet, nyaa id, parsed attrs", Release{Title: " [SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234].mkv ",
			Magnet: "magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&dn=x", InfoURL: "https://nyaa.si/view/1776125"},
			func(t *testing.T, r Release) {
				if r.InfoHash != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || r.SourceIDs["nyaa"] != "1776125" || r.Protocol != Torrent {
					t.Errorf("got hash %q ids %v protocol %q", r.InfoHash, r.SourceIDs, r.Protocol)
				}
				if r.Attrs.Resolution.Value != 1080 || r.Attrs.Resolution.Provenance != Parsed || r.Attrs.Group.Value != "SubsPlease" {
					t.Errorf("attrs %+v", r.Attrs)
				}
				if r.Attrs.AudioLanguages.Provenance != Inferred || !slices.Contains(r.Attrs.AudioLanguages.Value, "ja") {
					t.Errorf("audio %+v: Japanese must be inferred, not parsed", r.Attrs.AudioLanguages)
				}
				if r.Attrs.SubtitleFormat.Provenance != Unknown {
					t.Errorf("subtitle format %+v: nothing states it", r.Attrs.SubtitleFormat)
				}
				if r.Key() != "btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
					t.Errorf("key %q", r.Key())
				}
			}},
		{"magnet built from a bare hash", Release{Title: "x", InfoHash: "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"},
			func(t *testing.T, r Release) {
				if r.Magnet != "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb&dn=x" {
					t.Errorf("magnet %q", r.Magnet)
				}
			}},
		{"russian dub is parsed, and dub only", Release{Title: "[AniLibria] Kura no Shiro - 03 [WEBRip 1080p] [RUS Dub]"},
			func(t *testing.T, r Release) {
				a := r.Attrs
				if !slices.Contains(a.AudioLanguages.Value, "ru") || slices.Contains(a.AudioLanguages.Value, "ja") || a.AudioLanguages.Provenance != Parsed || !a.DubOnly.Value {
					t.Errorf("audio %+v dub %+v", a.AudioLanguages, a.DubOnly)
				}
				if a.SourceTier() != "webrip" {
					t.Errorf("source tier %q", a.SourceTier())
				}
			}},
		{"remux, dual audio, batch by range", Release{Title: "[Group] Kura no Shiro (01-04) 1080p BluRay REMUX AVC FLAC 2.0 Dual-Audio"},
			func(t *testing.T, r Release) {
				a := r.Attrs
				if a.SourceTier() != "bd_remux" || !a.DualAudio.Value || !a.Batch.Value || a.AudioCodec.Value != "FLAC" || a.VideoCodec.Value != "H.264" {
					t.Errorf("attrs %+v", a)
				}
				if a.AudioLanguages.Provenance != Inferred {
					t.Errorf("the second language of a dual-audio release is inferred: %+v", a.AudioLanguages)
				}
			}},
		{"files count declares a batch", Release{Title: "[Group] Kura no Shiro [BD 1080p]", Files: 12},
			func(t *testing.T, r Release) {
				if !r.Attrs.Batch.Value || r.Attrs.Batch.Provenance != Declared {
					t.Errorf("batch %+v", r.Attrs.Batch)
				}
			}},
		{"no hash: key from title, size and indexer", Release{Title: "Some  Show - 01", Protocol: Usenet, Size: 10, IndexerID: "7", GUID: "g1"},
			func(t *testing.T, r Release) {
				if r.Key() != "t:some show - 01|10|7" || r.Magnet != "" {
					t.Errorf("key %q magnet %q", r.Key(), r.Magnet)
				}
				if k := r.BlockKeys(); len(k) != 1 || k[0] != "guid:7:g1" {
					t.Errorf("block keys %v", k)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := c.in
			r.Normalize()
			c.want(t, r)
		})
	}
}

func TestInfoHashForms(t *testing.T) {
	// The base32 form of twenty 0xAA bytes.
	if got := NormalizeInfoHash("VKVKVKVKVKVKVKVKVKVKVKVKVKVKVKVK"); got != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("base32: %q", got)
	}
	for _, bad := range []string{"", "<redacted>", "abc", "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"} {
		if NormalizeInfoHash(bad) != "" {
			t.Errorf("%q accepted", bad)
		}
	}
	if NyaaID("https://example.org/view/5", "/torrents.php?id=1") != "" {
		t.Error("a non-nyaa URL gave an ID")
	}
}

func TestDeclareOutranksParse(t *testing.T) {
	r := Release{Title: "[G] Show - 01 [1080p]"}
	r.Normalize()
	r.Declare([]string{"Japanese, English"}, []string{"eng"}, "newznab attr")
	if r.Attrs.AudioLanguages.Provenance != Declared || !slices.Contains(r.Attrs.AudioLanguages.Value, "en") || !slices.Contains(r.Attrs.SubtitleLanguages.Value, "en") {
		t.Errorf("%+v %+v", r.Attrs.AudioLanguages, r.Attrs.SubtitleLanguages)
	}
	if !Declared.Known() || !Parsed.Known() || Inferred.Known() || Unknown.Known() {
		t.Error("Known is wrong")
	}
}

// TestLanguageAttributes: what a name states about its languages becomes a
// parsed attribute, and what a rule adds stays inferred.
func TestLanguageAttributes(t *testing.T) {
	type want struct {
		audio     string
		audioProv Provenance
		subs      string
		subsProv  Provenance
		script    string
	}
	cases := map[string]want{
		// The two releases a monitor grabbed on 2026-12-01.
		"Black Clover E01-170 VOSTFR WEBRIP 720p HDTV":   {"ja", Parsed, "fr", Parsed, ""},
		"Наруто [ТВ-1] / Naruto [01-220] (2002) КПК | P": {"ru", Inferred, "", Unknown, "cyrillic"},
		// Stated audio.
		"Cowboy.Bebop.S01.ITA.ENG.1080p.NFRip.AAC.x265-Pir8":                               {"it+en", Parsed, "", Unknown, ""},
		"Cowboy Bebop S01E01-06 BDRip 1080p Ita Jap x265-NAHOM":                            {"ja+it", Parsed, "", Unknown, ""},
		"Cowboy.BeBop.S01.JAPANESE.1080p.BluRay.REMUX.AVC.TrueHD.5.1-NOGRP[rartv]":         {"ja", Parsed, "", Unknown, ""},
		"Cowboy Bebop Saison 1 FRENCH HDTV":                                                {"fr", Parsed, "", Unknown, ""},
		"[TheFantastics] Cowboy Bebop - VF VOSTFR (Bluray 10bits x264 1080p DTS) (REPACK)": {"ja+fr", Parsed, "fr", Parsed, ""},
		// MULTi alone rules nothing out; with a language named, Japanese
		// beside it is an inference.
		"Cowboy Bebop 1080p CR WEBDL MULTi AAC 2.0 x264 - MateDulce":                  {"ja+en", Inferred, "", Unknown, ""},
		"ONE PIECE 2023 S02 MULTi VFF 1080p WEB EAC3 Atmos x264-TFA":                  {"ja+fr", Inferred, "", Unknown, ""},
		"Cowboy.Bebop.S01E06.Binary.Two-Step.iTALiAN.MULTi.1080p.WEB.x264-MeM.GP.mkv": {"ja+it", Inferred, "", Unknown, ""},
		// Dual audio: one named language is the second track; two are both.
		"Cowboy Bebop Season 1 Dual Audio [Hindi-DD5.1] 720p HDRip ESubs - ExtraMovies": {"ja+hi", Parsed, "en", Parsed, ""},
		"Show.S01.1080p.BluRay.DUAL.ITA.ENG.x264-GRP":                                   {"it+en", Parsed, "", Unknown, ""},
		"[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]":                   {"ja+en", Inferred, "", Unknown, ""},
		// Subtitles.
		"Cowboy Bebop (1998) [S01][Napisy PL][1080p][WEB-DL.H264-zyl]":                                     {"ja", Inferred, "pl", Parsed, ""},
		"星际牛仔.Cowboy.Bebop.S01E05.1080p.H265-官方中字.mp4":                                                     {"ja", Inferred, "zh", Parsed, ""},
		"Cowboy Bebop [1080p][BD][x265][10-bit][粤语中字][Cantonese][Remux]":                                   {"yue", Parsed, "zh", Parsed, ""},
		"[Erai-raws] Cowboy Bebop - 01 ~ 26 [1080p][BATCH][Multiple Subtitle] [ENG][POR-BR][SPA]":          {"ja", Inferred, "en+pt-br+es", Parsed, ""},
		"One.Piece.EP1151.Her.and.Her.Fathers.Dream.2160p.BILI.WEB-DL.JPN.AAC2.0.H.264.MSubs-ToonsHub.mkv": {"ja", Parsed, "en", Inferred, ""},
		"[Group] Show - 05 [1080p][Multi-Subs][Japanese]":                                                  {"ja", Inferred, "en", Inferred, ""},
		// A Japanese or Chinese name is not a foreign script.
		"カウボーイビバップ.Cowboy.Bebop.S01.1998.BluRay.1080p.HEVC.10bit.DTS.GOA":               {"ja", Inferred, "", Unknown, ""},
		"[TxxZ&POPGO&MGRT][Cowboy Bebop TV][BDRip][全][1440x1080p x264 Hi10p Flac][MKV]": {"ja", Inferred, "", Unknown, ""},
		// A Cyrillic name that states its tracks keeps the statement.
		"Ковбой Бибоп / Cowboy Bebop [TV][26 из 26][RUS(ext) JAP+Sub][1998 BDRip][1080p]": {"ja+ru", Parsed, "", Unknown, "cyrillic"},
	}
	for title, w := range cases {
		r := Release{Title: title}
		r.Normalize()
		a := r.Attrs
		if got := strings.Join(a.AudioLanguages.Value, "+"); got != w.audio || a.AudioLanguages.Provenance != w.audioProv {
			t.Errorf("%s\n   audio %q (%s), want %q (%s)", title, got, a.AudioLanguages.Provenance, w.audio, w.audioProv)
		}
		if got := strings.Join(a.SubtitleLanguages.Value, "+"); got != w.subs || a.SubtitleLanguages.Provenance != w.subsProv {
			t.Errorf("%s\n   subtitles %q (%s), want %q (%s)", title, got, a.SubtitleLanguages.Provenance, w.subs, w.subsProv)
		}
		if a.NameScript.Value != w.script || (w.script != "" && a.NameScript.Provenance != Parsed) {
			t.Errorf("%s\n   name script %+v, want %q", title, a.NameScript, w.script)
		}
	}
}
