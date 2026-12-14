package anidb

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
)

// param is one command parameter. Order is kept: the documented examples
// list parameters in a fixed order and nothing is gained by shuffling them.
type param struct{ key, value string }

// encodeValue escapes a parameter value for a UDP command: "&" would end
// the value and a newline would end the packet, so they are written as
// "&amp;" and "<br />". (UDP API definition, "Content Encoding"; see
// README.md for how that text was obtained.)
func encodeValue(v string) string {
	v = strings.ReplaceAll(v, "&", "&amp;")
	v = strings.ReplaceAll(v, "\r\n", "\n")
	return strings.ReplaceAll(v, "\n", "<br />")
}

// buildCommand renders "COMMAND key=value&key=value".
func buildCommand(cmd string, params []param) string {
	var sb strings.Builder
	sb.WriteString(cmd)
	for i, p := range params {
		if i == 0 {
			sb.WriteByte(' ')
		} else {
			sb.WriteByte('&')
		}
		sb.WriteString(p.key)
		sb.WriteByte('=')
		sb.WriteString(encodeValue(p.value))
	}
	return sb.String()
}

// decodeField reverses the escaping AniDB applies to a data field of a
// reply: "<br />" stands for a newline and "`" for an apostrophe. A "|" in
// the original text arrives as "/", which cannot be told from a real "/"
// and is left as it is.
func decodeField(s string) string {
	s = strings.ReplaceAll(s, "<br />", "\n")
	s = strings.ReplaceAll(s, "<br/>", "\n")
	return strings.ReplaceAll(s, "`", "'")
}

// splitFields splits one data line on the field separator "|".
func splitFields(line string) []string { return strings.Split(line, "|") }

// splitList splits a field that holds a list, whose separator is "'".
func splitList(field string) []string {
	if field == "" {
		return nil
	}
	return strings.Split(field, "'")
}

// Reply is one decoded reply packet.
type Reply struct {
	Tag  string
	Code int
	// Text is the rest of the first line: "FILE", "LOGIN ACCEPTED", ...
	Text string
	// Lines are the data lines, undecoded.
	Lines []string
}

func isCode(s string) bool {
	return len(s) == 3 && s[0] >= '0' && s[0] <= '9' && s[1] >= '0' && s[1] <= '9' && s[2] >= '0' && s[2] <= '9'
}

// parseReply reads "[tag ]code text\ndata...". A compressed packet (two
// leading zero bytes) is refused: Kura never asks for compression.
func parseReply(pkt []byte) (Reply, error) {
	if len(pkt) >= 2 && pkt[0] == 0 && pkt[1] == 0 {
		return Reply{}, fmt.Errorf("%w: compressed packet, which was not requested", ErrProtocol)
	}
	text := strings.TrimRight(string(pkt), "\n")
	first, rest, _ := strings.Cut(text, "\n")
	first = strings.TrimRight(first, "\r")
	var r Reply
	tok, after, _ := strings.Cut(first, " ")
	if !isCode(tok) {
		r.Tag = tok
		tok, after, _ = strings.Cut(after, " ")
	}
	if !isCode(tok) {
		return Reply{}, fmt.Errorf("%w: no return code", ErrProtocol)
	}
	r.Code, _ = strconv.Atoi(tok)
	r.Text = after
	if rest != "" {
		for _, l := range strings.Split(rest, "\n") {
			r.Lines = append(r.Lines, strings.TrimRight(l, "\r"))
		}
	}
	return r, nil
}

// The FILE masks, most significant bit first. An empty name is an unused
// or reserved bit; asking for one is answered with "illegal input", so
// buildMask refuses it. docs/research/anidb-identification.md, section 1.2.
var fileMaskFields = [][8]string{
	{"", "aid", "eid", "gid", "mylist_id", "other_episodes", "deprecated", "state"},
	{"size", "ed2k", "md5", "sha1", "crc32", "", "video_colour_depth", ""},
	{"quality", "source", "audio_codec", "audio_bitrate", "video_codec", "video_bitrate", "video_resolution", "file_type"},
	{"dub_language", "sub_language", "length", "description", "aired_date", "", "", "anidb_file_name"},
	{"mylist_state", "mylist_filestate", "mylist_viewed", "mylist_viewdate", "mylist_storage", "mylist_source", "mylist_other", ""},
}

