package anidb

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func TestEncodeValue(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain", "kura", "kura"},
		{"ampersand ends a value unless escaped", "pa&ss", "pa&amp;ss"},
		{"already escaped text is escaped again", "a&amp;b", "a&amp;amp;b"},
		{"newline ends the packet unless escaped", "line one\nline two", "line one<br />line two"},
		{"windows newline", "a\r\nb", "a<br />b"},
		{"apostrophe is not special in a request", "it's", "it's"},
		{"pipe is not special in a request", "a|b", "a|b"},
		{"equals sign and space pass", "a = b", "a = b"},
		{"non-ASCII passes: the session is UTF-8", "蔵", "蔵"},
	} {
		if got := encodeValue(c.in); got != c.want {
			t.Errorf("%s: encodeValue(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestDecodeField(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain", "Kura no Shiro", "Kura no Shiro"},
		{"backtick stands for an apostrophe", "Kura`s Castle", "Kura's Castle"},
		{"br stands for a newline", "one<br />two", "one\ntwo"},
		{"a slash may have been a pipe and stays a slash", "A/B", "A/B"},
		{"all three", "it`s<br />A/B", "it's\nA/B"},
	} {
		if got := decodeField(c.in); got != c.want {
			t.Errorf("%s: decodeField(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
	if got := splitList("japanese'english'german"); !reflect.DeepEqual(got, []string{"japanese", "english", "german"}) {
		t.Errorf("splitList = %v", got)
	}
	if got := splitList(""); got != nil {
		t.Errorf("splitList of nothing = %v", got)
	}
}

func TestBuildCommand(t *testing.T) {
	for _, c := range []struct {
		cmd    string
		params []param
		want   string
	}{
		{"PING", nil, "PING"},
		{"PING", []param{{"tag", "k1"}}, "PING tag=k1"},
		{"AUTH", []param{{"user", "u"}, {"pass", "p&q"}, {"protover", "3"}, {"client", "c"}, {"clientver", "1"}, {"enc", "UTF8"}, {"tag", "k2"}},
			"AUTH user=u&pass=p&amp;q&protover=3&client=c&clientver=1&enc=UTF8&tag=k2"},
		{"FILE", []param{{"size", "177747474"}, {"ed2k", "0123456789abcdef0123456789abcdef"}, {"fmask", FileFMask}, {"amask", FileAMask}, {"s", "abc"}},
			"FILE size=177747474&ed2k=0123456789abcdef0123456789abcdef&fmask=77F8C0E000&amask=00008040&s=abc"},
	} {
		if got := buildCommand(c.cmd, c.params); got != c.want {
			t.Errorf("buildCommand = %q, want %q", got, c.want)
		}
	}
}

func TestParseReply(t *testing.T) {
	for _, c := range []struct {
		name, in string
		want     Reply
		bad      bool
	}{
		{name: "tagged with data", in: "k1 220 FILE\n1|2|3\n", want: Reply{Tag: "k1", Code: 220, Text: "FILE", Lines: []string{"1|2|3"}}},
		{name: "untagged", in: "300 PONG\n", want: Reply{Code: 300, Text: "PONG"}},
		{name: "auth with session key", in: "k2 200 sKey LOGIN ACCEPTED\n", want: Reply{Tag: "k2", Code: 200, Text: "sKey LOGIN ACCEPTED"}},
		{name: "ban with reason", in: "555 BANNED - too many packets\n", want: Reply{Code: 555, Text: "BANNED - too many packets"}},
		{name: "several data lines", in: "k3 322 MULTIPLE FILES FOUND\n1|2\n3\n", want: Reply{Tag: "k3", Code: 322, Text: "MULTIPLE FILES FOUND", Lines: []string{"1|2", "3"}}},
		{name: "no trailing newline", in: "k4 320 NO SUCH FILE", want: Reply{Tag: "k4", Code: 320, Text: "NO SUCH FILE"}},
		{name: "code only", in: "k5 203", want: Reply{Tag: "k5", Code: 203}},
		{name: "compressed packets are refused", in: "\x00\x00x\x9c", bad: true},
		{name: "no code", in: "hello world", bad: true},
		{name: "empty", in: "", bad: true},
	} {
		got, err := parseReply([]byte(c.in))
		if c.bad {
			if !errors.Is(err, ErrProtocol) {
				t.Errorf("%s: err = %v, want ErrProtocol", c.name, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v (%v), want %+v", c.name, got, err, c.want)
		}
	}
}

func TestMasks(t *testing.T) {
	if FileFMask != "77F8C0E000" || FileAMask != "00008040" {
		t.Fatalf("masks = %s %s", FileFMask, FileAMask)
	}
	want := []string{"aid", "eid", "gid", "other_episodes", "deprecated", "state", "size", "ed2k", "md5", "sha1", "crc32",
		"quality", "source", "dub_language", "sub_language", "length", "epno", "group_short_name"}
	if !reflect.DeepEqual(fileOrder, want) {
		t.Fatalf("field order = %v", fileOrder)
	}
	// The masks of another client and the mask proposed for a hashless one,
	// both quoted in the research (section 1.2), decode to the fields the
	// research names for them.
	for _, c := range []struct {
		table [][8]string
		mask  string
		want  string
	}{
		{fileMaskFields, "7700C0D900", "aid eid gid other_episodes deprecated state quality source dub_language sub_language description aired_date anidb_file_name"},
		{fileAnimeMaskFields, "000000C0", "group_name group_short_name"},
		{fileMaskFields, "77F8C0F900", "aid eid gid other_episodes deprecated state size ed2k md5 sha1 crc32 quality source dub_language sub_language length description aired_date anidb_file_name"},
		{fileAnimeMaskFields, "000080C0", "epno group_name group_short_name"},
	} {
		got, err := maskOrder(c.table, c.mask)
		if err != nil || strings.Join(got, " ") != c.want {
			t.Errorf("maskOrder(%s) = %v (%v)", c.mask, got, err)
		}
	}
	// Unused and reserved bits are "illegal input" at AniDB; they must not
	// be built or accepted.
	for _, mask := range []string{"8000000000", "0004000000", "0001000000", "xx", "77"} {
		if _, err := maskOrder(fileMaskFields, mask); err == nil {
			t.Errorf("maskOrder(%s) was accepted", mask)
		}
	}
	if _, _, err := buildMask(fileMaskFields, "aid", "no_such_field"); err == nil {
		t.Error("buildMask accepted an unknown field")
	}
}

// fileLine builds a FILE data line in Kura's field order from named
// values. Every ID in it is invented.
func fileLine(v map[string]string) string {
	fields := []string{v["fid"]}
	for _, name := range fileOrder {
		fields = append(fields, v[name])
	}
	return strings.Join(fields, "|")
}

func TestDecodeFile(t *testing.T) {
	base := map[string]string{"fid": "9900001", "aid": "800001", "eid": "8100005", "gid": "7001", "deprecated": "0", "state": "1",
		"size": "919569782", "ed2k": "0123456789abcdef0123456789abcdef", "md5": "aa", "sha1": "bb", "crc32": "93b33ebd",
		"quality": "high", "source": "www", "dub_language": "japanese", "sub_language": "english'german", "length": "1440",
		"epno": "05", "group_short_name": "Kura`s"}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	r, err := decodeFile(fileOrder, fileLine(base))
	if err != nil {
		t.Fatal(err)
	}
	want := FileRecord{FID: 9900001, AID: 800001, EID: 8100005, GID: 7001, State: 1, CRCOK: true, Version: 1, Size: 919569782,
		ED2K: "0123456789ABCDEF0123456789ABCDEF", MD5: "AA", SHA1: "BB", CRC32: "93B33EBD", Quality: "high", Source: "www",
		AudioLangs: []string{"japanese"}, SubLangs: []string{"english", "german"}, LengthSeconds: 1440, EpNo: "05", GroupShort: "Kura's"}
	if !reflect.DeepEqual(*r, want) {
		t.Errorf("got  %+v\nwant %+v", *r, want)
	}
	yes, no := true, false
	for _, c := range []struct {
		name string
		line string
		chk  func(*FileRecord) bool
	}{
		{"version 2, CRC ok", fileLine(with("state", "5")), func(r *FileRecord) bool { return r.Version == 2 && r.CRCOK && !r.CRCErr && r.Censored == nil }},
		{"version 3, CRC error", fileLine(with("state", "10")), func(r *FileRecord) bool { return r.Version == 3 && r.CRCErr && !r.CRCOK }},
		{"version 4", fileLine(with("state", "16")), func(r *FileRecord) bool { return r.Version == 4 }},
		{"version 5", fileLine(with("state", "32")), func(r *FileRecord) bool { return r.Version == 5 }},
		{"censored", fileLine(with("state", "129")), func(r *FileRecord) bool { return reflect.DeepEqual(r.Censored, &yes) }},
		{"uncensored", fileLine(with("state", "65")), func(r *FileRecord) bool { return reflect.DeepEqual(r.Censored, &no) }},
		{"deprecated", fileLine(with("deprecated", "1")), func(r *FileRecord) bool { return r.Deprecated }},
		{"other episodes with percentages", fileLine(with("other_episodes", "8100006,100'8100007,50")), func(r *FileRecord) bool {
			return reflect.DeepEqual(r.OtherEpisodes, []OtherEpisode{{8100006, 100}, {8100007, 50}})
		}},
		{"a percentage out of range is clamped", fileLine(with("other_episodes", "8100006,250'8100007,0")), func(r *FileRecord) bool {
			return reflect.DeepEqual(r.OtherEpisodes, []OtherEpisode{{8100006, 100}, {8100007, 1}})
		}},
		{"empty optional fields", fileLine(with("md5", "", "sha1", "", "sub_language", "", "length", "")), func(r *FileRecord) bool {
			return r.MD5 == "" && r.SubLangs == nil && r.LengthSeconds == 0
		}},
	} {
		r, err := decodeFile(fileOrder, c.line)
		if err != nil || !c.chk(r) {
			t.Errorf("%s: %+v (%v)", c.name, r, err)
		}
	}
	for _, c := range []struct{ name, line string }{
		{"too few fields", "9900001|800001"},
		{"too many fields", fileLine(base) + "|extra"},
		{"no file ID", fileLine(with("fid", ""))},
		{"size is not a number", fileLine(with("size", "big"))},
		{"other episodes are not IDs", fileLine(with("other_episodes", "x,100"))},
	} {
		if _, err := decodeFile(fileOrder, c.line); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: err = %v, want ErrProtocol", c.name, err)
		}
	}
}

func TestDecodeEpisode(t *testing.T) {
	r, err := decodeEpisode("8100005|800001|24|750|12|S2|Kura`s Day|Kura no Hi|蔵の日|1796000000|2")
	if err != nil {
		t.Fatal(err)
	}
	want := EpisodeRecord{EID: 8100005, AID: 800001, Length: 24, EpNo: "S2", Kind: domain.KindSpecial, Number: 2, Title: "Kura's Day", Romaji: "Kura no Hi", Kanji: "蔵の日", Aired: 1796000000}
	if *r != want {
		t.Errorf("got %+v", *r)
	}
	for _, bad := range []string{"", "1|2|3", "0|800001|24|0|0|1|a|b|c|0|1", "8100005|800001|24|0|0|S2|a|b|c|0|1", "8100005|800001|24|0|0|X9|a|b|c|0|"} {
		if _, err := decodeEpisode(bad); !errors.Is(err, ErrProtocol) {
			t.Errorf("decodeEpisode(%q) err = %v", bad, err)
		}
	}
}

func TestParseEpNo(t *testing.T) {
	for _, c := range []struct {
		epno, typ string
		kind      domain.EpKind
		n         int
		bad       bool
	}{
		{"1", "1", "R", 1, false}, {"07", "", "R", 7, false}, {"1100", "1", "R", 1100, false},
		{"S2", "2", "S", 2, false}, {"s2", "", "S", 2, false}, {"C1", "3", "C", 1, false},
		{"T3", "4", "T", 3, false}, {"P1", "5", "P", 1, false}, {"O4", "6", "O", 4, false},
		{"S2", "1", "", 0, true}, {"2", "2", "", 0, true}, {"X1", "", "", 0, true}, {"R1", "", "", 0, true},
		{"0", "", "", 0, true}, {"", "", "", 0, true}, {"S", "", "", 0, true}, {"1-2", "", "", 0, true}, {"1", "9", "", 0, true},
	} {
		k, n, err := ParseEpNo(c.epno, c.typ)
		if (err != nil) != c.bad || k != c.kind || n != c.n {
			t.Errorf("ParseEpNo(%q, %q) = %q %d %v", c.epno, c.typ, k, n, err)
		}
	}
}

func FuzzParseReply(f *testing.F) {
	for _, s := range []string{"k1 220 FILE\n1|2|3\n", "300 PONG", "\x00\x00", "k 555 BANNED - x\n", ""} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := parseReply(b)
		if err != nil {
			return
		}
		for _, l := range r.Lines {
			_, _ = decodeFile(fileOrder, l)
			_, _ = decodeEpisode(l)
			_, _ = decodeAnime(animeOrder, l)
		}
	})
}

func FuzzParseAnime(f *testing.F) {
	f.Add([]byte(`<anime id="1"><titles><title xml:lang="en" type="main">x</title></titles><episodes><episode id="2"><epno type="1">1</epno></episode></episodes></anime>`))
	f.Add([]byte(`<error code="500">banned</error>`))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = ParseAnime(b) })
}
