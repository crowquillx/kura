package testfakes

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// PushReceiver is a fake of the push services Kura can notify: ntfy,
// Gotify, Pushover, Telegram's Bot API and an Apprise API server, on one
// httptest server. It is written from each service's public documentation
// as recalled on 2026-12-03, not from docs/research/, and is not
// validated against any live service.
//
// It checks what each service checks before it accepts a message (the
// credential, the recipient, a non-empty message) and answers as the
// service is documented to: ntfy and Gotify with the stored message,
// Pushover with {"status":1}, Telegram with {"ok":true}, Apprise with 200.
// A refused credential is 401 (403 for ntfy), a missing field 400.
type PushReceiver struct {
	Server *httptest.Server
	// The credentials it accepts.
	NtfyToken, GotifyToken, PushoverToken, PushoverUser, TelegramToken, TelegramChat, AppriseKey string

	mu       sync.Mutex
	received []PushRequest
	status   int
	retry    string
}

// PushRequest is one accepted message.
type PushRequest struct {
	Service string
	Path    string
	Header  http.Header
	Body    map[string]any
	Raw     string
}

// NewPushReceiver starts the fake.
func NewPushReceiver() *PushReceiver {
	p := &PushReceiver{NtfyToken: "tk_ntfyfaketoken", GotifyToken: "AgotifyFakeToken", PushoverToken: "fakepushoverapptoken0000000000",
		PushoverUser: "fakepushoveruserkey00000000000", TelegramToken: "000000000:fake-telegram-token-for-kura-tests", TelegramChat: "-1001234567890",
		AppriseKey: "kura"}
	p.Server = httptest.NewServer(http.HandlerFunc(p.serve))
	return p
}

// Close stops the fake.
func (p *PushReceiver) Close() { p.Server.Close() }

// URL returns the fake's address.
func (p *PushReceiver) URL() string { return p.Server.URL }

// Fail makes every request answer with this status (and Retry-After when
// retry is not empty); 0 ends it.
func (p *PushReceiver) Fail(status int, retry string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status, p.retry = status, retry
}

// Received returns the accepted messages.
func (p *PushReceiver) Received() []PushRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]PushRequest(nil), p.received...)
}

func (p *PushReceiver) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20)) //kura:allow-content-io reads a request body in a test fake
	if p.status != 0 {
		if p.retry != "" {
			w.Header().Set("Retry-After", p.retry)
		}
		w.WriteHeader(p.status)
		return
	}
	var body map[string]any
	if r.Method != http.MethodPost || json.Unmarshal(raw, &body) != nil {
		http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
		return
	}
	reply := func(service string, status int, v any) {
		if status == http.StatusOK {
			p.received = append(p.received, PushRequest{Service: service, Path: r.URL.Path, Header: r.Header.Clone(), Body: body, Raw: string(raw)})
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	str := func(k string) string { s, _ := body[k].(string); return s }
	path := r.URL.Path
	switch {
	case path == "/ntfy/" || path == "/":
		// JSON publishing: POST to the root with the topic in the body.
		if str("topic") == "" || str("message") == "" {
			reply("ntfy", http.StatusBadRequest, map[string]any{"code": 40001, "error": "invalid request"})
		} else if r.Header.Get("Authorization") != "" && r.Header.Get("Authorization") != "Bearer "+p.NtfyToken {
			reply("ntfy", http.StatusForbidden, map[string]any{"code": 40301, "error": "forbidden"})
		} else {
			reply("ntfy", http.StatusOK, map[string]any{"id": "fakeid", "event": "message", "topic": str("topic"), "message": str("message")})
		}
	case path == "/gotify/message":
		if r.Header.Get("X-Gotify-Key") != p.GotifyToken {
			reply("gotify", http.StatusUnauthorized, map[string]any{"error": "Unauthorized", "errorCode": 401})
		} else if str("message") == "" {
			reply("gotify", http.StatusBadRequest, map[string]any{"error": "Bad Request", "errorCode": 400})
		} else {
			reply("gotify", http.StatusOK, map[string]any{"id": 1, "appid": 1, "message": str("message"), "title": str("title")})
		}
	case path == "/1/messages.json":
		switch {
		case str("token") != p.PushoverToken:
			reply("pushover", http.StatusBadRequest, map[string]any{"status": 0, "errors": []string{"application token is invalid"}})
		case str("user") != p.PushoverUser:
			reply("pushover", http.StatusBadRequest, map[string]any{"status": 0, "errors": []string{"user identifier is not a valid user, group, or subscribed user key"}})
		case str("message") == "":
			reply("pushover", http.StatusBadRequest, map[string]any{"status": 0, "errors": []string{"message cannot be blank"}})
		default:
			reply("pushover", http.StatusOK, map[string]any{"status": 1, "request": "fake"})
		}
	case strings.HasPrefix(path, "/bot") && strings.HasSuffix(path, "/sendMessage"):
		token := strings.TrimSuffix(strings.TrimPrefix(path, "/bot"), "/sendMessage")
		switch {
		case token != p.TelegramToken:
			reply("telegram", http.StatusUnauthorized, map[string]any{"ok": false, "error_code": 401, "description": "Unauthorized"})
		case str("chat_id") != p.TelegramChat:
			reply("telegram", http.StatusBadRequest, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: chat not found"})
		case str("text") == "" || body["parse_mode"] != nil:
			reply("telegram", http.StatusBadRequest, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: message text is empty"})
		default:
			reply("telegram", http.StatusOK, map[string]any{"ok": true, "result": map[string]any{"message_id": 1}})
		}
	case path == "/notify/"+p.AppriseKey || path == "/notify":
		if str("body") == "" || (path == "/notify" && str("urls") == "") {
			reply("apprise", http.StatusBadRequest, map[string]any{"error": "Payload lacks minimum requirements"})
		} else {
			reply("apprise", http.StatusOK, map[string]any{})
		}
	default:
		http.NotFound(w, r)
	}
}
