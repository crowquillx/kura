package anidb

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/testfakes"
)

const testED2K = "0123456789ABCDEF0123456789ABCDEF"

type udpRig struct {
	fake  *testfakes.AniDBUDP
	clock *testfakes.FakeClock
	state *MemState
	m     *Metrics
}

func newUDPRig(t *testing.T) *udpRig {
	t.Helper()
	r := &udpRig{fake: testfakes.NewAniDBUDP(), clock: testfakes.NewFakeClock(), state: &MemState{}, m: &Metrics{}}
	r.fake.Now = r.clock.Now
	t.Cleanup(r.fake.Close)
	r.fake.AddFile(testfakes.AniDBFile{FID: 9900001, Size: 919569782, ED2K: testED2K, Fields: map[string]string{
		"aid": "800001", "eid": "8100005", "gid": "7001", "state": "5", "deprecated": "0", "crc32": "93b33ebd", "quality": "high", "source": "www",
		"dub_language": "japanese", "sub_language": "english'german", "length": "1440", "epno": "05", "group_short_name": "Kura's|Subs",
		"other_episodes": "8100006,100"}})
	r.fake.AddEpisode(testfakes.AniDBEpisode{EID: 8100005, AID: 800001, EpNo: "5", Type: 1, Title: "Kura's Day"})
	return r
}

func (r *udpRig) client(t *testing.T, mod func(*UDPConfig)) *UDP {
	t.Helper()
	cfg := UDPConfig{Enabled: true, Client: r.fake.Client, ClientVer: r.fake.ClientVer, User: "KuraUser", Pass: r.fake.Pass,
		Addr: r.fake.Addr(), AllowPrivate: true, Timeout: 250 * time.Millisecond}
	if mod != nil {
		mod(&cfg)
	}
	u := NewUDP(cfg, Deps{State: r.state, Clock: r.clock, Metrics: r.m})
	t.Cleanup(func() {
		u.mu.Lock()
		if u.conn != nil {
			_ = u.conn.Close()
		}
		u.mu.Unlock()
	})
	return u
}

func (r *udpRig) commands() string { return strings.Join(r.fake.Commands(), " ") }

func TestUDPDisabledUntilConfigured(t *testing.T) {
	r := newUDPRig(t)
	for name, c := range map[string]struct {
		mod  func(*UDPConfig)
		want error
	}{
		"no client name":    {func(c *UDPConfig) { c.Client = "" }, ErrNotConfigured},
		"no client version": {func(c *UDPConfig) { c.ClientVer = 0 }, ErrNotConfigured},
		"no account":        {func(c *UDPConfig) { c.User, c.Pass = "", "" }, ErrNotConfigured},
		"switched off":      {func(c *UDPConfig) { c.Enabled = false }, ErrDisabled},
	} {
		u := r.client(t, c.mod)
		if _, err := u.File(ctx, 919569782, testED2K); !errors.Is(err, c.want) {
			t.Errorf("%s: FILE err = %v, want %v", name, err, c.want)
		}
		if _, err := u.Episode(ctx, 1); !errors.Is(err, c.want) {
			t.Errorf("%s: EPISODE err = %v, want %v", name, err, c.want)
		}
		if err := u.Auth(ctx); !errors.Is(err, c.want) {
			t.Errorf("%s: AUTH err = %v, want %v", name, err, c.want)
		}
		if name != "no account" {
			if err := u.Ping(ctx); !errors.Is(err, c.want) {
				t.Errorf("%s: PING err = %v, want %v", name, err, c.want)
			}
		}
	}
	if n := len(r.fake.Packets()); n != 0 {
		t.Errorf("%d packets were sent by an unconfigured client", n)
	}
}

