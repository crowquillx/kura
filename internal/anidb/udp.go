package anidb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// DefaultUDPAddr is the UDP API endpoint.
const DefaultUDPAddr = "api.anidb.net:9000"

// Defaults of the UDP channel. The UDP API definition allows one packet
// every two seconds for short bursts and one every four seconds "over an
// extended amount of time" (docs/research/anidb-identification.md, section
// 1.5). Kura does not implement the burst: every packet waits four seconds
// after the one before it.
const (
	DefaultUDPInterval    = 4 * time.Second
	DefaultUDPDailyBudget = 500
	DefaultUDPTimeout     = 20 * time.Second
	// DefaultSessionIdle is how long a session is reused without traffic
	// before Kura treats it as expired and logs in again.
	DefaultSessionIdle = 30 * time.Minute
	// KeepAliveAfter is the idle time after which KeepAlive sends a PING.
	KeepAliveAfter = 25 * time.Minute
	// maxPacket is the largest reply AniDB sends (1400 bytes), with room.
	maxPacket = 4096
)

// UDPConfig configures the UDP API client.
type UDPConfig struct {
	// Enabled is the switch of the channel; off means ErrDisabled.
	Enabled bool
	// Client and ClientVer are the client name and version registered at
	// AniDB for the UDP API. Empty means ErrNotConfigured.
	Client    string
	ClientVer int
	// User and Pass are the operator's AniDB account. Every command but
	// PING needs them. They are never logged and never part of an error.
	User string
	Pass string
	// Addr is DefaultUDPAddr unless a test replaces it.
	Addr string
	// LocalPort is the one local port every packet is sent from. 0 lets
	// the operating system choose one when the socket is first opened; the
	// socket is then kept until Close.
	LocalPort    int
	AllowPrivate bool
	Interval     time.Duration
	DailyBudget  int
	BanBackoff   time.Duration
	Timeout      time.Duration
	SessionIdle  time.Duration
	// KeepAlive makes KeepAlive send a PING when a session is held and
	// nothing was exchanged for KeepAliveAfter, to keep a NAT mapping
	// alive. Off by default: an idle session is simply allowed to expire
	// and the next command logs in again.
	KeepAlive bool
}

func (c *UDPConfig) normalize() {
	if c.Addr == "" {
		c.Addr = DefaultUDPAddr
	}
	if c.Interval <= 0 {
		c.Interval = DefaultUDPInterval
	}
	if c.DailyBudget <= 0 {
		c.DailyBudget = DefaultUDPDailyBudget
	}
	if c.BanBackoff <= 0 {
		c.BanBackoff = DefaultBanBackoff
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultUDPTimeout
	}
	if c.SessionIdle <= 0 {
		c.SessionIdle = DefaultSessionIdle
	}
}

// UDP is the UDP API client: one socket, one session, one queue. Keep one
// per process.
type UDP struct {
	cfg     UDPConfig
	lim     *Limiter
	clock   Clock
	metrics *Metrics

	mu      sync.Mutex // one exchange at a time
	conn    *net.UDPConn
	raddr   *net.UDPAddr
	session string
	// lastUsed is the last time the session was used or obtained: a
	// command that carries no session (PING) does not keep one alive.
	// lastPacket is the last reply of any kind.
	lastUsed   time.Time
	lastPacket time.Time
	seq        uint64
}

// NewUDP builds the UDP API client. No socket is opened until the first
// command.
func NewUDP(cfg UDPConfig, d Deps) *UDP {
	cfg.normalize()
	d.normalize()
	return &UDP{cfg: cfg, clock: d.Clock, metrics: d.Metrics,
		lim: &Limiter{Channel: "udp", MinInterval: cfg.Interval, DailyBudget: cfg.DailyBudget, Clock: d.Clock, Store: d.State, Metrics: d.Metrics}}
}

// Limiter exposes the channel's limiter.
func (u *UDP) Limiter() *Limiter { return u.lim }

func (u *UDP) ready(needAccount bool) error {
	switch {
	case !u.cfg.Enabled:
		return ErrDisabled
	case strings.TrimSpace(u.cfg.Client) == "" || u.cfg.ClientVer <= 0:
		return ErrNotConfigured
	case needAccount && (u.cfg.User == "" || u.cfg.Pass == ""):
		return ErrNotConfigured
	}
	return nil
}

