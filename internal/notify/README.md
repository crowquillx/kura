# internal/notify

Turns rows of Kura's event log into outbound webhook messages and sends them: as signed JSON (`generic`), as a Discord embed, or as plain text to a push service (`ntfy`, `gotify`, `pushover`, `telegram`, `apprise`; `services.go`). It imports `internal/netguard` and nothing else of Kura. The application (`internal/app/webhooks.go`) decides which webhook gets what, stores the delivery log and schedules retries; `docs/notifications.md` is the description for operators, [ADR 0019](../../docs/adr/0019-webhooks-from-the-event-log.md) the decision.

```go
for _, n := range notify.FromEvent(kind, payload) { … }       // zero or more messages per event
data = notify.Merge(data, n.Data)                              // a later event of the same burst
body, _ := notify.Body(notify.Message{ID: eventID, Kind: n.Kind, Timestamp: ts, Count: 3, Data: data})
out := sender.Send(ctx, notify.Target{Format: notify.FormatGeneric, URL: url, Secret: secret}, msg, deliveryID)
```

## Rules

- **Named fields only.** `FromEvent` copies the fields it names for a kind and nothing else of the payload. `safeString` then drops a value that is an absolute path, a URL or a magnet link, or longer than 500 characters; `relPath` keeps only paths relative to a library root. Both are the second line behind the naming, for the day a field carries more than its name says.
- **One envelope, versioned.** `Version` is `v1`. `Message.ID` is the first event's ID and the idempotency key.
- **Generic messages are signed** (`Sign`, HMAC-SHA256 over the raw body, header `X-Kura-Signature`); `Send` refuses a generic target without a secret. Discord messages are one embed with mentions off, no signature, no Kura headers.
- **Push services get `Plain`**: a title and a plain-text body built from the same named fields as a Discord embed. `FormatSpec` (`Specs`, `SpecOf`) says which of URL, secret and recipient a format takes and the range of its priority; `CheckTarget` validates a target and never quotes a value. The Telegram bot token is part of the request path, so the request URL is a secret like every other.
- **`Send` makes one attempt.** The client must not retry (`Retries: -1`); `Outcome.Retry` says whether another attempt can help, `Backoff` how long to wait, `MaxAttempts` when to stop.
- **Errors carry no URL.** `CheckURL` never quotes its input, and transport errors go through `netguard.Sanitize`.

## Not validated

Tested against `httptest` servers only: `testfakes.PushReceiver` stands in for ntfy, Gotify, Pushover, Telegram and Apprise, and was written from each service's public documentation as recalled on 2026-12-03, as were the request formats here. A field name or status code that differs at the live service would not show in a test. Discord's limits (256 for a title, 4096 for a description, 1024 for a field value, 25 fields) are from recollection of its documentation; the embed stays far under each. No message was sent to Discord or any other service.

## Limits

- The mapping is code: a new kind of message is a change here, with a row in `kinds` and a case in `FromEvent`.
- `media.unavailable` from `asset.changed` has no anime: the event has none.
- No batching of several messages into one request.
