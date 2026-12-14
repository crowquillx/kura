package testfakes

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FakeClock is a clock tests move by hand. Sleep advances it and returns
// at once, so a rate limit can be observed without waiting for it.
type FakeClock struct {
	mu     sync.Mutex
	t      time.Time
	Sleeps []time.Duration
}

// NewFakeClock starts a clock at a fixed instant.
func NewFakeClock() *FakeClock {
	return &FakeClock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
}

func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *FakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if d > 0 {
		c.t = c.t.Add(d)
		c.Sleeps = append(c.Sleeps, d)
	}
	c.mu.Unlock()
	return nil
}

// Advance moves the clock forward.
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// Slept returns the total time passed in Sleep.
func (c *FakeClock) Slept() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	var total time.Duration
	for _, d := range c.Sleeps {
		total += d
	}
	return total
}

// The FILE masks as docs/research/anidb-identification.md, section 1.2,
// tabulates them, most significant bit first. The table is written out
// here a second time on purpose: the fake must not share the client's
// copy, or a mistake in it would cancel out.
var anidbFileMask = [][8]string{
	{"", "aid", "eid", "gid", "mylist_id", "other_episodes", "deprecated", "state"},
	{"size", "ed2k", "md5", "sha1", "crc32", "", "video_colour_depth", ""},
	{"quality", "source", "audio_codec", "audio_bitrate", "video_codec", "video_bitrate", "video_resolution", "file_type"},
	{"dub_language", "sub_language", "length", "description", "aired_date", "", "", "anidb_file_name"},
	{"mylist_state", "mylist_filestate", "mylist_viewed", "mylist_viewdate", "mylist_storage", "mylist_source", "mylist_other", ""},
}

var anidbFileAnimeMask = [][8]string{
	{"anime_total_episodes", "highest_episode_number", "year", "type", "related_aid_list", "related_aid_type", "category_list", ""},
	{"romaji_name", "kanji_name", "english_name", "other_name", "short_name_list", "synonym_list", "", ""},
	{"epno", "ep_name", "ep_romaji_name", "ep_kanji_name", "episode_rating", "episode_vote_count", "", ""},
	{"group_name", "group_short_name", "", "", "", "", "", "date_aid_record_updated"},
}

// AniDBFile is one file record of the UDP fake. Fields holds the values by
// the names of the mask tables ("aid", "eid", "state", "epno", ...); a
// field that is asked for and not set is returned empty.
type AniDBFile struct {
	FID    int
	Size   int64
	ED2K   string
	Fields map[string]string
}

// AniDBEpisode is one episode of the UDP fake.
type AniDBEpisode struct {
	EID, AID int
	EpNo     string
	Type     int
	Title    string
}

// AniDBPacket is one command the UDP fake received.
type AniDBPacket struct {
	At time.Time
	// From is the source port of the packet.
	From    int
	Command string
	Params  map[string]string
}

// AniDBUDP is a fake of the AniDB UDP API on a loopback socket, written
// from docs/research/anidb-identification.md, sections 1.1 to 1.5, and, for
// what that document does not hold (return codes of AUTH, LOGOUT and PING,
// the tag parameter, the escaping), from the UDP API definition as the
// README of internal/anidb describes it. It is not a recording.
type AniDBUDP struct {
	conn *net.UDPConn
	done chan struct{}

	// Now stamps received packets; tests set it to a FakeClock's Now.
	Now func() time.Time
	// User, Pass, Client and ClientVer are what AUTH must carry.
	User, Pass, Client string
	ClientVer          int

	mu       sync.Mutex
	files    map[string]AniDBFile
	episodes map[int]AniDBEpisode
	sessions map[string]bool
	seq      int
	packets  []AniDBPacket
	script   []string // forced first lines for the next packets; "" = silence
	stale    string
}

