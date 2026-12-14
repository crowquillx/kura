# Notifications

Kura can tell another program when something happens: an outbound webhook is an address Kura sends a short message to. A webhook has a format: `generic` (signed JSON), `discord`, or one of the push services `ntfy`, `gotify`, `pushover`, `telegram` and `apprise` (an Apprise API server, which forwards to whatever Apprise reaches). Webhooks are set up under Settings → Notifications or with the `/api/v1/webhooks` routes. The decision record is [ADR 0019](adr/0019-webhooks-from-the-event-log.md); the code is `internal/notify` (messages) and `internal/app/webhooks.go` (storage, scheduling).

**Not validated live.** Everything here was tested against `httptest` receivers. No message has been sent to Discord, ntfy, Gotify, Pushover, Telegram, an Apprise server or any other real service. The push services' request formats were written from their public documentation as recalled on 2026-12-03 and checked against fakes that were written from the same recollection.

## What is sent

| Kind | When | Subject of a burst |
|---|---|---|
| `anime.added` | An anime entered the library (its first file was identified), or a monitor was created for it (`reason`: `in_library` or `monitored`) | the anime |
| `episode.available` | A publish created the library entry of an episode | the anime |
| `episode.upgraded` | A publish pointed an episode's library entry at another file | the anime |
| `media.unavailable` | A file went missing, its mount became unavailable, a backend reported its content broken, or an acquisition became `temporarily_unavailable`, `mount_unavailable` or `permanently_removed` | the anime when known, else the state |
| `acquisition.failed` | An acquisition gave up | the anime |
| `library.entry_changed` | A publish created, retargeted or moved entries of an anime | the anime |
| `library.entry_removed` | A publish removed entries of an anime | the anime |
| `import.completed` | A scan found new files, or an acquisition was imported | the storage root, or the anime |
| `review.needed` | A scan or an import sent files to the review queue, or a decision was undone | the storage root, or the anime |
| `ownership.conflict` | A library anime belongs to a franchise a reference library holds | the anime |
| `test` | Only by "Test" | — |

A webhook receives every kind, or the kinds picked for it. It receives what happens after it was created or switched on; the history is never sent, and what happened while it was switched off is not sent later.

"`episode.upgraded`" means a link was retargeted. That is what an upgrade does, and also what happens when a file vanished and another release took its place.

A publish that touches more than 50 anime (the first publish of a library, a conversion) writes one summary event instead of one per anime, so it becomes one `library.entry_changed` message with the totals and `anime: <n>` instead of hundreds.

## The message (`generic`)

```json
{
  "version": "v1",
  "id": 4211,
  "kind": "episode.available",
  "timestamp": "2026-12-01T10:00:00.000Z",
  "count": 3,
  "last_event_id": 4219,
  "data": {
    "presentation": "anime",
    "aid": 239,
    "title": "Naruto",
    "episodes": 3,
    "paths": ["Naruto (2002)/Season 01/Naruto - S01E001 [AniDB Anime=239] [AniDB Episode=1].mkv"]
  }
}
```

- `version` is `v1`. A change that removes or re-purposes an envelope field makes `v2`; fields may be added to `data` within `v1`.
- `id` is the ID of the first event of the message in Kura's event log. It is the **idempotency key**: the same on every retry, and sent as the header `Idempotency-Key`. A receiver that has seen an `id` for a `kind` has seen the message.
- `timestamp` is the time of that first event.
- `count` is how many events the message stands for; `last_event_id` is the last of them.
- `data` holds named fields only (below).

Headers: `Content-Type: application/json`, `X-Kura-Event: <kind>`, `X-Kura-Delivery: <row in the delivery log>`, `Idempotency-Key: <id>`, and the signature.

### The signature

```
X-Kura-Signature: sha256=<lowercase hex of HMAC-SHA256(secret, raw request body)>
```

Verify it over the bytes as received, before parsing them, with a constant-time comparison:

```python
import hmac, hashlib
ok = hmac.compare_digest(
    "sha256=" + hmac.new(secret.encode(), body, hashlib.sha256).hexdigest(),
    request.headers["X-Kura-Signature"])
```

A `generic` webhook always has a secret of 16 to 256 characters. When none is given, Kura generates one (32 random bytes, hex) and shows it once, in the answer that created it. Kura never sends an unsigned `generic` message. The signature covers the body only; a receiver that wants replay protection keeps the `id`s it has processed.

## Discord

A webhook of format `discord` gets one compact embed per message: a title ("Episode available (3)"), the anime's title, at most eight short fields, at most five library paths, and a footer with the payload version and the event ID. Mentions are switched off (`allowed_mentions.parse` is empty). There is no signature and no secret: a Discord webhook is authenticated by its URL, which is why Kura treats the URL as a secret.

## Push services

Every push service gets the same message, as plain text: a title ("Episode available (3)"), the anime's title, at most eight labelled fields ("AniDB ID: 239"), at most five library paths and a footer with the payload version and the event ID. It is built from the same named fields as a generic message and holds nothing more. No service is asked to render Markdown or HTML.

