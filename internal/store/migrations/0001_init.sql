-- Kura schema, version 1. Timestamps are RFC 3339 UTC text. Booleans are
-- INTEGER 0/1. JSON columns are TEXT checked with json_valid.

CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL CHECK (json_valid(value)),
    updated_at TEXT NOT NULL
);

-- Raw dataset files live in <data dir>/datasets/<source>/<sha256>; this table
-- only records them. Mapping rows are never stored in SQL.
CREATE TABLE dataset_imports (
    id            INTEGER PRIMARY KEY,
    source        TEXT NOT NULL,
    upstream_ref  TEXT NOT NULL DEFAULT '',
    etag          TEXT NOT NULL DEFAULT '',
    sha256        TEXT NOT NULL CHECK (length(sha256) = 64),
    size          INTEGER NOT NULL CHECK (size >= 0),
    fetched_at    TEXT NOT NULL,
    row_counts    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(row_counts)),
    status        TEXT NOT NULL CHECK (status IN ('staged', 'active', 'superseded', 'rejected')),
    reject_reason TEXT NOT NULL DEFAULT '',
    activated_at  TEXT
);
CREATE UNIQUE INDEX dataset_imports_one_active ON dataset_imports (source) WHERE status = 'active';
CREATE INDEX dataset_imports_source ON dataset_imports (source, id);

CREATE TABLE mapping_overrides (
    id         INTEGER PRIMARY KEY,
    action     TEXT NOT NULL CHECK (action IN ('replace', 'add', 'suppress')),
    anidb_aid  INTEGER NOT NULL CHECK (anidb_aid > 0),
    kind       TEXT NOT NULL DEFAULT '' CHECK (kind IN ('', 'R', 'S', 'C', 'T', 'P', 'O')),
    src_start  INTEGER NOT NULL DEFAULT 0 CHECK (src_start >= 0),
    src_end    INTEGER NOT NULL DEFAULT 0 CHECK (src_end >= 0),
    provider   TEXT NOT NULL,
    segments   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(segments)),
    reason     TEXT NOT NULL DEFAULT '',
    enabled    INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at TEXT NOT NULL
);

CREATE TABLE anime (
    id          INTEGER PRIMARY KEY,
    anidb_aid   INTEGER UNIQUE CHECK (anidb_aid IS NULL OR anidb_aid > 0),
    provisional INTEGER NOT NULL DEFAULT 0 CHECK (provisional IN (0, 1)),
    type        TEXT NOT NULL DEFAULT '',
    main_title  TEXT NOT NULL,
    year        INTEGER,
    -- Assigned once, at first publish. Never changed automatically.
    folder_name TEXT UNIQUE,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    CHECK (anidb_aid IS NOT NULL OR provisional = 1)
);

CREATE TABLE anime_titles (
    id       INTEGER PRIMARY KEY,
    anime_id INTEGER NOT NULL REFERENCES anime (id) ON DELETE CASCADE,
    lang     TEXT NOT NULL DEFAULT '',
    type     TEXT NOT NULL DEFAULT '',
    value    TEXT NOT NULL,
    UNIQUE (anime_id, lang, type, value)
);

CREATE TABLE anime_links (
    id          INTEGER PRIMARY KEY,
    anime_id    INTEGER NOT NULL REFERENCES anime (id) ON DELETE CASCADE,
    provider    TEXT NOT NULL,
    obj_kind    TEXT NOT NULL,
    external_id TEXT NOT NULL,
    source      TEXT NOT NULL DEFAULT '',
    UNIQUE (anime_id, provider, obj_kind, external_id)
);
CREATE INDEX anime_links_external ON anime_links (provider, external_id);

CREATE TABLE episodes (
    id           INTEGER PRIMARY KEY,
    anime_id     INTEGER NOT NULL REFERENCES anime (id) ON DELETE CASCADE,
    kind         TEXT NOT NULL CHECK (kind IN ('R', 'S', 'C', 'T', 'P', 'O')),
    number       INTEGER NOT NULL CHECK (number > 0),
    anidb_eid    INTEGER CHECK (anidb_eid IS NULL OR anidb_eid > 0),
    title        TEXT,
    title_romaji TEXT,
    title_native TEXT,
    UNIQUE (anime_id, kind, number)
);
CREATE UNIQUE INDEX episodes_eid ON episodes (anidb_eid) WHERE anidb_eid IS NOT NULL;

CREATE TABLE storage_roots (
    id                INTEGER PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE,
    kind              TEXT NOT NULL CHECK (kind IN ('library', 'mount')),
    path              TEXT NOT NULL UNIQUE CHECK (path LIKE '/%'),
    media_path        TEXT NOT NULL CHECK (media_path LIKE '/%'),
    -- managed = 0: an external tree Kura only reads.
    managed           INTEGER NOT NULL DEFAULT 0 CHECK (managed IN (0, 1)),
    sentinel          TEXT NOT NULL DEFAULT '',
    allow_same_device INTEGER NOT NULL DEFAULT 0 CHECK (allow_same_device IN (0, 1)),
    last_scan_at      TEXT,
    created_at        TEXT NOT NULL
);