// NewAniDBUDP starts the fake.
func NewAniDBUDP() *AniDBUDP {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		panic(err)
	}
	s := &AniDBUDP{conn: conn, done: make(chan struct{}), Now: time.Now, User: "kurauser", Pass: "kura&pass", Client: "kuratest", ClientVer: 1,
		files: map[string]AniDBFile{}, episodes: map[int]AniDBEpisode{}, sessions: map[string]bool{}}
	go s.loop()
	return s
}

// Addr is the fake's host:port.
func (s *AniDBUDP) Addr() string { return s.conn.LocalAddr().String() }

// Close stops the fake.
func (s *AniDBUDP) Close() {
	_ = s.conn.Close()
	<-s.done
}

// AddFile adds a file record.
func (s *AniDBUDP) AddFile(f AniDBFile) {
	s.mu.Lock()
	s.files[fmt.Sprintf("%d|%s", f.Size, strings.ToLower(f.ED2K))] = f
	s.mu.Unlock()
}

// RemoveFile removes a file record.
func (s *AniDBUDP) RemoveFile(size int64, ed2k string) {
	s.mu.Lock()
	delete(s.files, fmt.Sprintf("%d|%s", size, strings.ToLower(ed2k)))
	s.mu.Unlock()
}

// AddEpisode adds an episode for EPISODE lookups.
func (s *AniDBUDP) AddEpisode(e AniDBEpisode) {
	s.mu.Lock()
	s.episodes[e.EID] = e
	s.mu.Unlock()
}

// Script forces the first line of the reply to each of the next packets,
// in order: "555 BANNED - test", "601 ANIDB OUT OF SERVICE - TRY AGAIN
// LATER". An empty string means no reply at all.
func (s *AniDBUDP) Script(lines ...string) {
	s.mu.Lock()
	s.script = append(s.script, lines...)
	s.mu.Unlock()
}

// ExpireSessions makes the fake forget every session.
func (s *AniDBUDP) ExpireSessions() {
	s.mu.Lock()
	s.sessions = map[string]bool{}
	s.mu.Unlock()
}

// Packets returns the commands received so far.
func (s *AniDBUDP) Packets() []AniDBPacket {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AniDBPacket(nil), s.packets...)
}

// Commands returns the command names received so far.
func (s *AniDBUDP) Commands() []string {
	var out []string
	for _, p := range s.Packets() {
		out = append(out, p.Command)
	}
	return out
}

func (s *AniDBUDP) loop() {
	defer close(s.done)
	buf := make([]byte, 4096)
	for {
		n, from, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		reply := s.handle(string(buf[:n]), from.Port)
		s.mu.Lock()
		stale := s.stale
		s.stale = ""
		s.mu.Unlock()
		if stale != "" {
			_, _ = s.conn.WriteToUDP([]byte(stale), from)
		}
		if reply != "" {
			_, _ = s.conn.WriteToUDP([]byte(reply), from)
		}
	}
}

// unescape reverses the request escaping: "&amp;" and "<br />".
func anidbUnescape(v string) string {
	return strings.ReplaceAll(strings.ReplaceAll(v, "<br />", "\n"), "&amp;", "&")
}

// anidbParams splits "k=v&k=v". A literal "&" inside a value arrives as
// "&amp;", so the split must not cut there.
func anidbParams(s string) map[string]string {
	out := map[string]string{}
	const hold = "\x00"
	s = strings.ReplaceAll(s, "&amp;", hold)
	for _, kv := range strings.Split(s, "&") {
		k, v, _ := strings.Cut(kv, "=")
		if k != "" {
			out[k] = anidbUnescape(strings.ReplaceAll(v, hold, "&amp;"))
		}
	}
	return out
}

func anidbMaskOrder(table [][8]string, mask string) ([]string, bool) {
	raw, err := hex.DecodeString(mask)
	if err != nil || len(raw) != len(table) {
		return nil, false
	}
	var out []string
	for i, row := range table {
		for bit, name := range row {
			if raw[i]&(1<<(7-bit)) == 0 {
				continue
			}
			if name == "" {
				return nil, false // an unused bit is "illegal input"
			}
			out = append(out, name)
		}
	}
	return out, true
}

