package parse

import (
	"reflect"
	"testing"
)

// TestLanguageRoles: which languages a name states for the audio and for
// the subtitles. The titles are real: the two a monitor grabbed on
// 2026-12-01, and results of the first live search of that day.
func TestLanguageRoles(t *testing.T) {
	cases := []struct {
		name       string
		audio, sub []string
		orig       bool
	}{
		// The two bad grabs.
		{"Black Clover E01-170 VOSTFR WEBRIP 720p HDTV", nil, []string{"fr"}, true},
		{"Наруто [ТВ-1] / Naruto [01-220] (2002) КПК | P", nil, nil, false},
		// French scene tags.
		{"[TheFantastics] Cowboy Bebop - VF VOSTFR (Bluray 10bits x264 1080p DTS) (REPACK)", []string{"fr"}, []string{"fr"}, true},
		{"Cowboy Bebop 1998 Remastered BR EAC3 VFF VO 1080p x265 10Bits T0M", []string{"fr"}, nil, true},
		{"ONE PIECE 2023 S02 MULTi VFF 1080p WEB EAC3 Atmos x264-TFA", []string{"fr"}, nil, false},
		{"Cowboy Bebop S01 Multi Truefrench 1080p HD Light AC3 5 1 Dread-Team", []string{"fr"}, nil, false},
		{"Cowboy.Bebop.1998.S01.Edition.Collector.MULTI.VFI.REPACK.1080i.BluRay.REMUX.AVC.DTS-HDMA-HDForever", []string{"fr"}, nil, false},
		{"Cowboy Bebop Saison 1 FRENCH HDTV", []string{"fr"}, nil, false},
		{"Show S01E03 VOSTA 1080p WEB x264-GRP", nil, []string{"en"}, true},
		// A bare language is the audio.
		{"Cowboy.Bebop.S01.ITA.ENG.1080p.NFRip.AAC.x265-Pir8", []string{"it", "en"}, nil, false},
		{"Cowboy Bebop S01E01-06 BDRip 1080p Ita Jap x265-NAHOM", []string{"it", "ja"}, nil, false},
		{"Cowboy.Bebop.S01.Remastered.BluRay.720p.HUN.JPN.x264-DenZo", []string{"hu", "ja"}, nil, false},
		{"Cowboy.Bebop.S01.720p.WEB-DL.DD+5.1.Atmos.H.264.HUN-No1", []string{"hu"}, nil, false},
		{"Cowboy Bebop S01 COMPLETE 1080p ENGLISH-HINDI NF 10bit DDP 5 1 x265 [HashMiner]", []string{"en", "hi"}, nil, false},
		{"Cowboy.Bebop.S01.rus.LostFilm.TV", []string{"ru"}, nil, false},
		{"Cowboy.Bebop.S01E06.WEB-DLRip.1080p.ukr.5.1.HDREZKA.STUDIO.mkv", []string{"uk"}, nil, false},
		{"Cowboy Bebop S01 German ML AC3 1080p BluRay 10bit x264-Gerdhanse", []string{"de"}, nil, false},
		{"[FortunaTV] Cowboy Bebop Tengoku no Tobira [BDRip 1920x1040 x264 RUS + JAP].mkv", []string{"ru", "ja"}, nil, false},
		{"Cowboy.BeBop.S01.JAPANESE.1080p.BluRay.REMUX.AVC.TrueHD.5.1-NOGRP[rartv]", []string{"ja"}, nil, false},
		{"Cowboy Bebop (S01)(1999)(Complete)(FHD)(1080p)(x264)(WebDL)(EN-DE-JP)(MultiSUB) PHDTeam", []string{"en", "de", "ja"}, nil, false},
		{"[DB] Cowboy Bebop (1080p) (English + Japanese)", []string{"en", "ja"}, nil, false},
		{"Cowboy Bebop. [Completo][Spanish Audio] + BsoMp3. ByFenki", []string{"es"}, nil, false},
		{"[DVDISO]Cowboy.Bebop.1998.DVDR.NTSC.R4.VOL1-6.LATiNO", []string{"es"}, nil, false},
		{"Show.S01.1080p.BluRay.x264.KOREAN-GRP", []string{"ko"}, nil, false},
		{"cowboy-bebop-dublado-episodio-23", []string{"pt"}, nil, false},
		// A subtitle word governs the languages after it, or takes the one
		// before it.
		{"Cowboy Bebop (1998 1080p x265 Ita FLAC Aac 5.1 Eng Jap Aac 5.1 Sub Ita Eng BDrip) [Accid]", []string{"it", "en", "ja"}, []string{"it", "en"}, false},
		{"Cowboy Bebop-Knockin'on Heaven's Door [1080p H264 Ita.Jap.Eng.Sub.Ita.Eng] [Rady]", []string{"it", "ja", "en"}, []string{"it", "en"}, false},
		{"CowBoy Bebop S1E19-22 [DVD5   ITA JAP   sub ITA] Pack 56 [Tntvillage Scambioetico]", []string{"it", "ja"}, []string{"it"}, false},
		{"Cowboy.Bebop.S01.1080p.BluRay.DUAL-AUDIO.JAP.PT-BR.Funi.Netflix.FLAC.5.1.x264.Sub.PT-BR.ASS-Yatogam1", []string{"ja", "pt-BR"}, []string{"pt-BR"}, false},
		{"[Erai-raws] Cowboy Bebop - 01 ~ 26 [1080p][BATCH][Multiple Subtitle] [ENG][POR-BR][SPA-LA][SPA][ARA][FRE][GER][ITA][RUS]", nil, []string{"en", "pt-BR", "es", "ar", "fr", "de", "it", "ru"}, false},
		{"[ippon] Cowboy Bebop: Tengoku no Tobira [1080p sub esp]", nil, []string{"es"}, false},
		{"Cowboy.Bebop.S01E03.HDTV.Subtitulado.Esp.SC.mp4", nil, []string{"es"}, false},
		{"Cowboy Bebop [BD] (Arabic Subtitles)", nil, []string{"ar"}, false},
		{"[Mo7tas] Cowboy Bebop [BD 1080p] [Multi Arabic Subs] [Full Series Batch]", nil, []string{"ar"}, false},
		{"Ковбой Бибоп / Cowboy Bebop [TV][26 из 26][RUS(ext) JAP+Sub][1998 BDRip][1080p]", []string{"ru", "ja"}, nil, false},
		{"Cowboy Bebop 1-26 Complete 720p [Dual-Audio] [English Subbed] Neroextreme _ NTRG", nil, []string{"en"}, false},
		{"Cowboy.Bebop.S01.720p.WEB-DL.Hindi.5.1-English.ESub.x264-HDHub4u.Tv", []string{"hi", "en"}, []string{"en"}, false},
		{"[Anime] Cowboy Bebop Legendado[PT-BR]  [AAC][MKV]", nil, []string{"pt", "pt-BR"}, false},
		// Polish: only in the clear forms.
		{"Cowboy Bebop (1998) [S01][Napisy PL][1080p][WEB-DL.H264-zyl]", nil, []string{"pl"}, false},
		{"One Piece (2023) [Sezon01] [1080p] [NF] [WEB-DL] [x264] [E-AC3-K83] [Lektor PL i Napisy PL]", []string{"pl"}, []string{"pl"}, false},
		{"[Ex-torrenty.org]Cowboy.Bebop.720p.S01.PL.NF.WEBRip.DD5.1.XviD-H3Q", nil, nil, false},
		// Chinese tags.
		{"Cowboy Bebop [1080p][BD][x265][10-bit][粤语中字][Cantonese][Remux]", []string{"yue"}, []string{"zh"}, false},
		{"【高清剧集网发布 www.BBHDTV.com】星际牛仔[杜比视界版本][全10集][简繁英字幕].Cowboy.Bebop.S01.2160p.NF.WEB-DL.DDP.5.1.Atmos.DV.H.265-BlackTV", nil, []string{"zh-Hans", "zh-Hant", "en"}, false},
		{"星际牛仔.Cowboy.Bebop.S01E05.1080p.H265-官方中字.mp4", nil, []string{"zh"}, false},
		{"[整理搬运] 星际牛仔 (カウボーイビバップ) (Cowboy Bebop)：TV动画+剧场版+漫画+音乐+其他；日语音轨; 外挂简中字幕 (整理时间：2024.03.05)", []string{"ja"}, []string{"zh-Hans"}, false},
		{"[Skymoon-Raws][One Piece][1141][ViuTV][WEB-RIP][CHT][SRT][1080p][AVC AAC] mkv", nil, []string{"zh-Hant"}, false},
		{"[Nekomoe kissaten][Show][03][1080p][JPSC].mp4", nil, []string{"zh-Hans"}, false},
		{"[Group] Show - 03 [国语][1080p]", []string{"zh"}, nil, false},
		// Nothing stated, and words that only look like a language tag.
		{"[SubsPlease] Ao no Hako - 12 (1080p) [3E2B6A12].mkv", nil, nil, false},
		{"[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", nil, nil, false},
		{"[JySzE] Cowboy Bebop [v3] [ITBD] [1080p] [Complete]", nil, nil, false},
		{"[hydes] Cowboy Bebop The Movie - Knockin' on Heaven's Door v2 (IT BD Remux).mkv", nil, nil, false},
		{"[SubsPlease] The French Dispatch of Anime - 03 (1080p) [ABCD1234].mkv", nil, nil, false},
		{"[Group] French Kiss - 05 [720p].mkv", nil, nil, false},
		{"[Group] Latino Heat - 03 [1080p]", nil, nil, false},
		{"[Group] Macross VF-1 - 03 [1080p]", nil, nil, false},
		{"[ITADAKI] Show - 03 [1080p].mkv", nil, nil, false},
		{"[PL] Show - 03 [1080p].mkv", nil, nil, false},
		{"[桜都字幕组] Show - 03 [1080p]", nil, nil, false},
		{"Cowboy Bebop S01E06 Sympathy for the Devil 1080i DTS-HD MA 5 1 AVC REMUX-Fr", nil, nil, false},
		{"Cowboy Bebop (1998-99) Complete [1080p x265 10bit BD ENG AAC + SUBS]", nil, nil, false},
		{"Cowboy Bebop 1080p CR WEBDL MULTi AAC 2.0 x264 - MateDulce", nil, nil, false},
		{"[Judas] Cowboy Bebop - Movie 01 (Knockin' on Heaven's Door)[BD 1080p][HEVC x265 10bit][Multi-Audio][Multi-Subs].mkv", nil, nil, false},
		// A dub names its language.
		{"Cowboy Bebop Complete (Eng Dub) - [720p HEVC x265] - BVz", []string{"en"}, nil, false},
		{"Cowboy Bebop Remix (1998) NTSC R4 6xDVD9 - spanish dub", []string{"es"}, nil, false},
	}
	for _, c := range cases {
		r := Parse(c.name)
		if !reflect.DeepEqual(r.AudioLanguages, c.audio) || !reflect.DeepEqual(r.SubtitleLanguages, c.sub) || r.OriginalAudio != c.orig {
			t.Errorf("%s\n   got  audio %v subtitles %v original %v\n   want audio %v subtitles %v original %v",
				c.name, r.AudioLanguages, r.SubtitleLanguages, r.OriginalAudio, c.audio, c.sub, c.orig)
		}
	}
}