// open resolves the server and binds the local port, once. Caller holds mu.
func (u *UDP) open(ctx context.Context) error {
	if u.conn != nil {
		return nil
	}
	host, port, err := net.SplitHostPort(u.cfg.Addr)
	if err != nil {
		return errors.New("anidb: the UDP address is not host:port")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 || p > 65535 {
		return errors.New("anidb: the UDP address has no usable port")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return errors.New("anidb: the UDP host name does not resolve")
	}
	var ip net.IP
	for _, cand := range ips {
		// The same outbound rule as every HTTP client: the address
		// actually used must pass the guard.
		if netguard.AddressAllowed(cand.IP, u.cfg.AllowPrivate) {
			ip = cand.IP
			break
		}
	}
	if ip == nil {
		return fmt.Errorf("anidb: %w", netguard.ErrBlockedAddress)
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: u.cfg.LocalPort})
	if err != nil {
		return fmt.Errorf("anidb: cannot bind local UDP port %d", u.cfg.LocalPort)
	}
	u.conn, u.raddr = conn, &net.UDPAddr{IP: ip, Port: p}
	return nil
}

// LocalPort returns the bound local port, or 0 before the first command.
func (u *UDP) LocalPort() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.conn == nil {
		return 0
	}
	return u.conn.LocalAddr().(*net.UDPAddr).Port
}

// LoggedIn reports whether a session is held.
func (u *UDP) LoggedIn() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.session != ""
}

// send performs one exchange: wait for the limiter, send one packet, wait
// for the reply that carries the packet's tag. Nothing is retried here.
// The returned error never contains the command, which can hold the
// password or the session key. Caller holds mu.
func (u *UDP) send(ctx context.Context, cmd string, params []param) (Reply, error) {
	if err := u.lim.Acquire(ctx); err != nil {
		return Reply{}, err
	}
	if err := u.open(ctx); err != nil {
		u.metrics.request("udp", "error")
		return Reply{}, err
	}
	u.seq++
	tag := "k" + strconv.FormatUint(u.seq, 36)
	pkt := buildCommand(cmd, append(append([]param(nil), params...), param{"tag", tag}))
	if len(pkt) > 1400 {
		return Reply{}, fmt.Errorf("anidb: the %s command is too long for one packet", cmd)
	}
	deadline := time.Now().Add(u.cfg.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = u.conn.SetDeadline(deadline)
	if _, err := u.conn.WriteToUDP([]byte(pkt), u.raddr); err != nil {
		u.metrics.request("udp", "error")
		return Reply{}, fmt.Errorf("anidb: sending %s failed", cmd)
	}
	buf := make([]byte, maxPacket)
	for {
		n, from, err := u.conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return Reply{}, ctx.Err()
			}
			// Silence: packets over the rate limit are "dropped without
			// feedback", so silence is treated as a reason to stop.
			u.metrics.request("udp", "timeout")
			u.session = ""
			u.lim.Fail(ctx, BackoffTimeout, "no reply to "+cmd, 10*time.Minute, 24*time.Hour)
			return Reply{}, ErrTimeout
		}
		if !from.IP.Equal(u.raddr.IP) || from.Port != u.raddr.Port {
			continue // not the server
		}
		r, err := parseReply(buf[:n])
		if err != nil {
			continue
		}
		// A reply to an earlier command that timed out carries another
		// tag and is dropped. A server-wide notice may carry no tag.
		untagged := r.Tag == "" && (r.Code == 555 || r.Code == 598 || r.Code >= 600)
		if r.Tag != tag && !untagged {
			continue
		}
		return u.classify(ctx, cmd, r)
	}
}

// classify applies the codes that mean the same for every command.
func (u *UDP) classify(ctx context.Context, cmd string, r Reply) (Reply, error) {
	switch {
	case r.Code == 555 || r.Code == 504:
		// 555 BANNED, 504 CLIENT BANNED: stop everything, for a long time,
		// and never retry.
		u.metrics.request("udp", "banned")
		u.session = ""
		return r, u.lim.Backoff(ctx, BackoffBanned, fmt.Sprintf("%d %s", r.Code, r.Text), u.cfg.BanBackoff)
	case r.Code >= 600 && r.Code <= 699:
		// 600 INTERNAL SERVER ERROR, 601 OUT OF SERVICE, 602 SERVER BUSY.
		u.metrics.request("udp", "server_error")
		u.lim.Fail(ctx, BackoffServer, fmt.Sprintf("%d %s", r.Code, r.Text), 5*time.Minute, 6*time.Hour)
		return r, &ServerError{Code: r.Code, Text: clip(r.Text, 80)}
	case r.Code == 598:
		u.metrics.request("udp", "error")
		return r, fmt.Errorf("%w: %s", ErrUnknownCommand, cmd)
	case r.Code == 505:
		u.metrics.request("udp", "error")
		return r, fmt.Errorf("%w: %s", ErrIllegalInput, cmd)
	case r.Code == 502:
		u.metrics.request("udp", "refused")
		u.session = ""
		u.lim.Backoff(ctx, BackoffAuth, "502 ACCESS DENIED", time.Hour)
		return r, ErrAccessDenied
	case r.Code == 503:
		u.metrics.request("udp", "refused")
		u.session = ""
		u.lim.Backoff(ctx, BackoffClient, "503 CLIENT VERSION OUTDATED", 6*time.Hour)
		return r, ErrClientOutdated
	}
	u.metrics.request("udp", "ok")
	u.lim.Success(ctx)
	u.lastPacket = u.clock.Now()
	return r, nil
}

