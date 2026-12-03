-- kura:foreign_keys=off
--
-- Notification services beyond the generic webhook and Discord, where
-- monitors came from, and the tags of the Sonarr-compatible API (ADR 0027).
--
-- webhooks: SQLite cannot alter a CHECK constraint, so the table is rebuilt
-- (see 0009 for the first line) to accept the formats ntfy, gotify,
-- pushover, telegram and apprise. Two columns are added:
--   recipient  sealed like url and secret ("webhook.recipient"): who a
--              Pushover message is for (user or group key) or which
--              Telegram chat it goes to. Empty for the other formats.
--   options    JSON object of settings that are not secret, such as the
--              priority of an ntfy, Gotify or Pushover message.
CREATE TABLE webhooks_new (
    id             INTEGER PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    url            TEXT NOT NULL,
    url_host       TEXT NOT NULL DEFAULT '',
    secret         TEXT NOT NULL DEFAULT '',
    format         TEXT NOT NULL CHECK (format IN ('generic', 'discord', 'ntfy', 'gotify', 'pushover', 'telegram', 'apprise')),
    enabled        INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    kinds          TEXT NOT NULL DEFAULT '[]',
    since_event_id INTEGER NOT NULL DEFAULT 0,
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL,
    recipient      TEXT NOT NULL DEFAULT '',
    options        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(options))
);
INSERT INTO webhooks_new (id, name, url, url_host, secret, format, enabled, kinds, since_event_id, created_at, updated_at)
SELECT id, name, url, url_host, secret, format, enabled, kinds, since_event_id, created_at, updated_at FROM webhooks;
DROP TABLE webhooks;
ALTER TABLE webhooks_new RENAME TO webhooks;

-- Where a monitor came from. '' is a person, through the API, the
-- interface or the command line (and every monitor made before this
-- migration). 'sonarr_compat' is a request through the Sonarr-compatible
-- API; 'sonarr_import' an import from a Sonarr instance. origin_ref says
-- from what: 'tvdb:<id>' for the first, 'sonarr:<source>:<series id>' for
-- the second. The Sonarr-compatible API switches off and deletes only the
-- monitors it made itself.
ALTER TABLE monitors ADD COLUMN origin TEXT NOT NULL DEFAULT '' CHECK (origin IN ('', 'sonarr_compat', 'sonarr_import'));
ALTER TABLE monitors ADD COLUMN origin_ref TEXT NOT NULL DEFAULT '';

-- Tags a client of the Sonarr-compatible API created (Seerr makes one per
-- requesting user when asked to). Kura keeps them so that the client finds
-- them again; they change nothing in Kura.
CREATE TABLE sonarr_compat_tags (
    id         INTEGER PRIMARY KEY,
    label      TEXT NOT NULL UNIQUE COLLATE NOCASE,
    created_at TEXT NOT NULL
);
