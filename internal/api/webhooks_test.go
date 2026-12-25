package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/notify"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestWebhooksThroughTheAPI: create, list, change, test, the delivery log
// and delete, with a fake receiver. The URL and the secret go in and never
// come out, in an answer, in the log or in the event log.
func TestWebhooksThroughTheAPI(t *testing.T) {
	var mu sync.Mutex
	var bodies, sigs []string
	rx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies, sigs = append(bodies, string(b)), append(sigs, r.Header.Get(notify.SignatureHeader))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(rx.Close)
	h := newHarness(t, harnessOptions{appOptions: func(o *app.Options) {
		o.TuneWebhooks = func(c *netguard.Client) { c.HTTP = rx.Client() }
	}})
	h.setupAndLogin()
	const secret, token = "a-shared-secret-of-enough-length", "url-token-1234"

	kinds := h.want(h.do("GET", "/webhooks/kinds", nil), 200)
	if kinds.Body["payload_version"] != "v1" || kinds.Body["window_seconds"] != float64(30) || kinds.Body["signature_header"] != "X-Kura-Signature" || len(items(kinds)) != 10 {
		t.Errorf("kinds: %s", kinds.Raw)
	}
	for _, bad := range []M{{"name": "x"}, {"name": "x", "url": "ftp://example.org"}, {"name": "x", "url": rx.URL, "secret": "short"},
		{"name": "x", "url": rx.URL, "kinds": []string{"nope"}}, {"name": "x", "url": rx.URL, "format": "slack"}} {
		if r := h.do("POST", "/webhooks", bad); r.Status != 422 {
			t.Errorf("invalid webhook %v: %d %s", bad, r.Status, r.Raw)
		}
	}
	if r := h.do("POST", "/webhooks", M{"name": "x", "url": rx.URL, "surprise": 1}); r.Status != 400 {
		t.Errorf("unknown field: %d", r.Status)
	}
	made := h.want(h.do("POST", "/webhooks", M{"name": "receiver", "url": rx.URL + "/hook?token=" + token, "secret": secret, "kinds": []string{"acquisition.failed"}}), 201)
	assertRequired(t, "Webhook", made.Body)
	id := made.Body["id"].(float64)
	path := fmt.Sprintf("/webhooks/%v", id)
	if made.Body["secret_set"] != true || made.Body["url_set"] != true || made.Body["format"] != "generic" || made.Body["enabled"] != true ||
		made.Body["secret"] != nil || made.Body["url"] != nil || strings.Contains(string(made.Raw), token) || strings.Contains(string(made.Raw), secret) {
		t.Fatalf("created: %s", made.Raw)
	}
	// Without a secret one is generated and shown once.
	gen := h.want(h.do("POST", "/webhooks", M{"name": "generated", "url": rx.URL}), 201)
	generated, _ := gen.Body["secret"].(string)
	if len(generated) != 64 {
		t.Fatalf("generated secret: %s", gen.Raw)
	}
	list := h.want(h.do("GET", "/webhooks", nil), 200)
	if list.Body["total"] != float64(2) || strings.Contains(string(list.Raw), generated) || strings.Contains(string(list.Raw), token) || strings.Contains(string(list.Raw), `"secret":`) {
		t.Errorf("list: %s", list.Raw)
	}
	if r := h.want(h.do("GET", path, nil), 200); r.Body["name"] != "receiver" || strings.Contains(string(r.Raw), token) {
		t.Errorf("get: %s", r.Raw)
	}
	if r := h.do("GET", "/webhooks/999", nil); r.Status != 404 {
		t.Errorf("unknown webhook: %d", r.Status)
	}

	// The test message is signed with the stored secret.
	res := h.want(h.do("POST", path+"/test", nil), 200)
	mu.Lock()
	if res.Body["ok"] != true || res.Body["http_status"] != float64(204) || len(bodies) != 1 || !notify.Verify(secret, []byte(bodies[0]), sigs[0]) || !strings.Contains(bodies[0], `"kind":"test"`) {
		t.Errorf("test message: %s, %v", res.Raw, bodies)
	}
	mu.Unlock()

	// A partial change keeps the URL and the secret.
	upd := h.want(h.do("PATCH", path, M{"name": "renamed", "kinds": []string{}}), 200)
	if upd.Body["name"] != "renamed" || upd.Body["secret_set"] != true || upd.Body["url_host"] != made.Body["url_host"] || len(upd.Body["kinds"].([]any)) != 0 {
		t.Errorf("update: %s", upd.Raw)
	}
	h.want(h.do("POST", path+"/test", nil), 200)
	mu.Lock()
	if len(bodies) != 2 || !notify.Verify(secret, []byte(bodies[1]), sigs[1]) {
		t.Error("the secret did not survive a partial update")
	}
	mu.Unlock()
	rot := h.want(h.do("PATCH", path, M{"generate_secret": true}), 200)
	if s, _ := rot.Body["secret"].(string); len(s) != 64 || s == secret {
		t.Errorf("rotated secret: %s", rot.Raw)
	}

	// The delivery log: empty, and its filter is validated.
	log := h.want(h.do("GET", path+"/deliveries", nil), 200)
	if log.Body["total"] != float64(0) || log.Body["items"] == nil {
		t.Errorf("deliveries: %s", log.Raw)
	}
	if r := h.do("GET", path+"/deliveries?status=lost", nil); r.Status != 422 {
		t.Errorf("unknown status: %d", r.Status)
	}
	if r := h.do("GET", "/webhooks/999/deliveries", nil); r.Status != 404 {
		t.Errorf("deliveries of an unknown webhook: %d", r.Status)
	}
	// The job is on the schedule while a webhook is on.
	plan, err := h.rt.Schedules(h.ctx)
	h.must(err)
	found := false
	for _, sc := range plan {
		found = found || sc.Kind == app.KindWebhooks
	}
	if !found {
		t.Error("the webhooks job is not scheduled")
	}

	h.want(h.do("DELETE", path, nil), 204)
	if r := h.do("DELETE", path, nil); r.Status != 404 {
		t.Errorf("deleting twice: %d", r.Status)
	}
	events := h.want(h.do("GET", "/events?kind=webhook.changed&limit=50", nil), 200)
	if events.Body["total"] != float64(5) || strings.Contains(string(events.Raw), token) || strings.Contains(string(events.Raw), secret) || strings.Contains(string(events.Raw), generated) {
		t.Errorf("webhook events: %s", events.Raw)
	}
	if strings.Contains(h.logs.String(), token) || strings.Contains(h.logs.String(), secret) || strings.Contains(h.logs.String(), generated) {
		t.Error("the server log holds a webhook URL or secret")
	}
}

