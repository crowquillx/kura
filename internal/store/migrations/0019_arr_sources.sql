-- Arr instances a quality profile can take its scoring from (ADR 0024),
-- and the state of the sync of each profile that does.
--
-- arr_sources.api_key is sealed like every other stored secret (use
-- "arr.api_key") and is never returned by the API. profile is the quality
-- profile of the instance to take when a sync names none: its name or its
-- ID.
CREATE TABLE arr_sources (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    kind       TEXT NOT NULL CHECK (kind IN ('sonarr')),
    base_url   TEXT NOT NULL,
    api_key    TEXT NOT NULL DEFAULT '',
    profile    TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

-- One row per Kura quality profile that is synced from an instance. The
-- imported content itself is the "arr" section of the profile document;
-- a failed sync changes only this row, so the last good copy stays in use.
CREATE TABLE quality_profile_arr (
    profile_id      INTEGER PRIMARY KEY REFERENCES quality_profiles (id) ON DELETE CASCADE,
    source_id       INTEGER NOT NULL REFERENCES arr_sources (id),
    -- The profile of the instance: its name or its ID. Empty means the
    -- source's own default.
    arr_profile     TEXT NOT NULL DEFAULT '',
    last_attempt_at TEXT,
    last_success_at TEXT,
    -- The last sync that changed the section.
    last_changed_at TEXT,
    -- Empty after a sync that worked.
    last_error      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX quality_profile_arr_source ON quality_profile_arr (source_id);