func TestUDPFileLookup(t *testing.T) {
	r := newUDPRig(t)
	u := r.client(t, nil)
	if err := u.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	rec, err := u.File(ctx, 919569782, strings.ToLower(testED2K))
	if err != nil {
		t.Fatal(err)
	}
	want := FileRecord{FID: 9900001, AID: 800001, EID: 8100005, GID: 7001, State: 5, CRCOK: true, Version: 2, Size: 919569782, ED2K: testED2K,
		CRC32: "93B33EBD", Quality: "high", Source: "www", AudioLangs: []string{"japanese"}, SubLangs: []string{"english", "german"},
		LengthSeconds: 1440, OtherEpisodes: []OtherEpisode{{8100006, 100}}, EpNo: "05",
		// "'" came back as "`" and is restored; "|" came back as "/" and
		// cannot be.
		GroupShort: "Kura's/Subs"}
	if !reflect.DeepEqual(*rec, want) {
		t.Errorf("got  %+v\nwant %+v", *rec, want)
	}
	if _, err := u.File(ctx, 1, testED2K); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown file: %v", err)
	}
	ep, err := u.Episode(ctx, 8100005)
	if err != nil || ep.AID != 800001 || ep.Number != 5 || ep.Title != "Kura's Day" {
		t.Errorf("episode %+v (%v)", ep, err)
	}
	if _, err := u.Episode(ctx, 5); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown episode: %v", err)
	}
	// One login for the whole exchange: the session is reused.
	if got := r.commands(); got != "PING AUTH FILE FILE EPISODE EPISODE" {
		t.Errorf("commands: %s", got)
	}
	pk := r.fake.Packets()
	auth := pk[1].Params
	if auth["user"] != "kurauser" || auth["pass"] != r.fake.Pass || auth["protover"] != "3" || auth["enc"] != "UTF8" ||
		auth["client"] != "kuratest" || auth["clientver"] != "1" || auth["comp"] != "" || auth["nat"] != "" {
		t.Errorf("AUTH parameters (password elided): %v", len(auth))
	}
	file := pk[2].Params
	if file["size"] != "919569782" || file["ed2k"] != strings.ToLower(testED2K) || file["fmask"] != FileFMask || file["amask"] != FileAMask || file["s"] == "" {
		t.Errorf("FILE parameters: %v", file)
	}
	tags := map[string]bool{}
	for i, p := range pk {
		if p.Params["tag"] == "" || tags[p.Params["tag"]] {
			t.Errorf("packet %d has no tag of its own", i)
		}
		tags[p.Params["tag"]] = true
		if p.From != pk[0].From {
			t.Errorf("packet %d came from port %d, the first from %d", i, p.From, pk[0].From)
		}
		if i > 0 {
			if d := p.At.Sub(pk[i-1].At); d < 4*time.Second {
				t.Errorf("packet %d (%s) was sent %v after the one before it", i, p.Command, d)
			}
		}
	}
	if s, _ := u.Limiter().Status(ctx); s.UsedToday != len(pk) {
		t.Errorf("budget used %d for %d packets", s.UsedToday, len(pk))
	}
}

func TestUDPInputIsValidatedBeforeAnythingIsSent(t *testing.T) {
	r := newUDPRig(t)
	u := r.client(t, nil)
	for _, c := range []struct {
		size int64
		ed2k string
	}{{0, testED2K}, {-1, testED2K}, {5, "abc"}, {5, strings.Repeat("g", 32)}, {5, testED2K + "&s=x"}} {
		if _, err := u.File(ctx, c.size, c.ed2k); err == nil {
			t.Errorf("FILE(%d, %q) was accepted", c.size, c.ed2k)
		}
	}
	if _, err := u.Episode(ctx, 0); err == nil {
		t.Error("EPISODE 0 was accepted")
	}
	if n := len(r.fake.Packets()); n != 0 {
		t.Errorf("%d packets were sent", n)
	}
}