var fileAnimeMaskFields = [][8]string{
	{"anime_total_episodes", "highest_episode_number", "year", "type", "related_aid_list", "related_aid_type", "category_list", ""},
	{"romaji_name", "kanji_name", "english_name", "other_name", "short_name_list", "synonym_list", "", ""},
	{"epno", "ep_name", "ep_romaji_name", "ep_kanji_name", "episode_rating", "episode_vote_count", "", ""},
	{"group_name", "group_short_name", "", "", "", "", "", "date_aid_record_updated"},
}

// buildMask returns the hex mask that selects the wanted fields of a table
// and the fields in the order the reply carries them (table order).
func buildMask(table [][8]string, want ...string) (mask string, order []string, err error) {
	wanted := map[string]bool{}
	for _, w := range want {
		wanted[w] = true
	}
	raw := make([]byte, len(table))
	for i, row := range table {
		for bit, name := range row {
			if name != "" && wanted[name] {
				raw[i] |= 1 << (7 - bit)
				order = append(order, name)
				delete(wanted, name)
			}
		}
	}
	for w := range wanted {
		return "", nil, fmt.Errorf("anidb: %q is not a field of this mask", w)
	}
	return strings.ToUpper(hex.EncodeToString(raw)), order, nil
}

// maskOrder returns the fields a hex mask selects, in reply order.
func maskOrder(table [][8]string, mask string) ([]string, error) {
	raw, err := hex.DecodeString(mask)
	if err != nil || len(raw) != len(table) {
		return nil, fmt.Errorf("anidb: mask %q is not %d bytes of hex", mask, len(table))
	}
	var order []string
	for i, row := range table {
		for bit, name := range row {
			if raw[i]&(1<<(7-bit)) == 0 {
				continue
			}
			if name == "" {
				return nil, fmt.Errorf("anidb: mask %q selects an unused bit", mask)
			}
			order = append(order, name)
		}
	}
	return order, nil
}

// The fields Kura asks FILE for. Byte 2 (size and hashes) and the length
// are what a client that did not hash the file needs to compare; the masks
// are derived from the table and have not been sent to AniDB.
var (
	fileWant  = []string{"aid", "eid", "gid", "other_episodes", "deprecated", "state", "size", "ed2k", "md5", "sha1", "crc32", "quality", "source", "dub_language", "sub_language", "length"}
	animeWant = []string{"epno", "group_short_name"}
)

// FileFMask and FileAMask are the masks of Kura's FILE command.
var FileFMask, FileAMask, fileOrder = func() (string, string, []string) {
	f, fo, err := buildMask(fileMaskFields, fileWant...)
	if err != nil {
		panic(err)
	}
	a, ao, err := buildMask(fileAnimeMaskFields, animeWant...)
	if err != nil {
		panic(err)
	}
	return f, a, append(fo, ao...)
}()

// File state bits (section 1.2).
const (
	stateCRCOK      = 1
	stateCRCErr     = 2
	stateV2         = 4
	stateV3         = 8
	stateV4         = 16
	stateV5         = 32
	stateUncensored = 64
	stateCensored   = 128
)

// OtherEpisode is one entry of a file's "other episodes" list: an episode
// the file also covers, and the percentage of that episode it covers.
// AniDB gives no position inside the episode.
type OtherEpisode struct {
	EID     int `json:"eid"`
	Percent int `json:"percent"`
}

// FileRecord is an AniDB file record as FILE returns it.
type FileRecord struct {
	FID        int   `json:"fid"`
	AID        int   `json:"aid"`
	EID        int   `json:"eid"`
	GID        int   `json:"gid"`
	State      int   `json:"state"`
	CRCOK      bool  `json:"crc_ok"`
	CRCErr     bool  `json:"crc_error"`
	Version    int   `json:"version"`
	Censored   *bool `json:"censored"` // nil when AniDB states neither
	Deprecated bool  `json:"deprecated"`
	Size       int64 `json:"size"`
	// The hashes are AniDB's record of the file. Kura compares none of
	// them with content: it has read no content.
	ED2K          string         `json:"ed2k"`
	MD5           string         `json:"md5,omitempty"`
	SHA1          string         `json:"sha1,omitempty"`
	CRC32         string         `json:"crc32,omitempty"`
	Quality       string         `json:"quality,omitempty"`
	Source        string         `json:"source,omitempty"`
	AudioLangs    []string       `json:"audio_languages,omitempty"`
	SubLangs      []string       `json:"sub_languages,omitempty"`
	LengthSeconds int            `json:"length_seconds"`
	OtherEpisodes []OtherEpisode `json:"other_episodes,omitempty"`
	EpNo          string         `json:"epno"`
	GroupShort    string         `json:"group_short_name,omitempty"`
}