// TestNotificationServicesThroughTheAPI creates one webhook of each push
// service against the fake receiver, sends each a test message, and checks
// that the secret, the recipient and the URL never come back.
func TestNotificationServicesThroughTheAPI(t *testing.T) {
	fake := testfakes.NewPushReceiver()
	t.Cleanup(fake.Close)
	h := newHarness(t, harnessOptions{appOptions: func(o *app.Options) {
		o.TuneWebhooks = func(c *netguard.Client) { c.HTTP = fake.Server.Client() }
	}})
	h.setupAndLogin()

	kinds := h.want(h.do("GET", "/webhooks/kinds", nil), 200)
	if svc, _ := kinds.Body["services"].([]any); len(svc) != 7 {
		t.Fatalf("services: %s", kinds.Raw)
	}
	// Pushover and Telegram fill in the public address.
	def := h.want(h.do("POST", "/webhooks", M{"name": "tg-default", "format": "telegram", "secret": fake.TelegramToken, "recipient": fake.TelegramChat}), 201)
	if def.Body["url_host"] != "api.telegram.org" || def.Body["recipient_set"] != true {
		t.Errorf("telegram default: %s", def.Raw)
	}
	for _, bad := range []M{
		{"name": "x", "format": "gotify", "url": fake.URL() + "/gotify"},
		{"name": "x", "format": "pushover", "secret": fake.PushoverToken},
		{"name": "x", "format": "ntfy", "url": fake.URL() + "/ntfy/kura", "priority": 9},
		{"name": "x", "format": "discord", "url": fake.URL(), "priority": 1},
	} {
		if r := h.do("POST", "/webhooks", bad); r.Status != 422 {
			t.Errorf("%v: %d %s", bad, r.Status, r.Raw)
		}
	}
	secrets := []string{fake.NtfyToken, fake.GotifyToken, fake.PushoverToken, fake.PushoverUser, fake.TelegramToken, fake.TelegramChat}
	for _, in := range []M{
		{"name": "ntfy", "format": "ntfy", "url": fake.URL() + "/ntfy/kura-topic", "secret": fake.NtfyToken, "priority": 4},
		{"name": "gotify", "format": "gotify", "url": fake.URL() + "/gotify", "secret": fake.GotifyToken},
		{"name": "pushover", "format": "pushover", "url": fake.URL(), "secret": fake.PushoverToken, "recipient": fake.PushoverUser},
		{"name": "telegram", "format": "telegram", "url": fake.URL(), "secret": fake.TelegramToken, "recipient": fake.TelegramChat},
		{"name": "apprise", "format": "apprise", "url": fake.URL() + "/notify/" + fake.AppriseKey},
	} {
		made := h.want(h.do("POST", "/webhooks", in), 201)
		assertRequired(t, "Webhook", made.Body)
		for _, s := range secrets {
			if strings.Contains(string(made.Raw), s) {
				t.Errorf("%s: the answer holds a secret: %s", in["name"], made.Raw)
			}
		}
		res := h.want(h.do("POST", fmt.Sprintf("/webhooks/%v/test", made.Body["id"]), nil), 200)
		if res.Body["ok"] != true {
			t.Errorf("%s: test: %s", in["name"], res.Raw)
		}
	}
	got := fake.Received()
	if len(got) != 5 {
		t.Fatalf("received %d messages", len(got))
	}
	for i, svc := range []string{"ntfy", "gotify", "pushover", "telegram", "apprise"} {
		if got[i].Service != svc || !strings.Contains(got[i].Raw, "This is a test message from Kura.") {
			t.Errorf("message %d: %s %s", i, got[i].Service, got[i].Raw)
		}
	}
	// An absent priority is kept, null goes back to the service's default.
	for _, it := range items(h.want(h.do("GET", "/webhooks", nil), 200)) {
		if it["name"] != "ntfy" {
			continue
		}
		path := fmt.Sprintf("/webhooks/%v", it["id"])
		if r := h.want(h.do("PATCH", path, M{"name": "ntfy"}), 200); r.Body["priority"] != 4.0 {
			t.Errorf("priority after an update without one: %s", r.Raw)
		}
		if r := h.want(h.do("PATCH", path, M{"priority": nil}), 200); r.Body["priority"] != nil {
			t.Errorf("priority after null: %s", r.Raw)
		}
	}
	// Naming the format a webhook already has, as the form does, keeps its
	// own URL; only a changed format takes the public address.
	for _, it := range items(h.want(h.do("GET", "/webhooks", nil), 200)) {
		if it["name"] != "pushover" {
			continue
		}
		path := fmt.Sprintf("/webhooks/%v", it["id"])
		if r := h.want(h.do("PATCH", path, M{"format": "pushover"}), 200); r.Body["url_host"] != it["url_host"] {
			t.Errorf("URL after an update with the same format: %s", r.Raw)
		}
		if r := h.want(h.do("PATCH", path, M{"format": "telegram", "secret": fake.TelegramToken, "recipient": fake.TelegramChat}), 200); r.Body["url_host"] != "api.telegram.org" {
			t.Errorf("URL after a change of format: %s", r.Raw)
		}
	}
	// A changed format forgets the secret: a Gotify token is no Pushover
	// token.
	list := h.want(h.do("GET", "/webhooks", nil), 200)
	gotifyID := 0.0
	for _, it := range items(list) {
		if it["name"] == "gotify" {
			gotifyID = it["id"].(float64)
		}
	}
	if r := h.do("PATCH", fmt.Sprintf("/webhooks/%v", gotifyID), M{"format": "pushover"}); r.Status != 422 {
		t.Errorf("format change without secrets: %d %s", r.Status, r.Raw)
	}
	for _, s := range secrets {
		if strings.Contains(string(list.Raw), s) {
			t.Errorf("the list holds a secret")
		}
	}
	// No event holds a secret either.
	ev := h.want(h.do("GET", "/events?kind=webhook.changed&limit=50", nil), 200)
	for _, s := range secrets {
		if strings.Contains(string(ev.Raw), s) {
			t.Errorf("an event holds a secret")
		}
	}
}