func TestUDPSessionRules(t *testing.T) {
	r := newUDPRig(t)
	u := r.client(t, nil)
	file := func() error { _, err := u.File(ctx, 919569782, testED2K); return err }
	if err := file(); err != nil {
		t.Fatal(err)
	}
	// The server forgot the session: 506, one new login, the command again.
	r.fake.ExpireSessions()
	if err := file(); err != nil {
		t.Fatal(err)
	}
	if got := r.commands(); got != "AUTH FILE FILE AUTH FILE" {
		t.Fatalf("commands after a lost session: %s", got)
	}
	// A session idle for longer than the reuse window is not offered
	// again: Kura logs in first.
	r.clock.Advance(31 * time.Minute)
	if err := file(); err != nil {
		t.Fatal(err)
	}
	if got := r.commands(); !strings.HasSuffix(got, "FILE AUTH FILE") || strings.Count(got, "AUTH") != 3 {
		t.Fatalf("commands after an idle half hour: %s", got)
	}
	// A session refused twice in a row is an error, not a loop.
	r.fake.Script("506 INVALID SESSION", "200 sessX LOGIN ACCEPTED", "506 INVALID SESSION")
	before := len(r.fake.Packets())
	if err := file(); !errors.Is(err, ErrInvalidSession) {
		t.Errorf("session refused twice: %v", err)
	}
	if n := len(r.fake.Packets()) - before; n != 3 {
		t.Errorf("%d packets for a twice-refused session, want 3", n)
	}
	// LOGOUT carries the session and ends it; Close after it sends nothing.
	if err := u.Auth(ctx); err != nil {
		t.Fatal(err)
	}
	if !u.LoggedIn() {
		t.Fatal("no session after AUTH")
	}
	if err := u.Logout(ctx); err != nil || u.LoggedIn() {
		t.Fatalf("logout: %v", err)
	}
	last := r.fake.Packets()[len(r.fake.Packets())-1]
	if last.Command != "LOGOUT" || last.Params["s"] == "" {
		t.Errorf("last packet %s %v", last.Command, last.Params)
	}
	n := len(r.fake.Packets())
	if err := u.Close(ctx); err != nil || len(r.fake.Packets()) != n {
		t.Errorf("Close without a session sent a packet (%v)", err)
	}
}

func TestUDPKeepAliveIsOffByDefault(t *testing.T) {
	r := newUDPRig(t)
	off := r.client(t, nil)
	if err := off.Auth(ctx); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(26 * time.Minute)
	if sent, err := off.KeepAlive(ctx); sent || err != nil {
		t.Errorf("keep-alive sent a packet while off (%v)", err)
	}
	on := r.client(t, func(c *UDPConfig) { c.KeepAlive = true })
	if sent, _ := on.KeepAlive(ctx); sent {
		t.Error("keep-alive without a session sent a packet")
	}
	if err := on.Auth(ctx); err != nil {
		t.Fatal(err)
	}
	if sent, _ := on.KeepAlive(ctx); sent {
		t.Error("keep-alive on a fresh session sent a packet")
	}
	r.clock.Advance(26 * time.Minute)
	if sent, err := on.KeepAlive(ctx); !sent || err != nil {
		t.Errorf("keep-alive after 26 idle minutes: sent=%v err=%v", sent, err)
	}
	if got := r.commands(); got != "AUTH AUTH PING" {
		t.Errorf("commands: %s", got)
	}
}

