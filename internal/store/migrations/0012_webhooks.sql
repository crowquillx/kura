-- Outbound webhooks and their delivery log.
--
-- url and secret are sealed (internal/secretbox): a Discord webhook URL is
-- itself a credential, and a generic receiver's URL may carry a token.
-- url_host is the host alone, kept in clear so the list can say where a
-- webhook goes without opening the secret.
CREATE TABLE webhooks (
    id             INTEGER PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    url            TEXT NOT NULL,
    url_host       TEXT NOT NULL DEFAULT '',
    secret         TEXT NOT NULL DEFAULT '',
    format         TEXT NOT NULL CHECK (format IN ('generic', 'discord')),
    enabled        INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    -- JSON list of notification kinds; the empty list means every kind.
    kinds          TEXT NOT NULL DEFAULT '[]',
    -- Events up to this ID are not this webhook's: it was created, or
    -- switched on again, after them.
    since_event_id INTEGER NOT NULL DEFAULT 0,
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL
);

-- One row is one message. A burst of the same kind for the same subject
-- within the coalescing window is one row with a count.
CREATE TABLE webhook_deliveries (
    id            INTEGER PRIMARY KEY,
    webhook_id    INTEGER NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
    -- The first event of the message: its idempotency key.
    event_id      INTEGER NOT NULL,
    last_event_id INTEGER NOT NULL,
    kind          TEXT NOT NULL,
    -- What the burst is about: 'aid:<n>' for one anime, or ''.
    subject       TEXT NOT NULL DEFAULT '',
    count         INTEGER NOT NULL DEFAULT 1,
    -- The time of the first event.
    event_ts      TEXT NOT NULL,
    -- The message's data object, already reduced to the fields a receiver
    -- may see.
    data          TEXT NOT NULL,
    -- 'pending' waits for its window or its next attempt; 'delivered' got
    -- a 2xx; 'failed' used every attempt or met a refusal no retry fixes.
    status        TEXT NOT NULL CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts      INTEGER NOT NULL DEFAULT 0,
    http_status   INTEGER NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    -- Events of the burst are merged in until window_ends_at; the message
    -- is sent at next_attempt_at or later.
    window_ends_at  TEXT NOT NULL,
    next_attempt_at TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    delivered_at  TEXT
);
CREATE INDEX webhook_deliveries_due ON webhook_deliveries (status, next_attempt_at);
CREATE INDEX webhook_deliveries_hook ON webhook_deliveries (webhook_id, id);
