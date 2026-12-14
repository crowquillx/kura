-- kura:foreign_keys=off
--
-- Reference libraries: a third kind of storage root, and what Kura saw in it.
--
-- A reference root is a library another tool owns (for example a symlink
-- tree a Shoko-driven setup produces). Kura lists its directories and reads
-- AniDB IDs out of the names; it never reads a link in it, never stats what
-- a link points at and never writes to it. SQLite cannot alter a CHECK
-- constraint, so storage_roots is rebuilt (see 0009 for the first line).

CREATE TABLE storage_roots_new (
    id                INTEGER PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE,
    kind              TEXT NOT NULL CHECK (kind IN ('library', 'mount', 'reference')),
    path              TEXT NOT NULL UNIQUE CHECK (path LIKE '/%'),
    media_path        TEXT NOT NULL CHECK (media_path LIKE '/%'),
    -- managed = 0: an external tree Kura only reads.
    managed           INTEGER NOT NULL DEFAULT 0 CHECK (managed IN (0, 1)),
    sentinel          TEXT NOT NULL DEFAULT '',
    allow_same_device INTEGER NOT NULL DEFAULT 0 CHECK (allow_same_device IN (0, 1)),
    last_scan_at      TEXT,
    created_at        TEXT NOT NULL
);
INSERT INTO storage_roots_new (id, name, kind, path, media_path, managed, sentinel, allow_same_device, last_scan_at, created_at)
SELECT id, name, kind, path, media_path, managed, sentinel, allow_same_device, last_scan_at, created_at FROM storage_roots;
DROP TABLE storage_roots;
ALTER TABLE storage_roots_new RENAME TO storage_roots;

-- One row per (AniDB anime, folder) seen in a reference root. show_folder is
-- the first path component under the root; season_folder the second, or ''
-- when the tag was on the show folder or on a file directly inside it. A
-- scan inserts what is new and deletes what is gone; an unchanged tree
-- writes nothing.
CREATE TABLE reference_entries (
    id              INTEGER PRIMARY KEY,
    storage_root_id INTEGER NOT NULL REFERENCES storage_roots (id) ON DELETE CASCADE,
    anidb_aid       INTEGER NOT NULL CHECK (anidb_aid > 0),
    show_folder     TEXT NOT NULL,
    season_folder   TEXT NOT NULL DEFAULT '',
    first_seen_at   TEXT NOT NULL,
    UNIQUE (storage_root_id, anidb_aid, show_folder, season_folder)
);
CREATE INDEX reference_entries_aid ON reference_entries (anidb_aid);

-- The library anime that are owned elsewhere: the anime itself, or another
-- member of its franchise, is in a reference root. Derived state, rewritten
-- after every scan; a row appearing is the event ownership.conflict, a row
-- going away ownership.resolved.
CREATE TABLE ownership_conflicts (
    anime_id        INTEGER PRIMARY KEY REFERENCES anime (id) ON DELETE CASCADE,
    anidb_aid       INTEGER NOT NULL,
    storage_root_id INTEGER NOT NULL REFERENCES storage_roots (id) ON DELETE CASCADE,
    show_folder     TEXT NOT NULL,
    season_folder   TEXT NOT NULL DEFAULT '',
    via_aid         INTEGER NOT NULL,
    relation        TEXT NOT NULL CHECK (relation IN ('same', 'franchise')),
    detected_at     TEXT NOT NULL
);