// StaleFirst makes the fake send one extra packet before its next reply,
// as a late answer to an earlier command would arrive.
func (s *AniDBUDP) StaleFirst(pkt string) {
	s.mu.Lock()
	s.stale = pkt
	s.mu.Unlock()
}

func (s *AniDBUDP) handle(pkt string, from int) string {
	cmd, rest, _ := strings.Cut(strings.TrimRight(pkt, "\n"), " ")
	p := anidbParams(rest)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.packets = append(s.packets, AniDBPacket{At: s.Now(), From: from, Command: cmd, Params: p})
	tag := ""
	if t := p["tag"]; t != "" {
		tag = t + " "
	}
	if len(s.script) > 0 {
		line := s.script[0]
		s.script = s.script[1:]
		if line == "" {
			return ""
		}
		return tag + line + "\n"
	}
	session := func() bool { return p["s"] != "" && s.sessions[p["s"]] }
	switch cmd {
	case "PING":
		return tag + "300 PONG\n"
	case "AUTH":
		switch {
		case p["protover"] != "3" || p["enc"] != "UTF8" || p["user"] == "" || p["pass"] == "" || p["client"] == "" || p["clientver"] == "":
			return tag + "505 ILLEGAL INPUT OR ACCESS DENIED\n"
		case p["client"] != s.Client:
			return tag + "504 CLIENT BANNED - unknown client\n"
		case p["clientver"] != strconv.Itoa(s.ClientVer):
			return tag + "503 CLIENT VERSION OUTDATED\n"
		case p["user"] != s.User || p["pass"] != s.Pass:
			return tag + "500 LOGIN FAILED\n"
		}
		s.seq++
		key := fmt.Sprintf("sess%d", s.seq)
		s.sessions[key] = true
		return tag + "200 " + key + " LOGIN ACCEPTED\n"
	case "LOGOUT":
		if !session() {
			return tag + "403 NOT LOGGED IN\n"
		}
		delete(s.sessions, p["s"])
		return tag + "203 LOGGED OUT\n"
	case "FILE", "EPISODE", "ANIME":
		if p["s"] == "" {
			return tag + "501 LOGIN FIRST\n"
		}
		if !session() {
			return tag + "506 INVALID SESSION\n"
		}
	default:
		return tag + "598 UNKNOWN COMMAND\n"
	}
	switch cmd {
	case "FILE":
		fo, ok1 := anidbMaskOrder(anidbFileMask, p["fmask"])
		ao, ok2 := anidbMaskOrder(anidbFileAnimeMask, p["amask"])
		if !ok1 || !ok2 || p["size"] == "" || len(p["ed2k"]) != 32 {
			return tag + "505 ILLEGAL INPUT OR ACCESS DENIED\n"
		}
		f, ok := s.files[p["size"]+"|"+strings.ToLower(p["ed2k"])]
		if !ok {
			return tag + "320 NO SUCH FILE\n"
		}
		fields := []string{strconv.Itoa(f.FID)}
		for _, name := range append(fo, ao...) {
			v := f.Fields[name]
			switch name {
			case "size":
				v = strconv.FormatInt(f.Size, 10)
			case "ed2k":
				v = strings.ToLower(f.ED2K)
			}
			// What the server does to a data field: "|" would end the
			// field, "'" would split a list, a newline would end the line.
			if name != "other_episodes" && name != "dub_language" && name != "sub_language" {
				v = strings.NewReplacer("|", "/", "'", "`", "\n", "<br />").Replace(v)
			}
			fields = append(fields, v)
		}
		return tag + "220 FILE\n" + strings.Join(fields, "|") + "\n"
	case "EPISODE":
		eid, _ := strconv.Atoi(p["eid"])
		e, ok := s.episodes[eid]
		if !ok {
			return tag + "340 NO SUCH EPISODE\n"
		}
		title := strings.NewReplacer("|", "/", "'", "`", "\n", "<br />").Replace(e.Title)
		return tag + fmt.Sprintf("240 EPISODE\n%d|%d|24|750|12|%s|%s|%s||1796000000|%d\n", e.EID, e.AID, e.EpNo, title, title, e.Type)
	}
	return tag + "330 NO SUCH ANIME\n"
}

