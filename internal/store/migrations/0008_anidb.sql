-- AniDB integration: limiter state, the HTTP reply cache, anime and episode
-- metadata with provenance, relations for franchise grouping, and the
-- persisted results of FILE lookups by size and ED2K.
--
-- Nothing here is filled until an operator registers a client at AniDB and
-- enables the integration (docs/anidb.md).

-- One row per channel ('http', 'udp', 'images'): the time of the last
-- request, the requests used today, and the back-off in force. It is kept
-- in SQL so that a restart cannot reset a rate limit or lift a ban.
CREATE TABLE anidb_state (
    channel    TEXT PRIMARY KEY,
    value      TEXT NOT NULL CHECK (json_valid(value)),
    updated_at TEXT NOT NULL
);

-- The raw reply of the HTTP API for one anime, gzip-compressed. A row with
-- not_found = 1 records that AniDB has no such anime. fetched_at is what
-- the minimum re-fetch age is measured from.
CREATE TABLE anidb_http_cache (
    aid        INTEGER PRIMARY KEY CHECK (aid > 0),
    fetched_at TEXT NOT NULL,
    not_found  INTEGER NOT NULL DEFAULT 0 CHECK (not_found IN (0, 1)),
    finished   INTEGER NOT NULL DEFAULT 0 CHECK (finished IN (0, 1)),
    body       BLOB NOT NULL
);

CREATE TABLE anidb_anime (
    aid            INTEGER PRIMARY KEY CHECK (aid > 0),
    type           TEXT NOT NULL DEFAULT '',
    episode_count  INTEGER NOT NULL DEFAULT 0,
    start_date     TEXT NOT NULL DEFAULT '',
    end_date       TEXT NOT NULL DEFAULT '',
    description    TEXT NOT NULL DEFAULT '',
    picture        TEXT NOT NULL DEFAULT '',
    restricted     INTEGER NOT NULL DEFAULT 0 CHECK (restricted IN (0, 1)),
    ratings        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(ratings)),
    -- A JSON list of {name, weight}.
    tags           TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(tags)),
    -- Provenance.
    source         TEXT NOT NULL DEFAULT 'anidb-http',
    fetched_at     TEXT NOT NULL,
    -- SHA-256 of everything a sidecar is rendered from; a refresh that
    -- leaves it unchanged rewrites nothing.
    content_hash   TEXT NOT NULL DEFAULT '',
    changed_at     TEXT NOT NULL
);

CREATE TABLE anidb_titles (
    aid   INTEGER NOT NULL REFERENCES anidb_anime (aid) ON DELETE CASCADE,
    lang  TEXT NOT NULL DEFAULT '',
    type  TEXT NOT NULL DEFAULT '',
    value TEXT NOT NULL,
    PRIMARY KEY (aid, lang, type, value)
);

-- Relations as AniDB states them on the anime's own record: one direction.
CREATE TABLE anidb_relations (
    aid         INTEGER NOT NULL REFERENCES anidb_anime (aid) ON DELETE CASCADE,
    related_aid INTEGER NOT NULL CHECK (related_aid > 0),
    type        TEXT NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (aid, related_aid)
);
CREATE INDEX anidb_relations_related ON anidb_relations (related_aid);

CREATE TABLE anidb_episodes (
    eid            INTEGER PRIMARY KEY CHECK (eid > 0),
    aid            INTEGER NOT NULL REFERENCES anidb_anime (aid) ON DELETE CASCADE,
    kind           TEXT NOT NULL CHECK (kind IN ('R', 'S', 'C', 'T', 'P', 'O')),
    number         INTEGER NOT NULL CHECK (number > 0),
    length_minutes INTEGER NOT NULL DEFAULT 0,
    air_date       TEXT NOT NULL DEFAULT '',
    summary        TEXT NOT NULL DEFAULT '',
    source         TEXT NOT NULL DEFAULT 'anidb-http',
    fetched_at     TEXT NOT NULL,
    UNIQUE (aid, kind, number)
);

CREATE TABLE anidb_episode_titles (
    eid   INTEGER NOT NULL REFERENCES anidb_episodes (eid) ON DELETE CASCADE,
    lang  TEXT NOT NULL DEFAULT '',
    value TEXT NOT NULL,
    PRIMARY KEY (eid, lang, value)
);

-- A person's correction of the derived franchise of one anime.
CREATE TABLE franchise_overrides (
    aid          INTEGER PRIMARY KEY CHECK (aid > 0),
    franchise_id INTEGER NOT NULL CHECK (franchise_id > 0),
    note         TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL
);

-- One row per (ED2K, exact size) an index supplied for a file Kura holds.
-- 'pending' has never been asked; 'not_found' is asked again at
-- next_attempt_at, on a schedule that ends; 'no_record' is the end of that
-- schedule and is never asked again; 'found' is never asked again.
CREATE TABLE anidb_file_lookups (
    ed2k            TEXT NOT NULL CHECK (length(ed2k) = 32),
    size            INTEGER NOT NULL CHECK (size > 0),
    state           TEXT NOT NULL CHECK (state IN ('pending', 'found', 'not_found', 'no_record')),
    attempts        INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_attempt_at TEXT,
    next_attempt_at TEXT,
    fid             INTEGER,
    deprecated      INTEGER NOT NULL DEFAULT 0 CHECK (deprecated IN (0, 1)),
    -- The file record as AniDB returned it, and the match the identifier
    -- reads: the episodes as AniDB coordinates with their percentages.
    record          TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(record)),
    match           TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(match)),
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    PRIMARY KEY (ed2k, size),
    CHECK ((state = 'found') = (fid IS NOT NULL))
);
CREATE INDEX anidb_file_lookups_due ON anidb_file_lookups (state, next_attempt_at);