// TestLanguageWordsStayInTitles: a keyword added for a language tag must not
// eat a word of a title or a group.
func TestLanguageWordsStayInTitles(t *testing.T) {
	for name, want := range map[string][2]string{
		"[SubsPlease] The French Dispatch of Anime - 03 (1080p) [ABCD1234].mkv":            {"The French Dispatch of Anime", "SubsPlease"},
		"[Group] Latino Heat - 03 [1080p]":                                                 {"Latino Heat", "Group"},
		"[Group] Macross VF-1 - 03 [1080p]":                                                {"Macross VF-1", "Group"},
		"[ITADAKI] Show - 03 [1080p].mkv":                                                  {"Show", "ITADAKI"},
		"Cowboy.Bebop.S01.720p.WEB-DL.DD+5.1.Atmos.H.264.HUN-No1":                          {"Cowboy Bebop", "No1"},
		"[TheFantastics] Cowboy Bebop - VF VOSTFR (Bluray 10bits x264 1080p DTS) (REPACK)": {"Cowboy Bebop", "TheFantastics"},
	} {
		if r := Parse(name); r.Title != want[0] || r.ReleaseGroup != want[1] {
			t.Errorf("%s: title %q group %q, want %q %q", name, r.Title, r.ReleaseGroup, want[0], want[1])
		}
	}
}