// AniDBXMLEpisode is one episode of a synthetic HTTP API document.
type AniDBXMLEpisode struct {
	EID     int
	Type    int    // 1 regular, 2 special, 3 credit, 4 trailer, 5 parody, 6 other
	EpNo    string // "1", "S1", "C1"
	Length  int
	AirDate string
	Titles  map[string]string // language -> title
	Summary string
}

// AniDBXMLAnime describes a synthetic anime for AniDBAnimeXML.
type AniDBXMLAnime struct {
	AID          int
	Type         string
	EpisodeCount int
	StartDate    string
	EndDate      string
	// Titles are {lang, type, value}.
	Titles      [][3]string
	Description string
	Picture     string
	// Related are {aid, type, title}.
	Related  [][3]string
	Tags     map[string]int // name -> weight
	Episodes []AniDBXMLEpisode
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// AniDBAnimeXML renders a document shaped like the reply of
// request=anime (docs/research/anidb-identification.md, section 1.6, for
// the episode list; the other elements as the README of internal/anidb
// lists them). The content is invented.
func AniDBAnimeXML(a AniDBXMLAnime) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<anime id=\"%d\" restricted=\"false\">\n", a.AID)
	fmt.Fprintf(&b, "  <type>%s</type>\n  <episodecount>%d</episodecount>\n", xmlText(a.Type), a.EpisodeCount)
	if a.StartDate != "" {
		fmt.Fprintf(&b, "  <startdate>%s</startdate>\n", a.StartDate)
	}
	if a.EndDate != "" {
		fmt.Fprintf(&b, "  <enddate>%s</enddate>\n", a.EndDate)
	}
	b.WriteString("  <titles>\n")
	for _, t := range a.Titles {
		fmt.Fprintf(&b, "    <title xml:lang=\"%s\" type=\"%s\">%s</title>\n", t[0], t[1], xmlText(t[2]))
	}
	b.WriteString("  </titles>\n")
	if len(a.Related) > 0 {
		b.WriteString("  <relatedanime>\n")
		for _, r := range a.Related {
			fmt.Fprintf(&b, "    <anime id=\"%s\" type=\"%s\">%s</anime>\n", r[0], r[1], xmlText(r[2]))
		}
		b.WriteString("  </relatedanime>\n")
	}
	fmt.Fprintf(&b, "  <description>%s</description>\n", xmlText(a.Description))
	b.WriteString("  <ratings>\n    <permanent count=\"120\">7.51</permanent>\n    <temporary count=\"130\">7.63</temporary>\n  </ratings>\n")
	if a.Picture != "" {
		fmt.Fprintf(&b, "  <picture>%s</picture>\n", xmlText(a.Picture))
	}
	if len(a.Tags) > 0 {
		names := make([]string, 0, len(a.Tags))
		for n := range a.Tags {
			names = append(names, n)
		}
		sort.Strings(names)
		b.WriteString("  <tags>\n")
		for i, n := range names {
			fmt.Fprintf(&b, "    <tag id=\"%d\" weight=\"%d\"><name>%s</name><description>invented</description></tag>\n", i+1, a.Tags[n], xmlText(n))
		}
		b.WriteString("  </tags>\n")
	}
	b.WriteString("  <episodes>\n")
	for _, e := range a.Episodes {
		fmt.Fprintf(&b, "    <episode id=\"%d\" update=\"2026-11-01\">\n      <epno type=\"%d\">%s</epno>\n      <length>%d</length>\n", e.EID, e.Type, e.EpNo, e.Length)
		if e.AirDate != "" {
			fmt.Fprintf(&b, "      <airdate>%s</airdate>\n", e.AirDate)
		}
		langs := make([]string, 0, len(e.Titles))
		for l := range e.Titles {
			langs = append(langs, l)
		}
		sort.Strings(langs)
		for _, l := range langs {
			fmt.Fprintf(&b, "      <title xml:lang=\"%s\">%s</title>\n", l, xmlText(e.Titles[l]))
		}
		if e.Summary != "" {
			fmt.Fprintf(&b, "      <summary>%s</summary>\n", xmlText(e.Summary))
		}
		b.WriteString("    </episode>\n")
	}
	b.WriteString("  </episodes>\n</anime>\n")
	return []byte(b.String())
}