func TestUDPBanStopsAllTraffic(t *testing.T) {
	for _, line := range []string{"555 BANNED - too many packets", "504 CLIENT BANNED - go away"} {
		t.Run(line[:3], func(t *testing.T) {
			r := newUDPRig(t)
			u := r.client(t, nil)
			r.fake.Script(line)
			_, err := u.File(ctx, 919569782, testED2K)
			var be *BackoffError
			if !errors.As(err, &be) || be.Kind != BackoffBanned || !be.Until.Equal(r.clock.Now().Add(24*time.Hour)) {
				t.Fatalf("ban reply: %v", err)
			}
			if !strings.Contains(be.Reason, line[:3]) {
				t.Errorf("reason %q", be.Reason)
			}
			sent := len(r.fake.Packets())
			if sent != 1 {
				t.Fatalf("%d packets around a ban, want 1: no retry", sent)
			}
			r.clock.Advance(23 * time.Hour)
			for _, c := range []*UDP{u, r.client(t, nil)} {
				if _, err := c.File(ctx, 919569782, testED2K); !IsBanned(err) {
					t.Errorf("FILE during the back-off: %v", err)
				}
				if err := c.Ping(ctx); !IsBanned(err) {
					t.Errorf("PING during the back-off: %v", err)
				}
				if err := c.Auth(ctx); !IsBanned(err) {
					t.Errorf("AUTH during the back-off: %v", err)
				}
				if err := c.Logout(ctx); err != nil {
					t.Errorf("LOGOUT with no session: %v", err)
				}
			}
			if n := len(r.fake.Packets()); n != sent {
				t.Fatalf("%d packets were sent during the back-off", n-sent)
			}
			r.clock.Advance(time.Hour + time.Second)
			if _, err := u.File(ctx, 919569782, testED2K); err != nil {
				t.Errorf("after the back-off: %v", err)
			}
		})
	}
}

func TestUDPServerErrorsBackOffExponentially(t *testing.T) {
	r := newUDPRig(t)
	u := r.client(t, nil)
	if err := u.Auth(ctx); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		line string
		want time.Duration
	}{{"600 INTERNAL SERVER ERROR", 5 * time.Minute}, {"601 ANIDB OUT OF SERVICE - TRY AGAIN LATER", 10 * time.Minute}, {"602 SERVER BUSY - TRY AGAIN LATER", 20 * time.Minute}} {
		r.fake.Script(c.line)
		before := len(r.fake.Packets())
		_, err := u.File(ctx, 919569782, testED2K)
		var se *ServerError
		if !errors.As(err, &se) || se.Code != 600+i {
			t.Fatalf("%s: %v", c.line, err)
		}
		if n := len(r.fake.Packets()) - before; n != 1 {
			t.Errorf("%s: %d packets, want 1 (no retry)", c.line, n)
		}
		var be *BackoffError
		if _, err := u.File(ctx, 919569782, testED2K); !errors.As(err, &be) || be.Kind != BackoffServer || be.Until.Sub(r.clock.Now()) != c.want {
			t.Fatalf("%s: back-off %v", c.line, err)
		}
		r.clock.Advance(c.want)
	}
	if _, err := u.File(ctx, 919569782, testED2K); err != nil {
		t.Fatalf("after the back-offs: %v", err)
	}
	r.fake.Script("601 ANIDB OUT OF SERVICE - TRY AGAIN LATER")
	_, _ = u.File(ctx, 919569782, testED2K)
	if s, _ := u.Limiter().Status(ctx); s.BackoffUntil == nil || s.BackoffUntil.Sub(r.clock.Now()) != 5*time.Minute {
		t.Errorf("a success did not reset the back-off: %+v", s)
	}
}

func TestUDPSilenceAndStaleReplies(t *testing.T) {
	r := newUDPRig(t)
	u := r.client(t, nil)
	if err := u.Auth(ctx); err != nil {
		t.Fatal(err)
	}
	// A late reply to some earlier command, and a packet with no code,
	// arrive first; the reply with this packet's tag is the answer.
	r.fake.StaleFirst("k0zz 320 NO SUCH FILE\n")
	if rec, err := u.File(ctx, 919569782, testED2K); err != nil || rec.FID != 9900001 {
		t.Fatalf("a stale reply was taken for the answer: %v", err)
	}
	// No reply at all: one packet, then a back-off. Packets over the rate
	// limit are dropped without feedback, so silence means stop.
	r.fake.Script("")
	before := len(r.fake.Packets())
	if _, err := u.File(ctx, 919569782, testED2K); !errors.Is(err, ErrTimeout) {
		t.Fatalf("silence: %v", err)
	}
	if n := len(r.fake.Packets()) - before; n != 1 {
		t.Errorf("%d packets into the silence, want 1", n)
	}
	var be *BackoffError
	if err := u.Ping(ctx); !errors.As(err, &be) || be.Kind != BackoffTimeout || be.Until.Sub(r.clock.Now()) != 10*time.Minute {
		t.Errorf("after silence: %v", err)
	}
	if u.LoggedIn() {
		t.Error("the session was kept after silence")
	}
}