func TestScript(t *testing.T) {
	for name, want := range map[string]string{
		"Наруто [ТВ-1] / Naruto [01-220] (2002) КПК | P":                                "cyrillic",
		"Ковбой Бибоп / Cowboy Bebop [S01] (1998) BDRip-HEVC 1080p | A L L1":            "cyrillic",
		"Cowboy.Bebop.S01.WEB-DLRip.Пифагор":                                            "cyrillic",
		"مقابلة المخرج العريق شينشيرو واتنابي حصريات DVD Cowboy Bebop(1080P_HD).ia.mp4": "arabic",
		"카우보이 비밥 S01 1080p":                                                             "hangul",
		// Japanese and Chinese names are never reported, nor Latin with marks.
		"カウボーイビバップ.Cowboy.Bebop.S01.1998.BluRay.1080p.HEVC.10bit.DTS.GOA":               "",
		"[TxxZ&POPGO&MGRT][Cowboy Bebop TV][BDRip][全][1440x1080p x264 Hi10p Flac][MKV]": "",
		"星际牛仔 COWBOY BEBOP (1998)":                                                      "",
		"[Yūrei] Cowboy Bebop [BD 1080p x265 10bit Opus 5.1 Dual Audio]":                "",
		"[A.A] Kaubôi Bibappu [Aka Cowboy Bebop] [C] [Gr Subbed] [1998]":                "",
		// Two letters are not a word: "из" in a Latin name would not count.
		"Show 26 из 26 [1080p]": "",
		"[Group] ΠΛΑΝΗΤΕΣ - 01": "",
	} {
		if got := Parse(name).Script; got != want {
			t.Errorf("%s: script %q, want %q", name, got, want)
		}
	}
}