// AniDBHTTP is a fake of the AniDB HTTP API and, under /images/, of its
// image host.
type AniDBHTTP struct {
	Server *httptest.Server
	// Client and ClientVer are what a request must carry.
	Client    string
	ClientVer int
	// Now stamps received requests.
	Now func() time.Time

	mu       sync.Mutex
	docs     map[int][]byte
	images   map[string][]byte
	banned   bool
	status   int
	Requests []string    // raw queries of API requests
	Times    []time.Time // when each API request arrived
	Images   []string    // image paths requested
}

// NewAniDBHTTP starts the fake.
func NewAniDBHTTP() *AniDBHTTP {
	s := &AniDBHTTP{Client: "kurahttp", ClientVer: 1, Now: time.Now, docs: map[int][]byte{}, images: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Close stops the fake.
func (s *AniDBHTTP) Close() { s.Server.Close() }

// URL is the endpoint of the API.
func (s *AniDBHTTP) URL() string { return s.Server.URL + "/httpapi" }

// ImageURL is the base of the image host.
func (s *AniDBHTTP) ImageURL() string { return s.Server.URL + "/images/main" }

// Set stores the document of an anime.
func (s *AniDBHTTP) Set(a AniDBXMLAnime) {
	s.mu.Lock()
	s.docs[a.AID] = AniDBAnimeXML(a)
	s.mu.Unlock()
}

// SetImage stores an image.
func (s *AniDBHTTP) SetImage(name string, data []byte) {
	s.mu.Lock()
	s.images[name] = data
	s.mu.Unlock()
}

// Ban makes every API request answer with the ban notice.
func (s *AniDBHTTP) Ban(on bool) {
	s.mu.Lock()
	s.banned = on
	s.mu.Unlock()
}

// FailWith makes every API request answer with an HTTP status; 0 undoes it.
func (s *AniDBHTTP) FailWith(status int) {
	s.mu.Lock()
	s.status = status
	s.mu.Unlock()
}

// Count returns the number of API requests received.
func (s *AniDBHTTP) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.Requests)
}

func (s *AniDBHTTP) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name, ok := strings.CutPrefix(r.URL.Path, "/images/main/"); ok {
		s.Images = append(s.Images, name)
		data, ok := s.images[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", http.DetectContentType(data))
		_, _ = w.Write(data)
		return
	}
	if r.URL.Path != "/httpapi" {
		http.NotFound(w, r)
		return
	}
	s.Requests = append(s.Requests, r.URL.RawQuery)
	s.Times = append(s.Times, s.Now())
	q := r.URL.Query()
	reply := func(doc []byte) {
		// The API answers with gzip whatever the client asked for.
		w.Header().Set("Content-Type", "text/xml; charset=UTF-8")
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(doc)
		_ = zw.Close()
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
		}
		_, _ = w.Write(buf.Bytes())
	}
	switch {
	case s.status != 0:
		w.WriteHeader(s.status)
	case s.banned:
		reply([]byte(`<error code="500">banned</error>`))
	case q.Get("client") != s.Client || q.Get("clientver") != strconv.Itoa(s.ClientVer) || q.Get("protover") != "1":
		reply([]byte(`<error>client version missing or invalid</error>`))
	case q.Get("request") != "anime":
		reply([]byte(`<error>unknown request</error>`))
	default:
		aid, _ := strconv.Atoi(q.Get("aid"))
		doc, ok := s.docs[aid]
		if !ok {
			reply([]byte(`<error>Anime not found</error>`))
			return
		}
		reply(doc)
	}
}
