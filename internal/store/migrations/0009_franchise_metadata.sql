-- kura:foreign_keys=off
--
-- Franchise presentations and metadata from AniList and ani.zip.
--
-- The line above tells the migration runner to switch foreign-key
-- enforcement off around this migration and to run a foreign-key check
-- before it commits: SQLite cannot alter a CHECK constraint, so
-- presentations is rebuilt, and dropping a parent table that has child rows
-- fails while enforcement is on.

CREATE TABLE presentations_new (
    id             INTEGER PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    root_path      TEXT NOT NULL UNIQUE CHECK (root_path LIKE '/%'),
    -- 'anidb': one show folder per AniDB anime. 'franchise': one show per
    -- franchise, one season per AniDB anime in it.
    mode           TEXT NOT NULL CHECK (mode IN ('anidb', 'franchise')),
    naming_options TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(naming_options)),
    created_at     TEXT NOT NULL
);
INSERT INTO presentations_new (id, name, root_path, mode, naming_options, created_at)
SELECT id, name, root_path, mode, naming_options, created_at FROM presentations;
DROP TABLE presentations;
ALTER TABLE presentations_new RENAME TO presentations;

-- The shows of a franchise presentation. A row is written at the first
-- publish of the show and is never changed by a plan: the folder name and
-- the title are frozen until a person renames the show.
CREATE TABLE presentation_shows (
    id              INTEGER PRIMARY KEY,
    presentation_id INTEGER NOT NULL REFERENCES presentations (id),
    folder_name     TEXT NOT NULL,
    title           TEXT NOT NULL,
    year            INTEGER NOT NULL DEFAULT 0,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    UNIQUE (presentation_id, folder_name)
);

-- One row per anime published in a franchise presentation: the show it is
-- a season of, its season number and the title its file names carry. All
-- three are assigned once; only an explicit action changes them. manual = 1
-- marks a placement a person made, which a renumber keeps in its show.
CREATE TABLE presentation_seasons (
    presentation_id INTEGER NOT NULL REFERENCES presentations (id),
    anime_id        INTEGER NOT NULL REFERENCES anime (id),
    show_id         INTEGER NOT NULL REFERENCES presentation_shows (id) ON DELETE CASCADE,
    season          INTEGER NOT NULL CHECK (season >= 1),
    title           TEXT NOT NULL,
    manual          INTEGER NOT NULL DEFAULT 0 CHECK (manual IN (0, 1)),
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    PRIMARY KEY (presentation_id, anime_id),
    UNIQUE (show_id, season)
);
CREATE INDEX presentation_seasons_show ON presentation_seasons (show_id);

-- One AniList media object as the GraphQL API returned it. not_found = 1
-- records that AniList has no anime with this ID.
CREATE TABLE anilist_media (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    fetched_at TEXT NOT NULL,
    not_found  INTEGER NOT NULL DEFAULT 0 CHECK (not_found IN (0, 1)),
    body       TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(body))
);

-- The reply of ani.zip for one AniDB anime.
CREATE TABLE anizip_cache (
    aid        INTEGER PRIMARY KEY CHECK (aid > 0),
    fetched_at TEXT NOT NULL,
    not_found  INTEGER NOT NULL DEFAULT 0 CHECK (not_found IN (0, 1)),
    finished   INTEGER NOT NULL DEFAULT 0 CHECK (finished IN (0, 1)),
    body       TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(body))
);

-- Per anime: which AniList media it is tied to and where that came from,
-- when its metadata was last refreshed and when it is due again.
CREATE TABLE metadata_state (
    aid          INTEGER PRIMARY KEY CHECK (aid > 0),
    -- A JSON list of AniList IDs, the first one is the anime's own entry.
    anilist_ids  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(anilist_ids)),
    -- 'animap', 'ani.zip' or '' when no link is known.
    link_source  TEXT NOT NULL DEFAULT '',
    airing       INTEGER NOT NULL DEFAULT 0 CHECK (airing IN (0, 1)),
    refreshed_at TEXT NOT NULL,
    next_at      TEXT NOT NULL,
    -- SHA-256 of everything a sidecar is rendered from.
    content_hash TEXT NOT NULL DEFAULT '',
    changed_at   TEXT NOT NULL,
    error        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX metadata_state_due ON metadata_state (next_at);

-- Images Kura downloads once into <data dir>/images and copies into the
-- published tree. The file is named after the SHA-256 of the URL.
CREATE TABLE metadata_images (
    url        TEXT PRIMARY KEY,
    aid        INTEGER NOT NULL,
    -- 'poster', 'banner', 'fanart', 'thumb'
    kind       TEXT NOT NULL,
    state      TEXT NOT NULL CHECK (state IN ('pending', 'ok', 'failed', 'refused')),
    ext        TEXT NOT NULL DEFAULT '',
    size       INTEGER NOT NULL DEFAULT 0,
    attempts   INTEGER NOT NULL DEFAULT 0,
    error      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX metadata_images_state ON metadata_images (state, kind);