| Format | URL | Secret | Recipient | Priority | Request |
|---|---|---|---|---|---|
| `ntfy` | The topic URL, `https://ntfy.example/<topic>` | Access token, optional (sent as `Authorization: Bearer`) | — | 1 to 5, default 3 | JSON publishing: `POST` to the server root with `topic`, `title`, `message`, `priority`, `tags: ["kura"]` |
| `gotify` | The server URL | Application token, required (`X-Gotify-Key`) | — | 0 to 10, default 5 | `POST <server>/message` with `title`, `message`, `priority`, content type `text/plain` |
| `pushover` | Optional; `https://api.pushover.net` when empty | Application token, required | User or group key, required | -2 to 1, default 0 | `POST /1/messages.json` with `token`, `user`, `title`, `message`, `priority`. Emergency priority (2) is not offered: it needs acknowledgement settings Kura does not keep |
| `telegram` | Optional; `https://api.telegram.org` when empty (a self-hosted Bot API server may be named) | Bot token, required | Chat ID (a number, negative for a group, or `@channel`), required | — | `POST /bot<token>/sendMessage` with `chat_id`, `text`, link previews off, no `parse_mode` |
| `apprise` | The Apprise API notify URL: `/notify/<key>` for a stored configuration, or `/notify` | Apprise URLs for a stateless request, optional (sent as `urls`) | — | — | `POST` with `title`, `body`, `type` (`success`, `warning`, `failure`, `info` by kind), `format: text` |

The URL, the secret and the recipient are all stored encrypted and are write-only. A Telegram request URL contains the bot token; like every other URL it is in no error text, log line or event. A topic name on a public ntfy server is a credential too: anyone who knows it can read the topic.

Changing the format of a webhook forgets its secret and recipient (a Gotify token is no Telegram token); enter the new service's values with the change.

The answers are judged as for a webhook: a `2xx` is delivered, `408`, `429` and `5xx` are tried again (honouring `Retry-After`), any other `4xx` (a refused token, an unknown chat, a bad user key) fails at once. A service that answers `200` with an error inside the body (none of the five is documented to) would be counted as delivered.

## Coalescing

Events of the same kind about the same subject (one anime, in most cases) that happen within **30 seconds** of the first become **one message** with a `count`. Counters in `data` are added up (`episodes`, `created`, `removed`, `assets`, `review` and the like), path lists are joined up to five paths, and every other field keeps the value of the first event.

The window is why a message leaves about 30 seconds after its first event, not at once: Kura waits for the window to close. "Test" sends immediately.

## Delivery, retries and the log

A job (`webhooks`, every 15 seconds while a webhook is on) reads the new rows of the event log, writes one row per message and webhook into the delivery log, and sends what is due. Reading the log and writing the rows is one transaction, so an event becomes messages exactly once, also across a restart.

| Answer | What Kura does |
|---|---|
| `2xx` | `delivered` |
| `408`, `429`, `5xx`, no answer | Tries again: after 30 s, 1 min, 2 min … up to 1 hour between attempts; a `Retry-After` that asks for longer is honoured, up to 6 hours. After **8** attempts the message is `failed` |
| Any other `4xx`, a redirect | `failed` at once; redirects are not followed |
| An address Kura does not send to | `failed` at once |

The delivery log (Settings → Notifications → Deliveries, `GET /api/v1/webhooks/{id}/deliveries`) keeps, per message: status, attempts, the last HTTP status, the last error (never the URL), the times and the `data` as sent. Settled rows are pruned with the event log (`retention.events_days`); deleting a webhook deletes its log. A message still waiting when its webhook is switched off ends as `failed` and is not sent.

Delivery is at least once: a receiver that answers slowly enough to be cut off (15 seconds) and then processes the message gets it again, with the same `id`.

## What a message never holds

`data` is built from a fixed list of fields per kind; the rest of an event stays behind. Beyond that, a field value that looks like an absolute path, a URL or a magnet link is dropped, and a path list keeps only paths relative to the library root (no leading `/`, no `..`).

So a message holds: AniDB IDs, titles, release titles, storage-root and presentation names, counts, states, causes, and paths **relative to the published library**. It never holds a mount path, a link target, a download URL, a magnet, an indexer or backend name's credentials, or anything of another webhook.

## Where the URL and the secret are kept

Both are write-only: the API and the interface show the host of the URL and whether a secret is set, nothing more. Both are stored encrypted with the key file ([security.md](security.md#secrets-at-rest)); `kura secrets reset` removes them and switches the webhook off until the URL is entered again. They are in no event, no log line and no error text.

Requests pass the outbound address rule (`network.allow_private`; link-local addresses are always refused) on the address actually dialled. A webhook may point at a private address while that setting is on, which is its default.

## Limits

- One receiver being slow delays the others of the same run by up to 15 seconds per message; a run sends at most 50 messages.
- There is no per-webhook rate limit beyond the coalescing; a Discord webhook's own limit is answered by `429` and a retry.
- The mapping from events to messages is fixed in code. `media.unavailable` for a single file that went missing has no anime in it (the event has none).
- An event that is pruned before the job read it is lost to webhooks. With the default retention of 90 days and a job that runs every 15 seconds this needs the job to be off for months.
