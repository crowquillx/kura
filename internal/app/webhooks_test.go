package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/notify"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/storetest"
)

// received is one request a fake receiver got.
type received struct {
	path   string
	header http.Header
	body   []byte
}

// receiver is a fake webhook receiver. answer decides the status of each
// request; nil means 204.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	got    []received
	answer func(n int) (status int, retryAfter string)
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.got = append(r.got, received{path: req.URL.RequestURI(), header: req.Header.Clone(), body: body})
		n, answer := len(r.got), r.answer
		r.mu.Unlock()
		status := http.StatusNoContent
		if answer != nil {
			var after string
			if status, after = answer(n); after != "" {
				w.Header().Set("Retry-After", after)
			}
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) requests() []received {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]received(nil), r.got...)
}

type hookRig struct {
	t   *testing.T
	a   *App
	ctx context.Context
	now time.Time
	rx  *receiver
}

func newHookRig(t *testing.T) *hookRig {
	t.Helper()
	h := &hookRig{t: t, ctx: context.Background(), now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), rx: newReceiver(t)}
	a, err := Open(h.ctx, Options{DataDir: storetest.Dir(t), TuneWebhooks: func(c *netguard.Client) { c.HTTP = h.rx.Client() }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	a.Store.Clock = func() time.Time { return h.now }
	h.a = a
	return h
}

func (h *hookRig) must(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *hookRig) emit(kind string, payload map[string]any) {
	h.t.Helper()
	h.must(h.a.Store.Emit(h.ctx, h.a.Store.Q(), kind, payload))
}

// run is one pass of the job: read the log, send what is due.
func (h *hookRig) run() WebhooksJobResult {
	h.t.Helper()
	var res WebhooksJobResult
	h.must(h.a.DispatchWebhooks(h.ctx, &res))
	h.must(h.a.DeliverWebhooks(h.ctx, &res, nil))
	return res
}

func (h *hookRig) save(id int64, in WebhookInput) Webhook {
	h.t.Helper()
	w, err := h.a.SaveWebhook(h.ctx, id, in)
	h.must(err)
	return w
}

func ptr[T any](v T) *T { return &v }

func message(t *testing.T, r received) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.body, &m); err != nil {
		t.Fatalf("body %q: %v", r.body, err)
	}
	return m
}

