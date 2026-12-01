-- The connected AniList account's lists as last read, and the monitors a
-- list rule created.

-- One row per anime per list it is on. list is the status in upper case
-- for a status list ('CURRENT'), and 'custom:<name>' for a custom list.
CREATE TABLE anilist_entries (
    media_id     INTEGER NOT NULL,
    list         TEXT NOT NULL,
    status       TEXT NOT NULL,
    progress     INTEGER NOT NULL DEFAULT 0,
    title        TEXT NOT NULL DEFAULT '',
    format       TEXT NOT NULL DEFAULT '',
    media_status TEXT NOT NULL DEFAULT '',
    episodes     INTEGER NOT NULL DEFAULT 0,
    start_date   TEXT NOT NULL DEFAULT '',
    -- The AniDB IDs the entry maps to, as a JSON list; empty when the
    -- mapping datasets do not know the AniList ID.
    aids         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(aids)),
    -- How it was mapped: 'anilist' (dataset link), 'mal' (through the
    -- MyAnimeList ID), 'metadata' (a stored ani.zip answer) or ''.
    mapped_by    TEXT NOT NULL DEFAULT '',
    synced_at    TEXT NOT NULL,
    PRIMARY KEY (media_id, list)
);
CREATE INDEX anilist_entries_list ON anilist_entries (list);

-- A monitor a rule created. Only such a monitor is ever stopped by a
-- sync, and only while nothing was grabbed for its anime since.
CREATE TABLE anilist_rule_monitors (
    monitor_id INTEGER PRIMARY KEY REFERENCES monitors (id) ON DELETE CASCADE,
    anidb_aid  INTEGER NOT NULL,
    media_id   INTEGER NOT NULL,
    -- The list whose rule created it, or 'auto:sequel'.
    list       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    -- Set when the entry left the lists and the sync switched the monitor
    -- off; cleared when the entry came back and the sync switched it on.
    stopped_at TEXT
);