// auth logs in. Caller holds mu.
func (u *UDP) auth(ctx context.Context) error {
	r, err := u.send(ctx, "AUTH", []param{
		// AniDB user names are lower case.
		{"user", strings.ToLower(u.cfg.User)}, {"pass", u.cfg.Pass}, {"protover", "3"},
		{"client", u.cfg.Client}, {"clientver", strconv.Itoa(u.cfg.ClientVer)}, {"enc", "UTF8"},
	})
	if err != nil {
		return err
	}
	switch r.Code {
	case 200, 201:
		// "200 {session key} LOGIN ACCEPTED"; 201 adds "- NEW VERSION
		// AVAILABLE".
		key, _, _ := strings.Cut(r.Text, " ")
		if key == "" {
			return fmt.Errorf("%w: AUTH accepted without a session key", ErrProtocol)
		}
		u.session, u.lastUsed = key, u.clock.Now()
		return nil
	case 500:
		// A wrong password must not be sent again and again.
		u.lim.Backoff(ctx, BackoffAuth, "500 LOGIN FAILED", time.Hour)
		return ErrLoginFailed
	}
	return fmt.Errorf("%w: AUTH answered %d", ErrProtocol, r.Code)
}

// command sends a command that needs a session, logging in first when
// there is none. A session the server no longer knows (501 LOGIN FIRST,
// 506 INVALID SESSION) is dropped and the command sent once more after a
// new login; a second refusal is an error.
func (u *UDP) command(ctx context.Context, cmd string, params []param) (Reply, error) {
	if err := u.ready(true); err != nil {
		return Reply{}, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.session != "" && u.clock.Now().Sub(u.lastUsed) > u.cfg.SessionIdle {
		u.session = "" // expired at the server by now
	}
	for attempt := 0; ; attempt++ {
		if u.session == "" {
			if err := u.auth(ctx); err != nil {
				return Reply{}, err
			}
		}
		r, err := u.send(ctx, cmd, append(append([]param(nil), params...), param{"s", u.session}))
		if err != nil {
			return r, err
		}
		if r.Code == 501 || r.Code == 506 {
			u.session = ""
			if attempt == 0 {
				continue
			}
			return r, ErrInvalidSession
		}
		u.lastUsed = u.clock.Now()
		return r, nil
	}
}

// Ping sends PING and expects 300 PONG. It needs no account.
func (u *UDP) Ping(ctx context.Context) error {
	if err := u.ready(false); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	r, err := u.send(ctx, "PING", nil)
	if err != nil {
		return err
	}
	if r.Code != 300 {
		return fmt.Errorf("%w: PING answered %d", ErrProtocol, r.Code)
	}
	return nil
}

// Auth logs in now unless a session is already held.
func (u *UDP) Auth(ctx context.Context) error {
	if err := u.ready(true); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.session != "" && u.clock.Now().Sub(u.lastUsed) <= u.cfg.SessionIdle {
		return nil
	}
	u.session = ""
	return u.auth(ctx)
}

// Logout ends the session, if there is one.
func (u *UDP) Logout(ctx context.Context) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.session == "" {
		return nil
	}
	s := u.session
	u.session = ""
	r, err := u.send(ctx, "LOGOUT", []param{{"s", s}})
	if err != nil {
		return err
	}
	if r.Code != 203 && r.Code != 403 {
		return fmt.Errorf("%w: LOGOUT answered %d", ErrProtocol, r.Code)
	}
	return nil
}

// KeepAlive sends a PING when keep-alive is on, a session is held and
// nothing was exchanged for KeepAliveAfter. It keeps a NAT mapping for the
// local port alive; it does not extend the session, which Kura drops after
// SessionIdle without a session command whatever was pinged. It reports
// whether a packet was sent.
func (u *UDP) KeepAlive(ctx context.Context) (bool, error) {
	if !u.cfg.KeepAlive || u.ready(true) != nil {
		return false, nil
	}
	u.mu.Lock()
	now := u.clock.Now()
	quiet, idle := now.Sub(u.lastPacket), now.Sub(u.lastUsed)
	held := u.session != ""
	u.mu.Unlock()
	if !held || quiet < KeepAliveAfter || idle > u.cfg.SessionIdle {
		return false, nil
	}
	return true, u.Ping(ctx)
}