// TestWebhookDelivery: a signed, versioned message per event; a burst for
// one anime becomes one message with a count; another anime and another
// kind are messages of their own; nothing is sent before the window closes.
func TestWebhookDelivery(t *testing.T) {
	h := newHookRig(t)
	const secret = "a-shared-secret-of-enough-length"
	// History before the webhook exists is not the webhook's.
	h.emit("acquisition.transition", map[string]any{"acquisition_id": 1, "aid": 5, "to": "failed", "title": "old"})
	w := h.save(0, WebhookInput{Name: ptr("receiver"), URL: ptr(h.rx.URL + "/hook?token=url-token"), Secret: ptr(secret)})
	if w.Secret != "" || !w.SecretSet || !w.URLSet || w.Format != notify.FormatGeneric || !w.Enabled || strings.Contains(w.URLHost, "token") {
		t.Fatalf("webhook: %+v", w)
	}
	// Stored sealed: neither the URL nor the secret is in the database in
	// clear.
	row, err := h.a.Store.Q().GetWebhook(h.ctx, w.ID)
	h.must(err)
	if strings.Contains(row.Url, "url-token") || strings.Contains(row.Url, "http") || strings.Contains(row.Secret, secret) || row.Url == "" || row.Secret == "" {
		t.Fatalf("stored webhook: %+v", row)
	}
	dump, err := h.a.Store.Dump(h.ctx, "webhooks", "events")
	h.must(err)
	if strings.Contains(dump, "url-token") || strings.Contains(dump, secret) {
		t.Fatal("the database or the event log holds the URL or the secret in clear")
	}

	// A burst: three publishes for anime 239 within 30 s, one for 240.
	entry := func(aid int, path string) {
		h.emit("library.entry_changed", map[string]any{"presentation": "anime", "aid": aid, "title": "Show", "created": 1, "retargeted": 0, "moved": 0,
			"paths": []string{path}, "created_paths": []string{path}, "retargeted_paths": []string{},
			"target": "/mnt/remote/__all__/secret.mkv", "download_url": "https://indexer.example/?apikey=K"})
	}
	entry(239, "Show/Season 01/Show - S01E01.mkv")
	h.now = h.now.Add(10 * time.Second)
	entry(239, "Show/Season 01/Show - S01E02.mkv")
	entry(240, "Other/Season 01/Other - S01E01.mkv")
	if res := h.run(); res.Events != 4 || res.Queued != 4 || res.Merged != 2 || res.Delivered != 0 {
		// 239: entry_changed + episode.available, the second event merged
		// into both; 240: the same two kinds.
		t.Fatalf("first pass: %+v", res)
	}
	if n := len(h.rx.requests()); n != 0 {
		t.Fatalf("%d messages left before the window closed", n)
	}
	h.now = h.now.Add(15 * time.Second) // 25 s after the first event
	entry(239, "Show/Season 01/Show - S01E03.mkv")
	if res := h.run(); res.Merged != 2 || res.Queued != 0 || res.Delivered != 0 {
		t.Fatalf("second pass: %+v", res)
	}
	h.now = h.now.Add(6 * time.Second) // 31 s: the window of 239 is closed, 240's (opened at 10 s) is not
	if res := h.run(); res.Delivered != 2 {
		t.Fatalf("third pass: %+v", res)
	}
	h.now = h.now.Add(10 * time.Second)
	if res := h.run(); res.Delivered != 2 {
		t.Fatalf("fourth pass: %+v", res)
	}
	reqs := h.rx.requests()
	if len(reqs) != 4 {
		t.Fatalf("messages: %d", len(reqs))
	}
	byKey := map[string]map[string]any{}
	for _, r := range reqs {
		// Every message is signed over its raw body and carries its
		// idempotency key.
		if !notify.Verify(secret, r.body, r.header.Get(notify.SignatureHeader)) {
			t.Errorf("signature of %s does not verify", r.body)
		}
		m := message(t, r)
		if m["version"] != "v1" || r.header.Get("Idempotency-Key") == "" || r.header.Get("Idempotency-Key") != jsonNumber(m["id"]) || r.header.Get("X-Kura-Event") != m["kind"] ||
			r.path != "/hook?token=url-token" || m["timestamp"] == "" {
			t.Errorf("message: %s %v", r.body, r.header)
		}
		for _, leak := range []string{"/mnt/", "secret.mkv", "apikey", "indexer.example", "url-token", secret} {
			if strings.Contains(string(r.body), leak) {
				t.Errorf("the message carries %q: %s", leak, r.body)
			}
		}
		data := m["data"].(map[string]any)
		byKey[m["kind"].(string)+"/"+jsonNumber(data["aid"])] = m
	}
	burst := byKey["episode.available/239"]
	if burst == nil || burst["count"] != 3.0 || burst["data"].(map[string]any)["episodes"] != 3.0 || len(burst["data"].(map[string]any)["paths"].([]any)) != 3 ||
		burst["id"].(float64) >= burst["last_event_id"].(float64) || burst["timestamp"] != "2026-12-01T10:00:00.000Z" {
		t.Errorf("the burst for anime 239: %v", burst)
	}
	if m := byKey["library.entry_changed/239"]; m == nil || m["count"] != 3.0 || m["data"].(map[string]any)["created"] != 3.0 {
		t.Errorf("entry_changed for 239: %v", m)
	}
	if m := byKey["episode.available/240"]; m == nil || m["count"] != 1.0 || m["id"] != m["last_event_id"] {
		t.Errorf("the single event for anime 240: %v", m)
	}

	// An event after the window is a new message.
	entry(239, "Show/Season 01/Show - S01E04.mkv")
	if res := h.run(); res.Queued != 2 || res.Merged != 0 {
		t.Fatalf("after the window: %+v", res)
	}
	// The log lists them, newest first, with their state.
	rows, total, err := h.a.WebhookDeliveries(h.ctx, w.ID, "", 50, 0)
	h.must(err)
	if total != 6 || rows[0].Status != "pending" || rows[0].NextAttemptAt == nil || rows[5].Status != "delivered" || rows[5].Attempts != 1 || rows[5].HTTPStatus != 204 || rows[5].DeliveredAt == nil {
		t.Errorf("delivery log: %d rows, first %+v, last %+v", total, rows[0], rows[5])
	}
	if got, _, _ := h.a.WebhookDeliveries(h.ctx, w.ID, "delivered", 50, 0); len(got) != 4 {
		t.Errorf("delivered rows: %d", len(got))
	}
}