-- One row per content file. rel_path is the path of the content itself
-- inside its storage root, never the path of a link to it.
CREATE TABLE media_assets (
    id              INTEGER PRIMARY KEY,
    storage_root_id INTEGER NOT NULL REFERENCES storage_roots (id),
    rel_path        TEXT NOT NULL,
    size            INTEGER NOT NULL DEFAULT 0 CHECK (size >= 0),
    mtime           TEXT,
    state           TEXT NOT NULL CHECK (state IN ('available', 'missing', 'mount_unavailable', 'retired')),
    first_seen_at   TEXT NOT NULL,
    -- Written when the asset is first seen and whenever what was observed
    -- changes. For an unchanged available asset the last sighting is the
    -- storage root's last_scan_at.
    last_seen_at    TEXT NOT NULL,
    missing_since   TEXT,
    release         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(release)),
    resolution      INTEGER NOT NULL DEFAULT 0,
    release_version INTEGER NOT NULL DEFAULT 0,
    UNIQUE (storage_root_id, rel_path),
    CHECK ((state = 'missing') = (missing_since IS NOT NULL))
);
CREATE INDEX media_assets_state ON media_assets (state);

-- How an asset was discovered. One asset can have several library links.
CREATE TABLE asset_sources (
    id              INTEGER PRIMARY KEY,
    asset_id        INTEGER NOT NULL REFERENCES media_assets (id),
    storage_root_id INTEGER NOT NULL REFERENCES storage_roots (id),
    link_path       TEXT NOT NULL,
    -- The link target exactly as written; empty for a regular file.
    link_target     TEXT NOT NULL DEFAULT '',
    parsed          TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(parsed)),
    present         INTEGER NOT NULL DEFAULT 1 CHECK (present IN (0, 1)),
    first_seen_at   TEXT NOT NULL,
    last_seen_at    TEXT NOT NULL,
    UNIQUE (storage_root_id, link_path)
);
CREATE INDEX asset_sources_asset ON asset_sources (asset_id);

CREATE TABLE identifications (
    id               INTEGER PRIMARY KEY,
    asset_id         INTEGER NOT NULL REFERENCES media_assets (id),
    status           TEXT NOT NULL CHECK (status IN ('auto', 'review', 'confirmed', 'rejected', 'ignored')),
    tier             TEXT NOT NULL CHECK (tier IN ('verified', 'matched', 'inferred', 'weak')),
    confidence       REAL NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    manual           INTEGER NOT NULL DEFAULT 0 CHECK (manual IN (0, 1)),
    -- Kura never reads content, so nothing in this schema version can set it.
    content_verified INTEGER NOT NULL DEFAULT 0 CHECK (content_verified = 0),
    reason           TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    result_hash      TEXT NOT NULL DEFAULT '',
    current          INTEGER NOT NULL DEFAULT 1 CHECK (current IN (0, 1)),
    created_at       TEXT NOT NULL,
    decided_at       TEXT,
    superseded_by    INTEGER REFERENCES identifications (id),
    CHECK (status <> 'auto' OR tier <> 'weak'),
    CHECK (superseded_by IS NULL OR current = 0)
);
CREATE UNIQUE INDEX identifications_current ON identifications (asset_id) WHERE current = 1;
CREATE INDEX identifications_asset ON identifications (asset_id);
CREATE INDEX identifications_status ON identifications (status) WHERE current = 1;

CREATE TABLE identification_evidence (
    id                INTEGER PRIMARY KEY,
    identification_id INTEGER NOT NULL REFERENCES identifications (id) ON DELETE CASCADE,
    kind              TEXT NOT NULL,
    provenance        TEXT NOT NULL DEFAULT '',
    verdict           TEXT NOT NULL CHECK (verdict IN ('supports', 'conflicts', 'neutral')),
    weight            REAL NOT NULL DEFAULT 0,
    detail            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(detail)),
    candidates        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(candidates))
);
CREATE INDEX identification_evidence_ident ON identification_evidence (identification_id);

CREATE TABLE asset_episodes (
    asset_id          INTEGER NOT NULL REFERENCES media_assets (id),
    episode_id        INTEGER NOT NULL REFERENCES episodes (id),
    identification_id INTEGER NOT NULL REFERENCES identifications (id),
    percent_start     INTEGER NOT NULL DEFAULT 0 CHECK (percent_start >= 0 AND percent_start < 100),
    percent_end       INTEGER NOT NULL DEFAULT 100 CHECK (percent_end > 0 AND percent_end <= 100),
    UNIQUE (asset_id, episode_id),
    CHECK (percent_start < percent_end)
);
CREATE INDEX asset_episodes_episode ON asset_episodes (episode_id);