func TestUDPRefusalsAreNotRetried(t *testing.T) {
	r := newUDPRig(t)
	for _, c := range []struct {
		name string
		mod  func(*UDPConfig)
		line string
		want error
		kind string
	}{
		{"wrong password", func(c *UDPConfig) { c.Pass = "wrong" }, "", ErrLoginFailed, BackoffAuth},
		{"outdated client", func(c *UDPConfig) { c.ClientVer = 2 }, "", ErrClientOutdated, BackoffClient},
		{"access denied", nil, "502 ACCESS DENIED", ErrAccessDenied, BackoffAuth},
		{"unknown command", nil, "598 UNKNOWN COMMAND", ErrUnknownCommand, ""},
		{"illegal input", nil, "505 ILLEGAL INPUT OR ACCESS DENIED", ErrIllegalInput, ""},
		{"login first on AUTH is a protocol error", nil, "501 LOGIN FIRST", ErrProtocol, ""},
	} {
		r.state = &MemState{}
		u := r.client(t, c.mod)
		if c.line != "" {
			r.fake.Script(c.line)
		}
		before := len(r.fake.Packets())
		_, err := u.File(ctx, 919569782, testED2K)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), "wrong") || strings.Contains(err.Error(), r.fake.Pass) || strings.Contains(err.Error(), "kurauser") {
			t.Errorf("%s: the error names a credential: %v", c.name, err)
		}
		if n := len(r.fake.Packets()) - before; n != 1 {
			t.Errorf("%s: %d packets, want 1", c.name, n)
		}
		s, _ := u.Limiter().Status(ctx)
		if s.BackoffKind != c.kind || s.Banned {
			t.Errorf("%s: back-off kind %q, want %q", c.name, s.BackoffKind, c.kind)
		}
		if c.kind != "" {
			if _, err := u.File(ctx, 919569782, testED2K); err == nil || len(r.fake.Packets())-before != 1 {
				t.Errorf("%s: a second attempt was sent", c.name)
			}
			// Correcting the configuration lifts it.
			if err := u.Limiter().ClearSoft(ctx); err != nil {
				t.Fatal(err)
			}
		}
		r.clock.Advance(time.Minute)
	}
}

func TestUDPBlockedAddress(t *testing.T) {
	r := newUDPRig(t)
	u := r.client(t, func(c *UDPConfig) { c.AllowPrivate = false })
	if err := u.Ping(ctx); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("loopback with private addresses refused: %v", err)
	}
	if n := len(r.fake.Packets()); n != 0 {
		t.Errorf("%d packets reached a refused address", n)
	}
}

func TestUDPDailyBudget(t *testing.T) {
	r := newUDPRig(t)
	u := r.client(t, func(c *UDPConfig) { c.DailyBudget = 3 })
	for i := 0; i < 2; i++ {
		if _, err := u.File(ctx, 919569782, testED2K); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := u.File(ctx, 919569782, testED2K); !errors.Is(err, ErrBudget) {
		t.Errorf("fourth packet with a budget of three: %v", err)
	}
	if n := len(r.fake.Packets()); n != 3 {
		t.Errorf("%d packets, want 3", n)
	}
}

// TestUDPCancelEndsTheWait: a cancelled command returns at once and does not
// count as silence.
func TestUDPCancelEndsTheWait(t *testing.T) {
	r := newUDPRig(t)
	u := r.client(t, func(c *UDPConfig) { c.Timeout = 10 * time.Second })
	r.fake.Script("")
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for len(r.fake.Packets()) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	if err := u.Ping(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the cancelled command took %s", d)
	}
	if err := u.Ping(ctx); err != nil {
		t.Errorf("the next command: %v", err)
	}
}