func jsonNumber(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// TestWebhookRetry: a failing receiver is tried again with a growing wait,
// the idempotency key and the body stay the same, Retry-After is honoured,
// a refusal ends the message, and the attempts are bounded.
func TestWebhookRetry(t *testing.T) {
	h := newHookRig(t)
	h.rx.answer = func(n int) (int, string) {
		switch n {
		case 1:
			return 500, ""
		case 2:
			return 429, "300"
		}
		return 200, ""
	}
	w := h.save(0, WebhookInput{Name: ptr("flaky"), URL: ptr(h.rx.URL), Kinds: ptr([]string{notify.KindAcquisitionFailed})})
	if len(w.Secret) != 64 {
		t.Fatalf("a generic webhook without a secret gets a generated one, shown once: %+v", w)
	}
	if again, _ := h.a.GetWebhook(h.ctx, w.ID); again.Secret != "" || !again.SecretSet {
		t.Errorf("the secret is shown again: %+v", again)
	}
	fail := func(aid int) {
		h.emit("acquisition.transition", map[string]any{"acquisition_id": aid, "aid": aid, "from": "searching", "to": "failed", "cause": "no_candidates", "title": "Show - 01"})
	}
	fail(239)
	// A kind the filter does not hold makes no message.
	h.emit("ownership.conflict", map[string]any{"aid": 239, "title": "Show", "root": "second"})
	if res := h.run(); res.Queued != 1 {
		t.Fatalf("queued: %+v", res)
	}
	h.now = h.now.Add(31 * time.Second)
	if res := h.run(); res.Retrying != 1 || res.Delivered != 0 {
		t.Fatalf("first attempt: %+v", res)
	}
	// Not before the back-off of 30 s.
	h.now = h.now.Add(29 * time.Second)
	if res := h.run(); res.Retrying+res.Delivered+res.Failed != 0 {
		t.Fatalf("an attempt inside the back-off: %+v", res)
	}
	h.now = h.now.Add(2 * time.Second)
	if res := h.run(); res.Retrying != 1 {
		t.Fatalf("second attempt: %+v", res)
	}
	rows, _, _ := h.a.WebhookDeliveries(h.ctx, w.ID, "", 10, 0)
	if rows[0].Attempts != 2 || rows[0].HTTPStatus != 429 || rows[0].Status != "pending" || !strings.Contains(rows[0].LastError, "429") || strings.Contains(rows[0].LastError, "127.0.0.1") {
		t.Fatalf("after two failures: %+v", rows[0])
	}
	// The receiver asked for five minutes; the computed wait was one.
	h.now = h.now.Add(4 * time.Minute)
	if res := h.run(); res.Retrying+res.Delivered != 0 {
		t.Fatalf("an attempt before Retry-After: %+v", res)
	}
	h.now = h.now.Add(61 * time.Second)
	if res := h.run(); res.Delivered != 1 {
		t.Fatalf("third attempt: %+v", res)
	}
	reqs := h.rx.requests()
	if len(reqs) != 3 || string(reqs[0].body) != string(reqs[2].body) || reqs[0].header.Get("Idempotency-Key") != reqs[2].header.Get("Idempotency-Key") ||
		reqs[0].header.Get(notify.SignatureHeader) != reqs[2].header.Get(notify.SignatureHeader) || !notify.Verify(w.Secret, reqs[2].body, reqs[2].header.Get(notify.SignatureHeader)) {
		t.Fatalf("the retries differ from the first attempt: %d requests", len(reqs))
	}

	// A refusal (410 Gone) is final at once.
	h.rx.answer = func(int) (int, string) { return 410, "" }
	fail(240)
	h.run()
	h.now = h.now.Add(31 * time.Second)
	if res := h.run(); res.Failed != 1 || res.Retrying != 0 {
		t.Fatalf("a refusal: %+v", res)
	}
	// A receiver that never recovers: notify.MaxAttempts and no more.
	h.rx.answer = func(int) (int, string) { return 503, "" }
	fail(241)
	h.run()
	before := len(h.rx.requests())
	failed := 0
	for i := 0; i < notify.MaxAttempts+4; i++ {
		h.now = h.now.Add(2 * time.Hour)
		failed += h.run().Failed
	}
	if got := len(h.rx.requests()) - before; got != notify.MaxAttempts || failed != 1 {
		t.Fatalf("attempts at a dead receiver: %d, failed %d", got, failed)
	}
	rows, _, _ = h.a.WebhookDeliveries(h.ctx, w.ID, "failed", 10, 0)
	if len(rows) != 2 || rows[0].Attempts != notify.MaxAttempts || rows[1].Attempts != 1 || rows[1].HTTPStatus != 410 || rows[0].NextAttemptAt != nil {
		t.Fatalf("failed rows: %+v", rows)
	}
}

// TestWebhookSettings: validation, write-only values, Discord, switching
// off and on, the test message, deletion and retention.
func TestWebhookSettings(t *testing.T) {
	h := newHookRig(t)
	var bad *ErrInvalidWebhook
	for name, in := range map[string]WebhookInput{
		"name":   {URL: ptr(h.rx.URL)},
		"url":    {Name: ptr("x"), URL: ptr("ftp://example.org/x")},
		"format": {Name: ptr("x"), URL: ptr(h.rx.URL), Format: ptr("slack")},
		"secret": {Name: ptr("x"), URL: ptr(h.rx.URL), Secret: ptr("short")},
		"kinds":  {Name: ptr("x"), URL: ptr(h.rx.URL), Kinds: ptr([]string{"settings.changed"})},
	} {
		if _, err := h.a.SaveWebhook(h.ctx, 0, in); !errors.As(err, &bad) || bad.Fields[name] == "" {
			t.Errorf("invalid %s: %v", name, err)
		} else if strings.Contains(bad.Fields[name], "example.org") {
			t.Errorf("the error quotes the URL: %v", bad.Fields)
		}
	}
	d := h.save(0, WebhookInput{Name: ptr("discord"), URL: ptr(h.rx.URL + "/api/webhooks/1/discord-token"), Format: ptr(notify.FormatDiscord), Secret: ptr("ignored-ignored-ignored")})
	if d.SecretSet || d.Secret != "" {
		t.Errorf("a Discord webhook has a secret: %+v", d)
	}
	if _, err := h.a.SaveWebhook(h.ctx, 0, WebhookInput{Name: ptr("discord"), URL: ptr(h.rx.URL)}); !errors.As(err, &bad) || bad.Fields["name"] == "" {
		t.Errorf("a second webhook of the same name: %v", err)
	}
	// The test message goes out at once, as an embed, and is not logged.
	res, err := h.a.TestWebhook(h.ctx, d.ID)
	h.must(err)
	reqs := h.rx.requests()
	if !res.OK || res.HTTPStatus != 204 || len(reqs) != 1 || reqs[0].path != "/api/webhooks/1/discord-token" || !strings.Contains(string(reqs[0].body), "Test message") ||
		reqs[0].header.Get(notify.SignatureHeader) != "" {
		t.Fatalf("test message: %+v, %d requests", res, len(reqs))
	}
	h.rx.answer = func(int) (int, string) { return 404, "" }
	if res, _ := h.a.TestWebhook(h.ctx, d.ID); res.OK || res.HTTPStatus != 404 || res.Error == "" || strings.Contains(res.Error, "discord-token") {
		t.Errorf("a refused test: %+v", res)
	}
	h.rx.answer = nil
	if _, total, _ := h.a.WebhookDeliveries(h.ctx, d.ID, "", 10, 0); total != 0 {
		t.Errorf("a test message is in the delivery log")
	}
	if _, err := h.a.TestWebhook(h.ctx, 999); !errors.Is(err, ErrNoSuchWebhook) {
		t.Errorf("test of an unknown webhook: %v", err)
	}

	// Discord gets a compact embed without paths outside the library.
	h.emit("ownership.conflict", map[string]any{"aid": 239, "title": "Show", "root": "second", "show_folder": "Show (2002)", "relation": "sequel", "path": "/srv/second/Show (2002)"})
	h.run()
	h.now = h.now.Add(31 * time.Second)
	if res := h.run(); res.Delivered != 1 {
		t.Fatalf("discord delivery: %+v", res)
	}
	last := h.rx.requests()[2]
	if !strings.Contains(string(last.body), `"title":"Ownership conflict"`) || !strings.Contains(string(last.body), "Show (2002)") || strings.Contains(string(last.body), "/srv/") ||
		last.header.Get("Idempotency-Key") != "" {
		t.Errorf("discord message: %s", last.body)
	}

	// Switched off: events pass by. Switched on again: only what follows.
	h.save(d.ID, WebhookInput{Enabled: ptr(false)})
	if len(h.a.webhookSchedules(h.ctx)) != 0 {
		t.Error("the job is scheduled with no webhook on and nothing pending")
	}
	h.emit("ownership.conflict", map[string]any{"aid": 240, "title": "While off"})
	on := h.save(d.ID, WebhookInput{Enabled: ptr(true), Name: ptr("discord renamed")})
	if on.Name != "discord renamed" || on.URLHost != d.URLHost || !on.URLSet {
		t.Errorf("an update without a URL keeps the stored one: %+v", on)
	}
	if len(h.a.webhookSchedules(h.ctx)) != 1 {
		t.Error("the job is not scheduled while a webhook is on")
	}
	h.emit("ownership.conflict", map[string]any{"aid": 241, "title": "After"})
	h.run()
	h.now = h.now.Add(31 * time.Second)
	h.run()
	reqs = h.rx.requests()
	if len(reqs) != 4 || !strings.Contains(string(reqs[3].body), "After") || strings.Contains(string(reqs[3].body), "While off") {
		t.Fatalf("after switching on again: %d requests, last %s", len(reqs), reqs[len(reqs)-1].body)
	}
	// A message still waiting when its webhook is switched off is ended,
	// not sent.
	h.emit("ownership.conflict", map[string]any{"aid": 242, "title": "Pending"})
	h.run()
	h.save(d.ID, WebhookInput{Enabled: ptr(false)})
	h.now = h.now.Add(31 * time.Second)
	if res := h.run(); res.Failed != 1 || len(h.rx.requests()) != 4 {
		t.Errorf("a pending message of a webhook switched off: %+v", res)
	}

	// Retention removes settled rows with the events, and deleting a
	// webhook removes its log.
	h.must(h.a.Store.SetSetting(h.ctx, SettingRetentionEvents, 1))
	h.now = h.now.Add(72 * time.Hour)
	n, err := h.a.Store.Q().PruneWebhookDeliveries(h.ctx, store.FormatTime(h.now.Add(-24*time.Hour)))
	h.must(err)
	if n != 3 {
		t.Errorf("pruned delivery rows: %d", n)
	}
	h.must(h.a.DeleteWebhook(h.ctx, d.ID))
	if err := h.a.DeleteWebhook(h.ctx, d.ID); !errors.Is(err, ErrNoSuchWebhook) {
		t.Errorf("deleting twice: %v", err)
	}
	// No event of any of this holds a URL or a secret.
	dump, err := h.a.Store.Dump(h.ctx, "events")
	h.must(err)
	if strings.Contains(dump, "discord-token") || strings.Contains(dump, h.rx.URL) {
		t.Error("the event log holds a webhook URL")
	}
}