// Close logs out when a session is held and closes the socket.
func (u *UDP) Close(ctx context.Context) error {
	err := u.Logout(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.conn != nil {
		_ = u.conn.Close()
		u.conn = nil
	}
	return err
}

func oneLine(cmd string, r Reply) (string, error) {
	if len(r.Lines) == 0 {
		return "", fmt.Errorf("%w: %s reply has no data", ErrProtocol, cmd)
	}
	return r.Lines[0], nil
}

// MultipleFilesError is 322 MULTIPLE FILES FOUND.
type MultipleFilesError struct{ FIDs []int }

func (e *MultipleFilesError) Error() string {
	return fmt.Sprintf("anidb: %d files match", len(e.FIDs))
}

// File looks up the file record for an exact size and an ED2K hash
// (FILE size=...&ed2k=...). ErrNotFound means AniDB has no such file.
func (u *UDP) File(ctx context.Context, size int64, ed2k string) (*FileRecord, error) {
	ed2k = strings.ToLower(strings.TrimSpace(ed2k))
	if size <= 0 || len(ed2k) != 32 || strings.Trim(ed2k, "0123456789abcdef") != "" {
		return nil, errors.New("anidb: FILE needs a positive size and a 32-digit ED2K hash")
	}
	r, err := u.command(ctx, "FILE", []param{{"size", strconv.FormatInt(size, 10)}, {"ed2k", ed2k}, {"fmask", FileFMask}, {"amask", FileAMask}})
	if err != nil {
		return nil, err
	}
	switch r.Code {
	case 220:
		line, err := oneLine("FILE", r)
		if err != nil {
			return nil, err
		}
		return decodeFile(fileOrder, line)
	case 320:
		return nil, ErrNotFound
	case 322:
		e := &MultipleFilesError{}
		if len(r.Lines) > 0 {
			for _, f := range splitFields(r.Lines[0]) {
				if id, err := strconv.Atoi(f); err == nil {
					e.FIDs = append(e.FIDs, id)
				}
			}
		}
		return nil, e
	}
	return nil, fmt.Errorf("%w: FILE answered %d", ErrProtocol, r.Code)
}

// Episode looks up an episode by its ID (EPISODE eid=...).
func (u *UDP) Episode(ctx context.Context, eid int) (*EpisodeRecord, error) {
	if eid <= 0 {
		return nil, errors.New("anidb: EPISODE needs a positive episode ID")
	}
	return u.episode(ctx, []param{{"eid", strconv.Itoa(eid)}})
}

// EpisodeByNumber looks up an episode by anime and number, "7" or "S2"
// (EPISODE aid=...&epno=...).
func (u *UDP) EpisodeByNumber(ctx context.Context, aid int, epno string) (*EpisodeRecord, error) {
	if _, _, err := ParseEpNo(epno, ""); err != nil || aid <= 0 {
		return nil, errors.New("anidb: EPISODE needs a positive anime ID and an episode number")
	}
	return u.episode(ctx, []param{{"aid", strconv.Itoa(aid)}, {"epno", epno}})
}

func (u *UDP) episode(ctx context.Context, params []param) (*EpisodeRecord, error) {
	r, err := u.command(ctx, "EPISODE", params)
	if err != nil {
		return nil, err
	}
	switch r.Code {
	case 240:
		line, err := oneLine("EPISODE", r)
		if err != nil {
			return nil, err
		}
		return decodeEpisode(line)
	case 340:
		return nil, ErrNotFound
	}
	return nil, fmt.Errorf("%w: EPISODE answered %d", ErrProtocol, r.Code)
}

// AnimeMinimal looks up a few fields of an anime (ANIME aid=...&amask=...).
// The mask is unverified; see animeMaskFields.
func (u *UDP) AnimeMinimal(ctx context.Context, aid int) (*AnimeRecord, error) {
	if aid <= 0 {
		return nil, errors.New("anidb: ANIME needs a positive anime ID")
	}
	r, err := u.command(ctx, "ANIME", []param{{"aid", strconv.Itoa(aid)}, {"amask", AnimeAMask}})
	if err != nil {
		return nil, err
	}
	switch r.Code {
	case 230:
		line, err := oneLine("ANIME", r)
		if err != nil {
			return nil, err
		}
		return decodeAnime(animeOrder, line)
	case 330:
		return nil, ErrNotFound
	}
	return nil, fmt.Errorf("%w: ANIME answered %d", ErrProtocol, r.Code)
}