func parseOtherEpisodes(field string) ([]OtherEpisode, error) {
	var out []OtherEpisode
	for _, item := range splitList(field) {
		id, pct, ok := strings.Cut(item, ",")
		eid, err := strconv.Atoi(strings.TrimSpace(id))
		if err != nil || eid <= 0 {
			return nil, fmt.Errorf("%w: other-episodes entry %q", ErrProtocol, clip(item, 40))
		}
		p := 100
		if ok {
			if p, err = strconv.Atoi(strings.TrimSpace(pct)); err != nil {
				return nil, fmt.Errorf("%w: other-episodes entry %q", ErrProtocol, clip(item, 40))
			}
		}
		if p < 1 {
			p = 1
		}
		if p > 100 {
			p = 100
		}
		out = append(out, OtherEpisode{EID: eid, Percent: p})
	}
	return out, nil
}

// decodeFile reads the data line of a 220 FILE reply. order is the field
// list the masks selected; the fid always comes first.
func decodeFile(order []string, line string) (*FileRecord, error) {
	fields := splitFields(line)
	if len(fields) != len(order)+1 {
		return nil, fmt.Errorf("%w: FILE returned %d fields, the masks select %d", ErrProtocol, len(fields), len(order)+1)
	}
	num := func(name, s string) (int64, error) {
		if s == "" {
			return 0, nil
		}
		n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%w: FILE field %s is not a number", ErrProtocol, name)
		}
		return n, nil
	}
	r := &FileRecord{Version: 1}
	fid, err := num("fid", fields[0])
	if err != nil || fid <= 0 {
		return nil, fmt.Errorf("%w: FILE returned no file ID", ErrProtocol)
	}
	r.FID = int(fid)
	for i, name := range order {
		v := fields[i+1]
		var n int64
		switch name {
		case "aid", "eid", "gid", "deprecated", "state", "size", "length":
			if n, err = num(name, v); err != nil {
				return nil, err
			}
		}
		switch name {
		case "aid":
			r.AID = int(n)
		case "eid":
			r.EID = int(n)
		case "gid":
			r.GID = int(n)
		case "deprecated":
			r.Deprecated = n != 0
		case "state":
			r.State = int(n)
			r.CRCOK, r.CRCErr = n&stateCRCOK != 0, n&stateCRCErr != 0
			switch {
			case n&stateV5 != 0:
				r.Version = 5
			case n&stateV4 != 0:
				r.Version = 4
			case n&stateV3 != 0:
				r.Version = 3
			case n&stateV2 != 0:
				r.Version = 2
			}
			if n&stateCensored != 0 {
				t := true
				r.Censored = &t
			} else if n&stateUncensored != 0 {
				f := false
				r.Censored = &f
			}
		case "size":
			r.Size = n
		case "length":
			r.LengthSeconds = int(n)
		case "ed2k":
			r.ED2K = strings.ToUpper(v)
		case "md5":
			r.MD5 = strings.ToUpper(v)
		case "sha1":
			r.SHA1 = strings.ToUpper(v)
		case "crc32":
			r.CRC32 = strings.ToUpper(v)
		case "quality":
			r.Quality = decodeField(v)
		case "source":
			r.Source = decodeField(v)
		case "dub_language":
			r.AudioLangs = splitList(v)
		case "sub_language":
			r.SubLangs = splitList(v)
		case "other_episodes":
			if r.OtherEpisodes, err = parseOtherEpisodes(v); err != nil {
				return nil, err
			}
		case "epno":
			r.EpNo = v
		case "group_short_name":
			r.GroupShort = decodeField(v)
		}
	}
	return r, nil
}

