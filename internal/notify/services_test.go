package notify

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/testfakes"
)

func intp(n int) *int { return &n }

// TestServicesAgainstFakes sends one message to each push service's fake
// and checks the request it received: where it went, how it was
// authenticated, and that it holds the named fields and nothing more.
func TestServicesAgainstFakes(t *testing.T) {
	fake := testfakes.NewPushReceiver()
	defer fake.Close()
	s := &Sender{HTTP: &netguard.Client{HTTP: fake.Server.Client(), Retries: -1}}
	msg := Message{ID: 77, Kind: KindEpisodeAvailable, Timestamp: "2026-12-03T10:00:00Z", Count: 3, Data: map[string]any{
		"aid": 800001.0, "title": "Kura no Shiro", "episodes": 3.0, "presentation": "anime",
		"paths": []any{"Kura no Shiro/Season 01/Kura no Shiro - S01E01.mkv"}}}

	for _, c := range []struct {
		target  Target
		service string
		check   func(r testfakes.PushRequest) bool
	}{
		{Target{Format: FormatNtfy, URL: fake.URL() + "/ntfy/kura-topic", Secret: fake.NtfyToken, Priority: intp(4)}, "ntfy", func(r testfakes.PushRequest) bool {
			return r.Body["topic"] == "kura-topic" && r.Body["priority"] == 4.0 && r.Header.Get("Authorization") == "Bearer "+fake.NtfyToken
		}},
		{Target{Format: FormatNtfy, URL: fake.URL() + "/ntfy/kura-topic"}, "ntfy", func(r testfakes.PushRequest) bool {
			return r.Body["priority"] == 3.0 && r.Header.Get("Authorization") == ""
		}},
		{Target{Format: FormatGotify, URL: fake.URL() + "/gotify", Secret: fake.GotifyToken}, "gotify", func(r testfakes.PushRequest) bool {
			return r.Body["priority"] == 5.0 && strings.Contains(r.Raw, `"text/plain"`)
		}},
		{Target{Format: FormatPushover, URL: fake.URL(), Secret: fake.PushoverToken, Recipient: fake.PushoverUser, Priority: intp(-1)}, "pushover", func(r testfakes.PushRequest) bool {
			return r.Body["priority"] == -1.0 && r.Body["html"] == nil
		}},
		{Target{Format: FormatTelegram, URL: fake.URL(), Secret: fake.TelegramToken, Recipient: fake.TelegramChat}, "telegram", func(r testfakes.PushRequest) bool {
			return r.Body["disable_web_page_preview"] == true && r.Body["parse_mode"] == nil && strings.HasPrefix(r.Body["text"].(string), "Episode available (3)\n")
		}},
		{Target{Format: FormatApprise, URL: fake.URL() + "/notify/" + fake.AppriseKey}, "apprise", func(r testfakes.PushRequest) bool {
			return r.Body["type"] == "success" && r.Body["format"] == "text" && r.Body["urls"] == nil
		}},
		{Target{Format: FormatApprise, URL: fake.URL() + "/notify", Secret: "json://receiver.invalid/x"}, "apprise", func(r testfakes.PushRequest) bool {
			return r.Body["urls"] == "json://receiver.invalid/x"
		}},
	} {
		if bad := CheckTarget(c.target); len(bad) > 0 {
			t.Fatalf("%s: target refused: %v", c.target.Format, bad)
		}
		before := len(fake.Received())
		out := s.Send(context.Background(), c.target, msg, 5)
		got := fake.Received()
		if out.Err != nil || len(got) != before+1 {
			t.Fatalf("%s: %+v", c.target.Format, out)
		}
		r := got[len(got)-1]
		if r.Service != c.service || !c.check(r) {
			t.Errorf("%s: %s %s", c.target.Format, r.Path, r.Raw)
		}
		// The text is the title, the labelled fields and the library path;
		// no Kura header, no signature.
		if !strings.Contains(r.Raw, "Kura no Shiro") || !strings.Contains(r.Raw, "AniDB ID: 800001") || !strings.Contains(r.Raw, "Season 01") ||
			r.Header.Get(SignatureHeader) != "" || r.Header.Get("X-Kura-Event") != "" {
			t.Errorf("%s: body %s", c.target.Format, r.Raw)
		}
	}
}

