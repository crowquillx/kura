package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/notify"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// KindWebhooks is the job that turns new events into webhook messages and
// sends the messages that are due.
const KindWebhooks = "webhooks"

const (
	// UseWebhookURL and UseWebhookSecret bind the sealed values of a
	// webhook to what they are for.
	UseWebhookURL       = "webhook.url"
	UseWebhookSecret    = "webhook.secret"
	UseWebhookRecipient = "webhook.recipient"

	// settingWebhookCursor is the ID of the last event the dispatcher
	// read.
	settingWebhookCursor = "webhooks.cursor"

	// WebhookWindow is the coalescing window: events of one kind about
	// one subject that arrive within it become one message, which is sent
	// when the window closes.
	WebhookWindow = 30 * time.Second
	// WebhooksInterval is how often the job runs while a webhook is on.
	WebhooksInterval = 15 * time.Second
	// webhookTimeout bounds one attempt.
	webhookTimeout = 15 * time.Second
	// webhookEventBatch and webhookSendBatch bound one run.
	webhookEventBatch = 2000
	webhookSendBatch  = 50
	// webhookMinSecret is the least length of a generic webhook's secret.
	webhookMinSecret = 16
)

// Webhook is a webhook, or a notification service, as the API shows it:
// neither the URL, nor the secret, nor the recipient, only the host and
// whether the others are set.
type Webhook struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Format       string   `json:"format"`
	Enabled      bool     `json:"enabled"`
	Kinds        []string `json:"kinds"`
	URLHost      string   `json:"url_host"`
	URLSet       bool     `json:"url_set"`
	SecretSet    bool     `json:"secret_set"`
	RecipientSet bool     `json:"recipient_set"`
	// Priority is the format's priority option; nil is its default.
	Priority  *int   `json:"priority"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// Secret is set once, in the answer to the request that generated it.
	Secret string `json:"secret,omitempty"`
}

// WebhookInput is a create or an update. A nil field keeps what is stored.
type WebhookInput struct {
	Name    *string   `json:"name"`
	URL     *string   `json:"url"`
	Secret  *string   `json:"secret"`
	Format  *string   `json:"format"`
	Enabled *bool     `json:"enabled"`
	Kinds   *[]string `json:"kinds"`
	// Recipient is the Pushover user or group key, or the Telegram chat.
	Recipient *string `json:"recipient"`
	// Priority sets the priority option of ntfy, Gotify and Pushover.
	Priority PriorityInput `json:"priority"`
	// GenerateSecret replaces the secret by a random one, which the
	// answer carries once.
	GenerateSecret bool `json:"generate_secret"`
}

// PriorityInput tells an absent priority, which keeps what is stored, from
// null, which goes back to the service's default.
type PriorityInput struct {
	Set   bool
	Value *int
}

// UnmarshalJSON is called only when the field is present, also for null.
func (p *PriorityInput) UnmarshalJSON(b []byte) error {
	p.Set = true
	return json.Unmarshal(b, &p.Value)
}

// ErrInvalidWebhook carries the invalid fields of a webhook.
type ErrInvalidWebhook struct{ Fields map[string]string }

func (e *ErrInvalidWebhook) Error() string { return "the webhook is not valid" }

// ErrNoSuchWebhook reports an unknown webhook ID.
var ErrNoSuchWebhook = errors.New("no such webhook")

// webhookOptions is the stored options object.
type webhookOptions struct {
	Priority *int `json:"priority,omitempty"`
}

func optionsOf(w db.Webhook) webhookOptions {
	var o webhookOptions
	_ = json.Unmarshal([]byte(w.Options), &o)
	return o
}

func webhookView(w db.Webhook) Webhook {
	out := Webhook{ID: w.ID, Name: w.Name, Format: w.Format, Enabled: w.Enabled != 0, Kinds: []string{}, URLHost: w.UrlHost, URLSet: w.Url != "",
		SecretSet: w.Secret != "", RecipientSet: w.Recipient != "", Priority: optionsOf(w).Priority, CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt}
	_ = json.Unmarshal([]byte(w.Kinds), &out.Kinds)
	if out.Kinds == nil {
		out.Kinds = []string{}
	}
	return out
}

// Webhooks lists the webhooks.
func (a *App) Webhooks(ctx context.Context) ([]Webhook, error) {
	rows, err := a.Store.Q().ListWebhooks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Webhook, 0, len(rows))
	for _, r := range rows {
		out = append(out, webhookView(r))
	}
	return out, nil
}

// GetWebhook returns one webhook.
func (a *App) GetWebhook(ctx context.Context, id int64) (Webhook, error) {
	r, err := a.Store.Q().GetWebhook(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Webhook{}, ErrNoSuchWebhook
	}
	return webhookView(r), err
}

func newWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// SaveWebhook creates a webhook (id 0) or changes one. The URL, the secret
// and the recipient are stored sealed. A generic webhook must have a
// secret, because its messages are signed; one is generated when none is
// given, and then returned once. A push service is checked against its
// format (notify.CheckTarget); changing the format of a webhook forgets
// its secret and recipient unless new ones are given, and a service with a
// public address (Pushover, Telegram) gets that address when none is
// given.
func (a *App) SaveWebhook(ctx context.Context, id int64, in WebhookInput) (Webhook, error) {
	q := a.Store.Q()
	var cur db.Webhook
	if id != 0 {
		var err error
		if cur, err = q.GetWebhook(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return Webhook{}, ErrNoSuchWebhook
		} else if err != nil {
			return Webhook{}, err
		}
	} else {
		cur = db.Webhook{Format: notify.FormatGeneric, Enabled: 1, Kinds: "[]", Options: "{}"}
	}
	bad := map[string]string{}
	url, secret := a.OpenSecret(UseWebhookURL, cur.Url), a.OpenSecret(UseWebhookSecret, cur.Secret)
	recipient := a.OpenSecret(UseWebhookRecipient, cur.Recipient)
	opts := optionsOf(cur)
	if in.Name != nil {
		cur.Name = strings.TrimSpace(*in.Name)
	}
	if cur.Name == "" || utf8.RuneCountInString(cur.Name) > 100 {
		bad["name"] = "1 to 100 characters"
	}
	formatChanged := id != 0 && in.Format != nil && *in.Format != cur.Format
	if formatChanged {
		// A secret or a recipient means something else to another
		// service; neither is carried over.
		secret, recipient, opts.Priority = "", "", nil
	}
	if in.Format != nil {
		cur.Format = *in.Format
	}
	spec, known := notify.SpecOf(cur.Format)
	if !known {
		bad["format"] = "one of " + strings.Join(notify.Formats(), ", ")
	}
	if in.URL != nil && *in.URL != "" {
		url = strings.TrimSpace(*in.URL)
	} else if spec.URL == notify.Defaulted && (url == "" || (formatChanged && in.URL == nil)) {
		url = spec.DefaultURL
	}
	host, err := notify.CheckURL(url)
	if err != nil {
		bad["url"] = err.Error()
	}
	if in.Recipient != nil {
		recipient = strings.TrimSpace(*in.Recipient)
	}
	if in.Priority.Set {
		opts.Priority = in.Priority.Value
	}
	generated := ""
	switch {
	case in.GenerateSecret || (cur.Format == notify.FormatGeneric && secret == "" && (in.Secret == nil || *in.Secret == "")):
		if in.Secret != nil && *in.Secret != "" {
			bad["secret"] = "cannot be combined with generate_secret"
		} else if cur.Format == notify.FormatGeneric {
			if generated, err = newWebhookSecret(); err != nil {
				return Webhook{}, err
			}
			secret = generated
		}
	case in.Secret != nil && *in.Secret != "":
		secret = *in.Secret
	}
	if cur.Format == notify.FormatGeneric && (len(secret) < webhookMinSecret || len(secret) > 256) {
		bad["secret"] = fmt.Sprintf("%d to 256 characters; a generic webhook signs every message", webhookMinSecret)
	}
	if spec.Secret == notify.Unused {
		// A Discord webhook is authenticated by its URL; a secret would
		// sign nothing.
		secret = ""
	}
	if spec.Recipient == notify.Unused {
		recipient = ""
	}
	if known && cur.Format != notify.FormatGeneric && cur.Format != notify.FormatDiscord {
		for field, msg := range notify.CheckTarget(notify.Target{Format: cur.Format, URL: url, Secret: secret, Recipient: recipient, Priority: opts.Priority}) {
			if _, ok := bad[field]; !ok {
				bad[field] = msg
			}
		}
	} else if in.Priority.Value != nil {
		bad["priority"] = "this format has no priority"
	}
	if in.Kinds != nil {
		seen := map[string]bool{}
		kinds := []string{}
		for _, k := range *in.Kinds {
			if !notify.ValidKind(k) {
				bad["kinds"] = fmt.Sprintf("%q is not a kind of message", k)
			} else if !seen[k] {
				kinds, seen[k] = append(kinds, k), true
			}
		}
		sort.Strings(kinds)
		b, _ := json.Marshal(kinds)
		cur.Kinds = string(b)
	}
	wasEnabled := cur.Enabled != 0 && id != 0
	if in.Enabled != nil {
		cur.Enabled = 0
		if *in.Enabled {
			cur.Enabled = 1
		}
	}
	if len(bad) > 0 {
		return Webhook{}, &ErrInvalidWebhook{Fields: bad}
	}
	if cur.Url, err = a.SealSecret(UseWebhookURL, url); err != nil {
		return Webhook{}, err
	}
	if cur.Secret, err = a.SealSecret(UseWebhookSecret, secret); err != nil {
		return Webhook{}, err
	}
	if cur.Recipient, err = a.SealSecret(UseWebhookRecipient, recipient); err != nil {
		return Webhook{}, err
	}
	ob, _ := json.Marshal(opts)
	cur.Options = string(ob)
	cur.UrlHost = host
	now := a.Store.Now()
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		if cur.Enabled != 0 && !wasEnabled {
			// A webhook gets what happens from now on, not the history.
			head, err := q.MaxEventID(ctx)
			if err != nil {
				return err
			}
			cur.SinceEventID = head
			// While no webhook was on, nobody read the log: the reader
			// starts here too instead of walking through the past.
			if on, err := q.CountEnabledWebhooks(ctx); err != nil {
				return err
			} else if on == 0 {
				b, _ := json.Marshal(head)
				if err := q.UpsertSetting(ctx, db.UpsertSettingParams{Key: settingWebhookCursor, Value: string(b), UpdatedAt: now}); err != nil {
					return err
				}
			}
		}
		change := "updated"
		if id == 0 {
			change = "created"
			cur.CreatedAt = now
			nid, err := q.InsertWebhook(ctx, db.InsertWebhookParams{Name: cur.Name, Url: cur.Url, UrlHost: cur.UrlHost, Secret: cur.Secret, Recipient: cur.Recipient,
				Options: cur.Options, Format: cur.Format,
				Enabled: cur.Enabled, Kinds: cur.Kinds, SinceEventID: cur.SinceEventID, CreatedAt: now, UpdatedAt: now})
			if err != nil {
				return err
			}
			cur.ID = nid
		} else if err := q.UpdateWebhook(ctx, db.UpdateWebhookParams{Name: cur.Name, Url: cur.Url, UrlHost: cur.UrlHost, Secret: cur.Secret, Recipient: cur.Recipient,
			Options: cur.Options, Format: cur.Format,
			Enabled: cur.Enabled, Kinds: cur.Kinds, SinceEventID: cur.SinceEventID, UpdatedAt: now, ID: id}); err != nil {
			return err
		}
		cur.UpdatedAt = now
		return a.Store.Emit(ctx, q, "webhook.changed", map[string]any{"webhook_id": cur.ID, "name": cur.Name, "change": change, "format": cur.Format, "enabled": cur.Enabled != 0})
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Webhook{}, &ErrInvalidWebhook{Fields: map[string]string{"name": "another webhook has this name"}}
		}
		return Webhook{}, err
	}
	out := webhookView(cur)
	out.Secret = generated
	return out, nil
}

// DeleteWebhook removes a webhook and its delivery log.
func (a *App) DeleteWebhook(ctx context.Context, id int64) error {
	return a.Store.Tx(ctx, func(q *db.Queries) error {
		w, err := q.GetWebhook(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoSuchWebhook
		}
		if err != nil {
			return err
		}
		if _, err := q.DeleteWebhook(ctx, id); err != nil {
			return err
		}
		return a.Store.Emit(ctx, q, "webhook.changed", map[string]any{"webhook_id": id, "name": w.Name, "change": "deleted"})
	})
}

func (a *App) webhookSender(ctx context.Context) *notify.Sender {
	c := &netguard.Client{HTTP: netguard.NewHTTPClient(a.SettingBool(ctx, SettingAllowPrivate), webhookTimeout), UserAgent: "Kura-Webhook/1",
		Retries: -1, MaxBody: 64 << 10, Now: a.Store.Clock}
	if a.opts.TuneWebhooks != nil {
		a.opts.TuneWebhooks(c)
	}
	return &notify.Sender{HTTP: c}
}

func (a *App) webhookTarget(w db.Webhook) notify.Target {
	return notify.Target{Format: w.Format, URL: a.OpenSecret(UseWebhookURL, w.Url), Secret: a.OpenSecret(UseWebhookSecret, w.Secret),
		Recipient: a.OpenSecret(UseWebhookRecipient, w.Recipient), Priority: optionsOf(w).Priority}
}

// WebhookTestResult is the outcome of a test message.
type WebhookTestResult struct {
	OK         bool   `json:"ok"`
	HTTPStatus int    `json:"http_status"`
	Error      string `json:"error,omitempty"`
}

// TestWebhook sends one message of kind "test" to a webhook at once, as it
// would send any other: signed for a generic receiver, as an embed for
// Discord, as plain text to a push service. It is not written to the delivery log and is never retried.
func (a *App) TestWebhook(ctx context.Context, id int64) (WebhookTestResult, error) {
	w, err := a.Store.Q().GetWebhook(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return WebhookTestResult{}, ErrNoSuchWebhook
	}
	if err != nil {
		return WebhookTestResult{}, err
	}
	msg := notify.Message{ID: 0, Kind: notify.KindTest, Timestamp: a.Store.Now(), Count: 1,
		Data: map[string]any{"message": "This is a test message from Kura.", "webhook": w.Name}}
	out := a.webhookSender(ctx).Send(ctx, a.webhookTarget(w), msg, 0)
	res := WebhookTestResult{OK: out.Err == nil, HTTPStatus: out.Status}
	if out.Err != nil {
		res.Error = out.Err.Error()
	}
	return res, nil
}

// WebhooksJobResult is the stored result of one run of the webhooks job.
type WebhooksJobResult struct {
	Events    int   `json:"events_read"`
	Queued    int   `json:"messages_queued"`
	Merged    int   `json:"events_merged"`
	Delivered int   `json:"delivered"`
	Retrying  int   `json:"retrying"`
	Failed    int   `json:"failed"`
	Cursor    int64 `json:"cursor"`
}

func wantsKind(w db.Webhook, kind string) bool {
	var kinds []string
	if err := json.Unmarshal([]byte(w.Kinds), &kinds); err != nil || len(kinds) == 0 {
		return true
	}
	return slices.Contains(kinds, kind)
}

// DispatchWebhooks reads the events after the cursor and writes the
// messages they stand for into the delivery log, one row per webhook that
// wants the kind. An event of a burst that already has an unsent message
// is merged into that message instead. The cursor and the rows are written
// in one transaction, so an event is turned into messages exactly once.
func (a *App) DispatchWebhooks(ctx context.Context, res *WebhooksJobResult) error {
	for {
		var n int
		err := a.Store.Tx(ctx, func(q *db.Queries) error {
			hooks, err := q.ListWebhooks(ctx)
			if err != nil {
				return err
			}
			var cursor int64
			raw, err := q.GetSetting(ctx, settingWebhookCursor)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				// The first run: nothing before now is anybody's.
				if cursor, err = q.MaxEventID(ctx); err != nil {
					return err
				}
			case err != nil:
				return err
			default:
				if err := json.Unmarshal([]byte(raw), &cursor); err != nil {
					return fmt.Errorf("read the webhook cursor: %w", err)
				}
			}
			events, err := q.ListEventsAfter(ctx, db.ListEventsAfterParams{ID: cursor, Limit: webhookEventBatch})
			if err != nil {
				return err
			}
			n = len(events)
			now := a.Store.Now()
			for _, ev := range events {
				cursor = ev.ID
				notes := notify.FromEvent(ev.Kind, []byte(ev.Payload))
				if len(notes) == 0 {
					continue
				}
				ts, err := store.ParseTime(ev.Ts)
				if err != nil {
					ts = a.Store.Clock()
				}
				for _, w := range hooks {
					if w.Enabled == 0 || ev.ID <= w.SinceEventID {
						continue
					}
					for _, note := range notes {
						if !wantsKind(w, note.Kind) {
							continue
						}
						open, err := q.GetOpenWebhookDelivery(ctx, db.GetOpenWebhookDeliveryParams{WebhookID: w.ID, Kind: note.Kind, Subject: note.Subject, EventTs: ev.Ts})
						if err == nil {
							var data map[string]any
							_ = json.Unmarshal([]byte(open.Data), &data)
							b, err := json.Marshal(notify.Merge(data, note.Data))
							if err != nil {
								return err
							}
							if err := q.MergeWebhookDelivery(ctx, db.MergeWebhookDeliveryParams{Count: open.Count + 1, LastEventID: ev.ID, Data: string(b), UpdatedAt: now, ID: open.ID}); err != nil {
								return err
							}
							res.Merged++
							continue
						}
						if !errors.Is(err, sql.ErrNoRows) {
							return err
						}
						b, err := json.Marshal(note.Data)
						if err != nil {
							return err
						}
						end := store.FormatTime(ts.Add(WebhookWindow))
						if _, err := q.InsertWebhookDelivery(ctx, db.InsertWebhookDeliveryParams{WebhookID: w.ID, EventID: ev.ID, LastEventID: ev.ID, Kind: note.Kind,
							Subject: note.Subject, Count: 1, EventTs: ev.Ts, Data: string(b), WindowEndsAt: end, NextAttemptAt: end, CreatedAt: now, UpdatedAt: now}); err != nil {
							return err
						}
						res.Queued++
					}
				}
			}
			b, _ := json.Marshal(cursor)
			res.Cursor = cursor
			return q.UpsertSetting(ctx, db.UpsertSettingParams{Key: settingWebhookCursor, Value: string(b), UpdatedAt: now})
		})
		if err != nil {
			return err
		}
		res.Events += n
		if n < webhookEventBatch {
			return nil
		}
	}
}

// DeliverWebhooks sends the messages that are due: those whose window has
// closed and those whose next attempt has come. A failure schedules the
// next attempt (notify.Backoff) until notify.MaxAttempts; a refusal that
// no retry can change ends the message at once.
func (a *App) DeliverWebhooks(ctx context.Context, res *WebhooksJobResult, beat func(context.Context) error) error {
	q := a.Store.Q()
	due, err := q.ListDueWebhookDeliveries(ctx, db.ListDueWebhookDeliveriesParams{NextAttemptAt: a.Store.Now(), Limit: webhookSendBatch})
	if err != nil || len(due) == 0 {
		return err
	}
	sender := a.webhookSender(ctx)
	hooks := map[int64]db.Webhook{}
	for _, d := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		w, ok := hooks[d.WebhookID]
		if !ok {
			if w, err = q.GetWebhook(ctx, d.WebhookID); err != nil {
				continue // deleted meanwhile; its rows went with it
			}
			hooks[d.WebhookID] = w
		}
		fin := db.FinishWebhookDeliveryParams{ID: d.ID, Attempts: d.Attempts, NextAttemptAt: d.NextAttemptAt, UpdatedAt: a.Store.Now()}
		if w.Enabled == 0 {
			fin.Status, fin.LastError = "failed", "the webhook was switched off before the message was sent"
			res.Failed++
		} else {
			var data map[string]any
			_ = json.Unmarshal([]byte(d.Data), &data)
			msg := notify.Message{ID: d.EventID, Kind: d.Kind, Timestamp: d.EventTs, Count: d.Count, LastEventID: d.LastEventID, Data: data}
			out := sender.Send(ctx, a.webhookTarget(w), msg, d.ID)
			fin.Attempts, fin.HttpStatus = d.Attempts+1, int64(out.Status)
			switch {
			case out.Err == nil:
				fin.Status, fin.DeliveredAt = "delivered", store.NullString(a.Store.Now())
				res.Delivered++
			case !out.Retry || fin.Attempts >= notify.MaxAttempts:
				fin.Status, fin.LastError = "failed", out.Err.Error()
				res.Failed++
			default:
				fin.Status, fin.LastError = "pending", out.Err.Error()
				fin.NextAttemptAt = store.FormatTime(a.Store.Clock().Add(notify.Backoff(int(fin.Attempts), out.RetryAfter)))
				res.Retrying++
			}
			fin.UpdatedAt = a.Store.Now()
		}
		if err := q.FinishWebhookDelivery(ctx, fin); err != nil {
			return err
		}
		if beat != nil {
			_ = beat(ctx)
		}
	}
	return nil
}

func (a *App) runWebhooks(ctx context.Context, j worker.Job) (any, error) {
	var res WebhooksJobResult
	if err := a.DispatchWebhooks(ctx, &res); err != nil {
		return nil, err
	}
	if err := a.DeliverWebhooks(ctx, &res, j.Beat); err != nil {
		return nil, err
	}
	return res, nil
}

// webhookSchedules runs the job while a webhook is switched on or a
// message is still waiting.
func (a *App) webhookSchedules(ctx context.Context) []worker.Schedule {
	q := a.Store.Q()
	on, err := q.CountEnabledWebhooks(ctx)
	if err != nil {
		return nil
	}
	if on == 0 {
		if n, err := q.CountPendingWebhookDeliveries(ctx); err != nil || n == 0 {
			return nil
		}
	}
	return []worker.Schedule{{Kind: KindWebhooks, DedupeKey: KindWebhooks, Payload: struct{}{}, Every: WebhooksInterval, MaxAttempts: 1}}
}

// WebhookDelivery is one row of the delivery log.
type WebhookDelivery struct {
	ID            int64           `json:"id"`
	WebhookID     int64           `json:"webhook_id"`
	EventID       int64           `json:"event_id"`
	LastEventID   int64           `json:"last_event_id"`
	Kind          string          `json:"kind"`
	Count         int64           `json:"count"`
	Status        string          `json:"status"`
	Attempts      int64           `json:"attempts"`
	HTTPStatus    int64           `json:"http_status"`
	LastError     string          `json:"last_error"`
	EventAt       string          `json:"event_at"`
	NextAttemptAt *string         `json:"next_attempt_at"`
	DeliveredAt   *string         `json:"delivered_at"`
	UpdatedAt     string          `json:"updated_at"`
	Data          json.RawMessage `json:"data"`
}

// WebhookDeliveries lists the delivery log of one webhook, newest first.
func (a *App) WebhookDeliveries(ctx context.Context, id int64, status string, limit, offset int) ([]WebhookDelivery, int, error) {
	if _, err := a.GetWebhook(ctx, id); err != nil {
		return nil, 0, err
	}
	where, args := "webhook_id = ?", []any{id}
	if status != "" {
		where, args = where+" AND status = ?", append(args, status)
	}
	rd := a.Store.ReadDB()
	var total int
	if err := rd.QueryRowContext(ctx, `SELECT COUNT(*) FROM webhook_deliveries WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := rd.QueryContext(ctx, `SELECT id, webhook_id, event_id, last_event_id, kind, count, status, attempts, http_status, last_error, event_ts, next_attempt_at, delivered_at, updated_at, data
		FROM webhook_deliveries WHERE `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []WebhookDelivery{}
	for rows.Next() {
		var d WebhookDelivery
		var next, data string
		var delivered sql.NullString
		if err := rows.Scan(&d.ID, &d.WebhookID, &d.EventID, &d.LastEventID, &d.Kind, &d.Count, &d.Status, &d.Attempts, &d.HTTPStatus, &d.LastError, &d.EventAt,
			&next, &delivered, &d.UpdatedAt, &data); err != nil {
			return nil, 0, err
		}
		if d.Status == "pending" {
			d.NextAttemptAt = &next
		}
		if delivered.Valid {
			d.DeliveredAt = &delivered.String
		}
		d.Data = json.RawMessage(data)
		if !json.Valid(d.Data) {
			d.Data = json.RawMessage("{}")
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}

func init() {
	JobKinds = append(JobKinds, KindWebhooks)
	sort.Strings(JobKinds)
}