func TestStatedEpisodesAndStyle(t *testing.T) {
	cases := []struct {
		name  string
		count int
		scene bool
		title string
	}{
		{"【高清剧集网发布 www.BBHDTV.com】星际牛仔[杜比视界版本][全10集][简繁英字幕].Cowboy.Bebop.S01.2160p.NF.WEB-DL.DDP.5.1.Atmos.DV.H.265-BlackTV", 10, true, "星际牛仔"},
		{"Cowboy Bebop 10 Episodes 1080p WEB-DL", 10, true, "Cowboy Bebop"},
		{"[Group] Show (26 eps) [BD 1080p]", 26, false, "Show"},
		{"星际牛仔 全26话 1080p", 26, true, "星际牛仔"},
		{"Cowboy Bebop episodes 1-26 French by Fabunbutaps!!", 0, true, "Cowboy Bebop"},
		{"Show Season 2 Episodes [1080p]", 0, true, "Show"},
		{"Cowboy.Bebop.S01.1080p.NF.WEB-DL.DDP5.1.Atmos.H.264-GRP", 0, true, "Cowboy Bebop"},
		{"Cowboy Bebop S01 2160p NF WEB-DL x265 10bit HDR DDP5 1 Atmos-HONE[rartv]", 0, true, "Cowboy Bebop"},
		{"Cowboy.BeBop.S01.JAPANESE.1080p.BluRay.REMUX.AVC.TrueHD.5.1-NOGRP[rartv]", 0, true, "Cowboy BeBop"},
		{"[Ex-torrenty.org]Cowboy.Bebop.720p.S01.PL.NF.WEBRip.DD5.1.XviD-H3Q", 0, true, "Cowboy Bebop"},
		{"[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", 0, false, "Cowboy Bebop"},
		{"[JySzE] Cowboy Bebop [v3] [ITBD] [1080p] [Complete]", 0, false, "Cowboy Bebop"},
		{"【喵萌奶茶屋】★10月新番★[Show][03][1080p]", 0, false, "Show"},
	}
	for _, c := range cases {
		r := Parse(c.name)
		if r.StatedEpisodes != c.count || r.SceneStyle() != c.scene || r.Title != c.title {
			t.Errorf("%s: stated %d scene %v title %q, want %d %v %q", c.name, r.StatedEpisodes, r.SceneStyle(), r.Title, c.count, c.scene, c.title)
		}
	}
	// A disc is a volume, not an episode.
	if r := Parse("Cowboy Bebop [1998] Disc 1-2 Latino YG"); r.Volume != 1 || r.VolumeEnd != 2 || len(r.Episodes) != 0 {
		t.Errorf("disc range: volume %d-%d episodes %v", r.Volume, r.VolumeEnd, r.Episodes)
	}
	if r := Parse("[JySzE] Cowboy Bebop [v3] [ITBD] [1080p] [Complete]"); r.Source != "BD" {
		t.Errorf("ITBD: source %q", r.Source)
	}
}