-- Remembered user corrections, applied by the identifier before its rule.
CREATE TABLE match_rules (
    id             INTEGER PRIMARY KEY,
    scope_kind     TEXT NOT NULL CHECK (scope_kind IN ('release_folder', 'title_group')),
    scope_value    TEXT NOT NULL,
    action         TEXT NOT NULL CHECK (action IN ('assign_anime', 'offset', 'ignore')),
    anidb_aid      INTEGER CHECK (anidb_aid IS NULL OR anidb_aid > 0),
    episode_offset INTEGER NOT NULL DEFAULT 0,
    note           TEXT NOT NULL DEFAULT '',
    enabled        INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at     TEXT NOT NULL,
    UNIQUE (scope_kind, scope_value, action),
    CHECK (action <> 'assign_anime' OR anidb_aid IS NOT NULL)
);

CREATE TABLE presentations (
    id             INTEGER PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    root_path      TEXT NOT NULL UNIQUE CHECK (root_path LIKE '/%'),
    mode           TEXT NOT NULL CHECK (mode IN ('anidb')),
    naming_options TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(naming_options)),
    created_at     TEXT NOT NULL
);

-- The publisher's Owned manifest. Changed only inside publish_journal commits.
CREATE TABLE published_links (
    presentation_id INTEGER NOT NULL REFERENCES presentations (id),
    rel_path        TEXT NOT NULL,
    key             TEXT NOT NULL,
    target          TEXT NOT NULL,
    PRIMARY KEY (presentation_id, rel_path)
);
CREATE INDEX published_links_key ON published_links (presentation_id, key);

CREATE TABLE published_files (
    presentation_id INTEGER NOT NULL REFERENCES presentations (id),
    rel_path        TEXT NOT NULL,
    key             TEXT NOT NULL DEFAULT '',
    checksum        TEXT NOT NULL,
    size            INTEGER NOT NULL CHECK (size >= 0),
    PRIMARY KEY (presentation_id, rel_path)
);

CREATE TABLE published_dirs (
    presentation_id INTEGER NOT NULL REFERENCES presentations (id),
    rel_path        TEXT NOT NULL,
    PRIMARY KEY (presentation_id, rel_path)
);

CREATE TABLE publish_journal (
    id              INTEGER PRIMARY KEY,
    presentation_id INTEGER NOT NULL REFERENCES presentations (id),
    op              TEXT NOT NULL CHECK (json_valid(op)),
    state           TEXT NOT NULL CHECK (state IN ('pending', 'committed', 'failed')),
    error           TEXT NOT NULL DEFAULT '',
    begun_at        TEXT NOT NULL,
    finished_at     TEXT,
    CHECK ((state = 'pending') = (finished_at IS NULL))
);
CREATE INDEX publish_journal_pending ON publish_journal (presentation_id, id) WHERE state = 'pending';

CREATE TABLE jobs (
    id           INTEGER PRIMARY KEY,
    kind         TEXT NOT NULL,
    dedupe_key   TEXT NOT NULL,
    payload      TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload)),
    state        TEXT NOT NULL CHECK (state IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    attempts     INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    max_attempts INTEGER NOT NULL DEFAULT 3 CHECK (max_attempts > 0),
    run_after    TEXT NOT NULL,
    lease_owner  TEXT NOT NULL DEFAULT '',
    lease_until  TEXT,
    -- Incremented on every lease. A worker must present the epoch it was
    -- given; a stale worker's writes match no row.
    lease_epoch  INTEGER NOT NULL DEFAULT 0,
    last_error   TEXT NOT NULL DEFAULT '',
    result       TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(result)),
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    finished_at  TEXT
);
CREATE UNIQUE INDEX jobs_dedupe_active ON jobs (dedupe_key) WHERE state IN ('queued', 'running');
CREATE INDEX jobs_runnable ON jobs (state, run_after);

-- Append-only. Later feeds SSE and webhooks.
CREATE TABLE events (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    ts      TEXT NOT NULL,
    kind    TEXT NOT NULL,
    payload TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload))
);
CREATE INDEX events_kind ON events (kind, id);

CREATE TABLE io_counters (
    id                 INTEGER PRIMARY KEY,
    storage_root_id    INTEGER NOT NULL REFERENCES storage_roots (id),
    job_id             INTEGER REFERENCES jobs (id),
    taken_at           TEXT NOT NULL,
    readdir_calls      INTEGER NOT NULL DEFAULT 0,
    lstat_calls        INTEGER NOT NULL DEFAULT 0,
    stat_calls         INTEGER NOT NULL DEFAULT 0,
    readlink_calls     INTEGER NOT NULL DEFAULT 0,
    errors             INTEGER NOT NULL DEFAULT 0,
    not_exist          INTEGER NOT NULL DEFAULT 0,
    timeouts           INTEGER NOT NULL DEFAULT 0,
    latency_ns         INTEGER NOT NULL DEFAULT 0,
    content_opens      INTEGER NOT NULL DEFAULT 0,
    content_bytes_read INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX io_counters_root ON io_counters (storage_root_id, id);