func TestServiceRefusals(t *testing.T) {
	fake := testfakes.NewPushReceiver()
	defer fake.Close()
	s := &Sender{HTTP: &netguard.Client{HTTP: fake.Server.Client(), Retries: -1}}
	msg := Message{ID: 1, Kind: KindTest, Count: 1, Data: map[string]any{"message": "This is a test message from Kura."}}
	// Wrong credentials are refused by the service and are not retried;
	// the error never holds the URL, and so never the Telegram token.
	for _, tg := range []Target{
		{Format: FormatGotify, URL: fake.URL() + "/gotify", Secret: "wrong-token"},
		{Format: FormatTelegram, URL: fake.URL(), Secret: "000000000:wrong-telegram-token-for-kura-tests", Recipient: fake.TelegramChat},
		{Format: FormatPushover, URL: fake.URL(), Secret: fake.PushoverToken, Recipient: "wrongpushoveruserkey0000000000"},
		{Format: FormatNtfy, URL: fake.URL() + "/ntfy/kura-topic", Secret: "tk_wrong"},
	} {
		out := s.Send(context.Background(), tg, msg, 1)
		if out.Err == nil || out.Retry || strings.Contains(out.Err.Error(), "wrong") || strings.Contains(out.Err.Error(), "127.0.0.1") {
			t.Errorf("%s: %+v", tg.Format, out)
		}
	}
	// A 429 with Retry-After is retried later.
	fake.Fail(429, "30")
	out := s.Send(context.Background(), Target{Format: FormatTelegram, URL: fake.URL(), Secret: fake.TelegramToken, Recipient: fake.TelegramChat}, msg, 1)
	if out.Err == nil || !out.Retry || out.RetryAfter != 30*time.Second || strings.Contains(out.Err.Error(), fake.TelegramToken) {
		t.Errorf("429: %+v", out)
	}
	fake.Fail(0, "")
	// The test message reaches a service with its text.
	out = s.Send(context.Background(), Target{Format: FormatPushover, URL: fake.URL(), Secret: fake.PushoverToken, Recipient: fake.PushoverUser}, msg, 1)
	if out.Err != nil || !strings.Contains(fake.Received()[0].Raw, "This is a test message from Kura.") {
		t.Errorf("test message: %+v", out)
	}
	// An incomplete target is not sent at all.
	if out := s.Send(context.Background(), Target{Format: FormatPushover, URL: fake.URL(), Secret: fake.PushoverToken}, msg, 1); out.Err == nil || out.Retry {
		t.Errorf("no recipient: %+v", out)
	}
}

func TestCheckTarget(t *testing.T) {
	for _, c := range []struct {
		target Target
		fields string
	}{
		{Target{Format: "slack", URL: "https://x.example"}, "format"},
		{Target{Format: FormatNtfy, URL: "https://ntfy.example/"}, "url"},
		{Target{Format: FormatNtfy, URL: "https://ntfy.example/bad topic"}, "url"},
		{Target{Format: FormatNtfy, URL: "https://ntfy.example/kura", Priority: intp(6)}, "priority"},
		{Target{Format: FormatGotify, URL: "https://gotify.example"}, "secret"},
		{Target{Format: FormatPushover, URL: "https://api.pushover.net", Secret: "short"}, "recipient,secret"},
		{Target{Format: FormatPushover, URL: "https://api.pushover.net", Secret: "fakepushoverapptoken0000000000", Recipient: "fakepushoveruserkey00000000000", Priority: intp(2)}, "priority"},
		{Target{Format: FormatTelegram, URL: "https://api.telegram.org", Secret: "nocolon", Recipient: "chat"}, "recipient,secret"},
		{Target{Format: FormatTelegram, URL: "https://api.telegram.org", Secret: "000000000:fake-telegram-token-for-kura-tests", Recipient: "@kura_channel"}, ""},
		{Target{Format: FormatApprise, URL: "ftp://apprise.example/notify"}, "url"},
		{Target{Format: FormatApprise, URL: "http://apprise.example/notify/kura", Priority: intp(1)}, "priority"},
	} {
		bad := CheckTarget(c.target)
		if got := strings.Join(slices.Sorted(maps.Keys(bad)), ","); got != c.fields {
			t.Errorf("%+v: %q, want %q (%v)", c.target, got, c.fields, bad)
		}
		for _, msg := range bad {
			if strings.Contains(msg, "fake") || strings.Contains(msg, "example") {
				t.Errorf("a message quotes a value: %q", msg)
			}
		}
	}
	if len(Specs()) != 7 || len(Formats()) != 7 {
		t.Errorf("%d formats", len(Specs()))
	}
}

func TestPlain(t *testing.T) {
	title, body := Plain(Message{ID: 9, Kind: KindAcquisitionFailed, Count: 1, Data: map[string]any{"aid": 800003.0, "title": "Nagai Tabi (2019)", "cause": "no_candidates", "acquisition_id": 0.0}})
	if title != "Acquisition failed" || body != "Nagai Tabi (2019)\nAniDB ID: 800003\nCause: no_candidates\nKura · v1 · event 9" {
		t.Errorf("%q %q", title, body)
	}
}
