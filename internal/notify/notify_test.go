package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

func TestFromEvent(t *testing.T) {
	cases := []struct {
		name, kind, payload string
		want                []string // "kind|subject"
	}{
		{"anime in the library", "anime.added", `{"anime_id":3,"aid":239,"title":"Naruto"}`, []string{"anime.added|aid:239"}},
		{"monitor created", "monitor.changed", `{"monitor_id":1,"aid":239,"change":"created","mode":"all"}`, []string{"anime.added|aid:239"}},
		{"monitor updated is nobody's business", "monitor.changed", `{"monitor_id":1,"aid":239,"change":"updated"}`, nil},
		{"entries created and retargeted", "library.entry_changed", `{"presentation":"anime","aid":239,"title":"Naruto","created":2,"retargeted":1,"moved":0,"paths":["Naruto/Season 01/a.mkv"],"created_paths":["Naruto/Season 01/a.mkv"],"retargeted_paths":["Naruto/Season 01/b.mkv"]}`,
			[]string{"library.entry_changed|aid:239", "episode.available|aid:239", "episode.upgraded|aid:239"}},
		{"entries only moved", "library.entry_changed", `{"presentation":"anime","aid":239,"created":0,"retargeted":0,"moved":4,"paths":[]}`, []string{"library.entry_changed|aid:239"}},
		{"entries removed", "library.entry_removed", `{"presentation":"anime","aid":239,"removed":3,"paths":["Naruto/Season 01/a.mkv"]}`, []string{"library.entry_removed|aid:239"}},
		{"file missing", "asset.changed", `{"asset_id":9,"from":"available","to":"missing","size":1}`, []string{"media.unavailable|state:missing"}},
		{"file back", "asset.changed", `{"asset_id":9,"from":"missing","to":"available"}`, nil},
		{"backend reports broken", "asset.backend_broken", `{"asset_id":9,"acquisition_id":4,"backend_id":1,"file":"x.mkv","reason":"links expired"}`, []string{"media.unavailable|acquisition:4"}},
		{"acquisition failed", "acquisition.transition", `{"acquisition_id":4,"aid":239,"from":"searching","to":"failed","cause":"no_candidates","title":"Naruto - 01"}`, []string{"acquisition.failed|aid:239"}},
		{"acquisition content gone", "acquisition.transition", `{"acquisition_id":4,"aid":239,"from":"available","to":"permanently_removed"}`, []string{"media.unavailable|aid:239"}},
		{"acquisition progress", "acquisition.transition", `{"acquisition_id":4,"aid":239,"from":"pending","to":"searching"}`, nil},
		{"scan with new files and reviews", "scan.completed", `{"root":"library","assets_new":4,"identifications_created":4,"by_status":{"auto":3,"review":1}}`, []string{"import.completed|root:library", "review.needed|root:library"}},
		{"scan that found nothing", "scan.completed", `{"root":"library","assets_new":0,"identifications_created":0,"by_status":{}}`, nil},
		{"acquisition imported", "acquisition.imported", `{"acquisition_id":4,"aid":239,"assets":2,"identified":2,"review":0}`, []string{"import.completed|aid:239"}},
		{"acquisition imported into review", "acquisition.imported", `{"acquisition_id":4,"aid":239,"assets":2,"identified":1,"review":1}`, []string{"import.completed|aid:239", "review.needed|aid:239"}},
		{"decision undone", "identification.reopened", `{"asset_id":5}`, []string{"review.needed|reopened"}},
		{"ownership conflict", "ownership.conflict", `{"anime_id":3,"aid":239,"title":"Naruto","root":"second","show_folder":"Naruto (2002)","relation":"sequel"}`, []string{"ownership.conflict|aid:239"}},
		{"a kind with no message", "settings.changed", `{"keys":["x"]}`, nil},
		{"not JSON", "anime.added", `not json`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, n := range FromEvent(c.kind, []byte(c.payload)) {
				got = append(got, n.Kind+"|"+n.Subject)
				if !ValidKind(n.Kind) {
					t.Errorf("%s is not a kind a filter can hold", n.Kind)
				}
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// TestRedaction: only named fields leave, and a named field that carries
// a path outside the library, a URL or a magnet link stays behind.
func TestRedaction(t *testing.T) {
	const secret = "s3cr3t-token"
	payload := `{"acquisition_id":4,"aid":239,"from":"searching","to":"failed","cause":"backend_error","title":"Naruto - 01 [1080p]",
		"api_key":"` + secret + `","magnet":"magnet:?xt=urn:btih:` + secret + `","download_url":"https://indexer.example/dl?apikey=` + secret + `",
		"detail":{"error":"/mnt/remote/` + secret + `/file.mkv"},"target":"/mnt/remote/__all__/x.mkv"}`
	notes := FromEvent("acquisition.transition", []byte(payload))
	if len(notes) != 1 {
		t.Fatalf("notifications: %v", notes)
	}
	for _, render := range []func(Message) ([]byte, error){Body, Discord} {
		b, err := render(Message{ID: 7, Kind: notes[0].Kind, Timestamp: "2026-12-01T10:00:00Z", Count: 1, Data: notes[0].Data})
		if err != nil {
			t.Fatal(err)
		}
		for _, leak := range []string{secret, "magnet", "/mnt/", "indexer.example", "api_key", "download_url"} {
			if strings.Contains(string(b), leak) {
				t.Errorf("the message carries %q: %s", leak, b)
			}
		}
		if !strings.Contains(string(b), "backend_error") || !strings.Contains(string(b), "Naruto - 01 [1080p]") {
			t.Errorf("the message lost what it is about: %s", b)
		}
	}
	// A named field whose value is not what its name promises.
	for _, bad := range []string{"/mnt/remote/file.mkv", "https://user:pw@host/x", "magnet:?xt=urn:btih:abc", `C:\media\x.mkv`, `\\host\share`} {
		p, _ := json.Marshal(map[string]any{"aid": 1, "to": "failed", "title": bad, "cause": bad})
		d := FromEvent("acquisition.transition", p)[0].Data
		if d["title"] != nil || d["cause"] != nil {
			t.Errorf("%q passed as a field value: %v", bad, d)
		}
	}
	// Paths: relative to the library, at most five, nothing that climbs.
	p, _ := json.Marshal(map[string]any{"presentation": "anime", "aid": 1, "removed": 9,
		"paths": []string{"A/Season 01/1.mkv", "/abs/2.mkv", "../up/3.mkv", "A/../../4.mkv", "A/5.mkv", "A/6.mkv", "A/7.mkv", "A/8.mkv", "A/9.mkv"}})
	got := FromEvent("library.entry_removed", p)[0].Data["paths"].([]string)
	if strings.Join(got, "|") != "A/Season 01/1.mkv|A/5.mkv|A/6.mkv|A/7.mkv|A/8.mkv" {
		t.Errorf("paths: %v", got)
	}
}

func TestMerge(t *testing.T) {
	a := map[string]any{"aid": 239.0, "title": "Naruto", "episodes": 1.0, "paths": []any{"N/1.mkv"}}
	b := map[string]any{"aid": 239.0, "title": "Other", "episodes": 2.0, "paths": []string{"N/1.mkv", "N/2.mkv"}, "presentation": "anime"}
	got := Merge(a, b)
	if got["episodes"] != 3.0 || got["title"] != "Naruto" || got["presentation"] != "anime" || strings.Join(got["paths"].([]string), "|") != "N/1.mkv|N/2.mkv" {
		t.Errorf("merge: %v", got)
	}
	for i := 0; i < 10; i++ {
		got = Merge(got, map[string]any{"paths": []string{strings.Repeat("x", i+1)}})
	}
	if len(got["paths"].([]string)) != maxPaths {
		t.Errorf("paths after many merges: %v", got["paths"])
	}
}

func TestSignAndBody(t *testing.T) {
	body, err := Body(Message{ID: 42, Kind: KindEpisodeAvailable, Timestamp: "2026-12-01T10:00:00Z", Count: 3, LastEventID: 44, Data: map[string]any{"aid": 239.0}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	if m["version"] != "v1" || m["id"] != 42.0 || m["kind"] != "episode.available" || m["timestamp"] != "2026-12-01T10:00:00Z" || m["count"] != 3.0 ||
		m["last_event_id"] != 44.0 || m["data"].(map[string]any)["aid"] != 239.0 {
		t.Errorf("body: %s", body)
	}
	sig := Sign("0123456789abcdef", body)
	// HMAC-SHA256 is 32 bytes: "sha256=" and 64 hex digits.
	if !strings.HasPrefix(sig, "sha256=") || len(sig) != 7+64 || !Verify("0123456789abcdef", body, sig) {
		t.Errorf("signature: %s", sig)
	}
	if Verify("another-secret-0000", body, sig) || Verify("0123456789abcdef", append(body, ' '), sig) {
		t.Error("a signature verified under another secret or for another body")
	}
}

func TestDiscord(t *testing.T) {
	long := strings.Repeat("長", 400)
	b, err := Discord(Message{ID: 42, Kind: KindEpisodeAvailable, Timestamp: "2026-12-01T10:00:00.123456Z", Count: 3,
		Data: map[string]any{"aid": 239.0, "title": long, "episodes": 3.0, "moved": 0.0, "presentation": "anime @everyone", "paths": []string{"N/b.mkv", "N/a.mkv", "N/```c.mkv"}}})
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Username string `json:"username"`
		Embeds   []struct {
			Title, Description, Timestamp string
			Fields                        []struct{ Name, Value string }
			Footer                        struct{ Text string }
		} `json:"embeds"`
		Allowed struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Embeds) != 1 || m.Allowed.Parse == nil || len(m.Allowed.Parse) != 0 {
		t.Fatalf("embed and mentions: %s", b)
	}
	e := m.Embeds[0]
	if e.Title != "Episode available (3)" || e.Timestamp != "2026-12-01T10:00:00Z" || !strings.Contains(e.Footer.Text, "event 42") {
		t.Errorf("embed head: %+v", e)
	}
	// Discord's limits: 256 for a title, 4096 for a description, 1024 for
	// a field value, 25 fields.
	if len([]rune(e.Description)) > 1200 || !strings.Contains(e.Description, "N/a.mkv\nN/b.mkv") || strings.Count(e.Description, "```") != 2 {
		t.Errorf("description: %q", e.Description)
	}
	names := map[string]string{}
	for _, f := range e.Fields {
		names[f.Name] = f.Value
	}
	if names["AniDB ID"] != "239" || names["Episodes"] != "3" || names["Presentation"] != "anime @everyone" || len(e.Fields) > 8 {
		t.Errorf("fields: %v", names)
	}
	if _, has := names["Moved"]; has {
		t.Error("a zero counter is a field")
	}
}

func TestCheckURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://hooks.example/x?token=abc": true, "http://10.0.0.5:9000/hook": true,
		"ftp://hooks.example/x": false, "https://user:pw@hooks.example/x": false, "https:///x": false, "hooks.example/x": false, "https://hooks.example/x#frag": false, "": false,
	} {
		host, err := CheckURL(raw)
		if (err == nil) != ok {
			t.Errorf("%q: %v", raw, err)
		}
		if err != nil && raw != "" && strings.Contains(err.Error(), raw) {
			t.Errorf("the error quotes the URL: %v", err)
		}
		if ok && host == "" {
			t.Errorf("%q: no host", raw)
		}
	}
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour}
	for i, w := range want {
		if got := Backoff(i+1, 0); got != w {
			t.Errorf("attempt %d: %v, want %v", i+1, got, w)
		}
	}
	if got := Backoff(1, 5*time.Minute); got != 5*time.Minute {
		t.Errorf("a longer Retry-After: %v", got)
	}
	if got := Backoff(3, time.Second); got != 2*time.Minute {
		t.Errorf("a shorter Retry-After: %v", got)
	}
	if got := Backoff(1, 48*time.Hour); got != 6*time.Hour {
		t.Errorf("an absurd Retry-After: %v", got)
	}
}

func TestSend(t *testing.T) {
	const secret = "0123456789abcdef"
	var status int
	var retry string
	var got *http.Request
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		body, _ = io.ReadAll(r.Body)
		if retry != "" {
			w.Header().Set("Retry-After", retry)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	s := &Sender{HTTP: &netguard.Client{HTTP: srv.Client(), Retries: -1, Now: func() time.Time { return now }}}
	msg := Message{ID: 42, Kind: KindAcquisitionFailed, Timestamp: "2026-12-01T10:00:00Z", Count: 1, Data: map[string]any{"aid": 239.0}}

	status = 204
	out := s.Send(context.Background(), Target{Format: FormatGeneric, URL: srv.URL + "/hook?t=1", Secret: secret}, msg, 9)
	if out.Err != nil || out.Status != 204 {
		t.Fatalf("send: %+v", out)
	}
	if got.Method != "POST" || got.Header.Get("Content-Type") != "application/json" || got.Header.Get("X-Kura-Event") != "acquisition.failed" ||
		got.Header.Get("Idempotency-Key") != "42" || got.Header.Get("X-Kura-Delivery") != "9" || !Verify(secret, body, got.Header.Get(SignatureHeader)) {
		t.Errorf("request: %v", got.Header)
	}

	// Discord: an embed, no signature and no Kura headers.
	out = s.Send(context.Background(), Target{Format: FormatDiscord, URL: srv.URL + "/api/webhooks/1/token"}, msg, 9)
	if out.Err != nil || got.Header.Get(SignatureHeader) != "" || got.Header.Get("Idempotency-Key") != "" || !strings.Contains(string(body), `"embeds"`) {
		t.Errorf("discord: %+v %v %s", out, got.Header, body)
	}

	for _, c := range []struct {
		status int
		after  string
		retry  bool
		wait   time.Duration
	}{{500, "", true, 0}, {429, "7", true, 7 * time.Second}, {503, "Fri, 25 Dec 2026 15:00:00 GMT", true, 3 * time.Hour},
		{408, "", true, 0}, {404, "", false, 0}, {401, "", false, 0}, {302, "", false, 0}} {
		status, retry = c.status, c.after
		out := s.Send(context.Background(), Target{Format: FormatGeneric, URL: srv.URL, Secret: secret}, msg, 9)
		if out.Err == nil || out.Retry != c.retry || out.Status != c.status || out.RetryAfter != c.wait {
			t.Errorf("status %d: %+v", c.status, out)
		}
		if strings.Contains(out.Err.Error(), "127.0.0.1") {
			t.Errorf("the error names the receiver: %v", out.Err)
		}
	}
	// No secret, no unsigned message.
	if out := s.Send(context.Background(), Target{Format: FormatGeneric, URL: srv.URL}, msg, 9); out.Err != ErrNoSecret || out.Retry {
		t.Errorf("unsigned: %+v", out)
	}
	// An address the guard refuses is not retried, and the error has no URL.
	guarded := &Sender{HTTP: &netguard.Client{HTTP: netguard.NewHTTPClient(false, time.Second), Retries: -1}}
	out = guarded.Send(context.Background(), Target{Format: FormatGeneric, URL: srv.URL + "/secret-path", Secret: secret}, msg, 9)
	if out.Err == nil || out.Retry || strings.Contains(out.Err.Error(), "secret-path") {
		t.Errorf("blocked address: %+v", out)
	}
	// Nothing listens: retried later.
	srv.Close()
	out = s.Send(context.Background(), Target{Format: FormatGeneric, URL: srv.URL + "/secret-path", Secret: secret}, msg, 9)
	if out.Err == nil || !out.Retry || out.Status != 0 || strings.Contains(out.Err.Error(), "secret-path") {
		t.Errorf("unreachable: %+v", out)
	}
}