// EpisodeRecord is the reply of EPISODE (section 1.3).
type EpisodeRecord struct {
	EID    int           `json:"eid"`
	AID    int           `json:"aid"`
	Length int           `json:"length_minutes"`
	EpNo   string        `json:"epno"`
	Kind   domain.EpKind `json:"kind"`
	Number int           `json:"number"`
	Title  string        `json:"title"`
	Romaji string        `json:"title_romaji"`
	Kanji  string        `json:"title_kanji"`
	// Aired is a Unix time in seconds; 0 when unknown.
	Aired int64 `json:"aired"`
}

// decodeEpisode reads "{eid}|{aid}|{length}|{rating}|{votes}|{epno}|{eng}|
// {romaji}|{kanji}|{aired}|{type}".
func decodeEpisode(line string) (*EpisodeRecord, error) {
	f := splitFields(line)
	if len(f) < 10 {
		return nil, fmt.Errorf("%w: EPISODE returned %d fields", ErrProtocol, len(f))
	}
	eid, err1 := strconv.Atoi(f[0])
	aid, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || eid <= 0 || aid <= 0 {
		return nil, fmt.Errorf("%w: EPISODE returned no usable IDs", ErrProtocol)
	}
	typ := ""
	if len(f) > 10 {
		typ = f[10]
	}
	kind, n, err := ParseEpNo(f[5], typ)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	r := &EpisodeRecord{EID: eid, AID: aid, EpNo: f[5], Kind: kind, Number: n,
		Title: decodeField(f[6]), Romaji: decodeField(f[7]), Kanji: decodeField(f[8])}
	r.Length, _ = strconv.Atoi(f[2])
	r.Aired, _ = strconv.ParseInt(f[9], 10, 64)
	return r, nil
}

// The ANIME mask. Unlike the FILE masks it is not in the research
// document: the bit positions below are recalled from the UDP API
// definition and are unverified (see README.md). Kura's flows do not depend
// on this command.
var animeMaskFields = [][8]string{
	{"aid", "dateflags", "year", "type", "related_aid_list", "related_aid_type", "", ""},
	{"romaji_name", "kanji_name", "english_name", "other_name", "short_name_list", "synonym_list", "", ""},
	{"episodes", "highest_episode_number", "special_ep_count", "air_date", "end_date", "url", "picname", ""},
	{"", "", "", "", "", "", "", ""},
	{"", "", "", "", "", "", "", ""},
	{"", "", "", "", "", "", "", ""},
	{"", "", "", "", "", "", "", ""},
}

// AnimeAMask is the mask of Kura's minimal ANIME command.
var AnimeAMask, animeOrder = func() (string, []string) {
	m, o, err := buildMask(animeMaskFields, "aid", "year", "type", "romaji_name", "english_name", "episodes", "highest_episode_number")
	if err != nil {
		panic(err)
	}
	return m, o
}()

// AnimeRecord is the minimal reply of ANIME.
type AnimeRecord struct {
	AID            int    `json:"aid"`
	Year           string `json:"year"`
	Type           string `json:"type"`
	Romaji         string `json:"title_romaji"`
	English        string `json:"title_english"`
	Episodes       int    `json:"episodes"`
	HighestEpisode int    `json:"highest_episode_number"`
}

func decodeAnime(order []string, line string) (*AnimeRecord, error) {
	f := splitFields(line)
	if len(f) != len(order) {
		return nil, fmt.Errorf("%w: ANIME returned %d fields, the mask selects %d", ErrProtocol, len(f), len(order))
	}
	r := &AnimeRecord{}
	for i, name := range order {
		v := f[i]
		switch name {
		case "aid":
			r.AID, _ = strconv.Atoi(v)
		case "year":
			r.Year = v
		case "type":
			r.Type = decodeField(v)
		case "romaji_name":
			r.Romaji = decodeField(v)
		case "english_name":
			r.English = decodeField(v)
		case "episodes":
			r.Episodes, _ = strconv.Atoi(v)
		case "highest_episode_number":
			r.HighestEpisode, _ = strconv.Atoi(v)
		}
	}
	if r.AID <= 0 {
		return nil, fmt.Errorf("%w: ANIME returned no anime ID", ErrProtocol)
	}
	return r, nil
}
