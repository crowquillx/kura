# 0019. Outbound webhooks are derived from the event log

Date: 2026-12-01. Status: Accepted. Implemented in `internal/notify` and `internal/app/webhooks.go`; migration `0012`. Described for operators in [notifications.md](../notifications.md).

## Context

The specification asks for authenticated webhooks for a list of occurrences (anime added, episode available and upgraded, media unavailable, acquisition failed, library entry changed and removed, import completed, review needed, ownership conflict). Kura already writes an append-only event log that every part of it emits into inside its own transactions. Two ways to feed webhooks were open: call a notifier from each place something happens, or read the log.

Calling a notifier from each place needs a network call, or an outbox write, in the importer, the acquisition engine and the publisher, and loses a message when the process stops between the change and the call.

## Decision

- **The event log is the source.** A job reads the events after a stored cursor and turns each into zero or more messages (`notify.FromEvent`). The cursor and the message rows are written in one transaction, so an event becomes messages exactly once.
- **A message's data is built from named fields**, never by passing an event's payload through. A value that looks like an absolute path, a URL or a magnet link is dropped even from a named field. Paths are relative to the published library.
- **Coalescing by trailing window.** Events of one kind about one subject within 30 seconds of the first are one message with a count, sent when the window closes. A message is therefore about 30 seconds late; that is accepted in exchange for one message per burst.
- **The envelope is versioned** (`v1`): `id` (the first event's ID, the idempotency key), `kind`, `timestamp`, `count`, `last_event_id`, `data`.
- **A `generic` webhook is always signed**: HMAC-SHA256 over the raw body, in `X-Kura-Signature`. Kura generates a secret when none is given and refuses to send without one. A `discord` webhook has no secret; its URL is the credential.
- **The URL is a secret** for both formats: sealed at rest, write-only, shown as its host.
- **Retries belong to the delivery log**, not to the HTTP client: 8 attempts, 30 seconds doubling to an hour, `Retry-After` honoured up to 6 hours; a 4xx other than 408 and 429 ends a message at once.
- **A webhook starts at the present** when it is created or switched on.
- Where the log lacked what a message needs, events were added rather than a second channel: `anime.added`, and `library.entry_changed` and `library.entry_removed` per anime after a publish (one summary event when a publish touches more than 50 anime).

## Consequences

- Nothing that changes state knows about webhooks, and a message survives a restart between the change and its delivery.
- Delivery is at least once; the receiver deduplicates on `id`.
- A kind of message can only say what its event says. `media.unavailable` for a file that went missing names no anime, because `asset.changed` does not.
- Retention of the event log bounds how long a webhook may be off the schedule before events are lost to it; with the defaults that is months.
- Two more event kinds are written on every publish that changes links, which the cap of 50 anime keeps small for a first publish.
