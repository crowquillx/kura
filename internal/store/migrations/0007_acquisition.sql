-- Acquisition (roadmap Phase 3): indexers, download backends, quality
-- profiles, monitors, acquisitions with their append-only history, the
-- blocklist and the audit of destructive backend calls.
--
-- Secrets (indexers.api_key, backends.secret) are stored as given: Kura must
-- send them, so they cannot be hashed. They are never returned by the API.
-- acquisitions.candidates holds download URLs, which can carry an indexer
-- key, and is never returned either.

CREATE TABLE indexers (
    id               INTEGER PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    kind             TEXT NOT NULL CHECK (kind IN ('prowlarr', 'torznab', 'newznab')),
    base_url         TEXT NOT NULL,
    api_key          TEXT NOT NULL DEFAULT '',
    enabled          INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    rss              INTEGER NOT NULL DEFAULT 1 CHECK (rss IN (0, 1)),
    priority         INTEGER NOT NULL DEFAULT 0,
    categories       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(categories)),
    rate_per_minute  INTEGER NOT NULL DEFAULT 30,
    rss_last_at      TEXT,
    rss_last_error   TEXT NOT NULL DEFAULT '',
    rss_last_items   INTEGER NOT NULL DEFAULT 0,
    rss_last_matched INTEGER NOT NULL DEFAULT 0,
    rss_last_grabbed INTEGER NOT NULL DEFAULT 0,
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

CREATE TABLE backends (
    id           INTEGER PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    kind         TEXT NOT NULL CHECK (kind IN ('decypharr-torrent', 'decypharr-usenet', 'sabnzbd', 'qbittorrent', 'manual')),
    base_url     TEXT NOT NULL DEFAULT '',
    username     TEXT NOT NULL DEFAULT '',
    secret       TEXT NOT NULL DEFAULT '',
    -- The one fixed category Kura adds under. Mandatory for Decypharr.
    category     TEXT NOT NULL DEFAULT 'kura',
    -- Where the backend's finished jobs appear, as Kura sees the path: the
    -- backend's download folder, or the directory itself for 'manual'.
    download_dir TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    -- uncached = 1: this instance is configured to download what the debrid
    -- cache does not hold. Kura sends a release here only after a
    -- not_cached answer elsewhere, and only when the profile allows it.
    uncached     INTEGER NOT NULL DEFAULT 0 CHECK (uncached IN (0, 1)),
    priority     INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL
);

CREATE TABLE quality_profiles (
    id             INTEGER PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    schema_version INTEGER NOT NULL CHECK (schema_version > 0),
    document       TEXT NOT NULL CHECK (json_valid(document)),
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL
);

-- One monitor per AniDB anime. The key is the AniDB ID, not the anime row:
-- an anime can be monitored before anything of it is in the library.
CREATE TABLE monitors (
    id             INTEGER PRIMARY KEY,
    anidb_aid      INTEGER NOT NULL UNIQUE CHECK (anidb_aid > 0),
    mode           TEXT NOT NULL CHECK (mode IN ('all', 'future', 'missing', 'existing_upgrades', 'selected', 'specials', 'none')),
    profile_id     INTEGER NOT NULL REFERENCES quality_profiles (id),
    -- For mode 'selected': a JSON list of {aid, kind, number}.
    episodes       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(episodes)),
    -- For mode 'future': the highest episode number per kind known when the
    -- monitor was created, as JSON {"R": 12}.
    baseline       TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(baseline)),
    enabled        INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    last_search_at TEXT,
    last_search    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(last_search)),
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL
);

CREATE TABLE acquisitions (
    id              INTEGER PRIMARY KEY,
    anidb_aid       INTEGER NOT NULL CHECK (anidb_aid > 0),
    monitor_id      INTEGER REFERENCES monitors (id) ON DELETE SET NULL,
    profile_id      INTEGER REFERENCES quality_profiles (id) ON DELETE SET NULL,
    backend_id      INTEGER REFERENCES backends (id),
    -- managed: Kura submitted it and may ask the backend to remove it.
    -- external: Kura found it and only reads it.
    ownership       TEXT NOT NULL CHECK (ownership IN ('managed', 'external')),
    state           TEXT NOT NULL CHECK (state IN ('pending', 'searching', 'submitted', 'processing', 'available', 'not_cached', 'failed',
                        'temporarily_unavailable', 'mount_unavailable', 'auth_failure', 'permanently_removed', 'replacement_pending', 'retired')),
    -- The state to return to when an auth_failure ends.
    resume_state    TEXT NOT NULL DEFAULT '',
    -- How far the import of an available acquisition has come.
    import_step     TEXT NOT NULL DEFAULT '' CHECK (import_step IN ('', 'imported', 'published', 'notified', 'settled')),
    protocol        TEXT NOT NULL CHECK (protocol IN ('torrent', 'usenet', 'manual')),
    info_hash       TEXT NOT NULL DEFAULT '',
    -- The backend's own job ID: the info hash, or an nzo_id.
    job_id          TEXT NOT NULL DEFAULT '',
    title           TEXT NOT NULL,
    -- The ordered candidate releases, each with its payload and decision.
    candidates      TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(candidates)),
    candidate_index INTEGER NOT NULL DEFAULT 0 CHECK (candidate_index >= 0),
    -- 1 once the current candidate has been sent to an uncached backend.
    uncached_tried  INTEGER NOT NULL DEFAULT 0 CHECK (uncached_tried IN (0, 1)),
    score           INTEGER NOT NULL DEFAULT 0,
    action          TEXT NOT NULL DEFAULT 'grab' CHECK (action IN ('grab', 'upgrade', 'manual')),
    content_path    TEXT NOT NULL DEFAULT '',
    -- Consecutive reconciliation passes that found a target missing.
    missing_checks  INTEGER NOT NULL DEFAULT 0,
    -- Advance runs that ended in an error since the last retry. At the limit
    -- the acquisition fails for good, so nothing is tried forever.
    errors          INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);
CREATE INDEX acquisitions_state ON acquisitions (state);
CREATE INDEX acquisitions_anime ON acquisitions (anidb_aid);
-- A backend holds one entry per info hash (Decypharr: globally), so one
-- live acquisition per hash.
CREATE UNIQUE INDEX acquisitions_live_hash ON acquisitions (info_hash)
    WHERE info_hash <> '' AND state NOT IN ('failed', 'retired', 'permanently_removed');

-- The episodes an acquisition was made for. in_flight is 1 while the
-- acquisition is on its way (pending, searching, submitted, processing,
-- not_cached): the unique index is what stops two grabs for one episode.
CREATE TABLE acquisition_episodes (
    acquisition_id INTEGER NOT NULL REFERENCES acquisitions (id) ON DELETE CASCADE,
    anidb_aid      INTEGER NOT NULL,
    kind           TEXT NOT NULL CHECK (kind IN ('R', 'S', 'C', 'T', 'P', 'O')),
    number         INTEGER NOT NULL CHECK (number > 0),
    in_flight      INTEGER NOT NULL DEFAULT 1 CHECK (in_flight IN (0, 1)),
    PRIMARY KEY (acquisition_id, anidb_aid, kind, number)
);
CREATE UNIQUE INDEX acquisition_episodes_in_flight ON acquisition_episodes (anidb_aid, kind, number) WHERE in_flight = 1;

-- Append-only: one row per state transition, with its cause.
CREATE TABLE acquisition_history (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    acquisition_id INTEGER NOT NULL REFERENCES acquisitions (id) ON DELETE CASCADE,
    ts             TEXT NOT NULL,
    from_state     TEXT NOT NULL,
    to_state       TEXT NOT NULL,
    cause          TEXT NOT NULL,
    detail         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(detail))
);
CREATE INDEX acquisition_history_acq ON acquisition_history (acquisition_id, id);
CREATE TRIGGER acquisition_history_no_update BEFORE UPDATE ON acquisition_history
BEGIN
    SELECT RAISE(ABORT, 'acquisition_history is append-only');
END;

CREATE TABLE blocklist (
    id             INTEGER PRIMARY KEY,
    -- "btih:<hash>" or "guid:<indexer>:<guid>".
    key            TEXT NOT NULL,
    title          TEXT NOT NULL DEFAULT '',
    reason         TEXT NOT NULL,
    detail         TEXT NOT NULL DEFAULT '',
    acquisition_id INTEGER REFERENCES acquisitions (id) ON DELETE SET NULL,
    created_at     TEXT NOT NULL,
    -- NULL: until a person removes it.
    expires_at     TEXT
);
CREATE INDEX blocklist_key ON blocklist (key);

-- Append-only: every call that asks a backend to cancel, forget or remove
-- something, before and after it is made.
CREATE TABLE backend_audit (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    ts             TEXT NOT NULL,
    backend_id     INTEGER,
    backend        TEXT NOT NULL,
    acquisition_id INTEGER,
    action         TEXT NOT NULL CHECK (action IN ('cancel', 'forget', 'remove')),
    job_id         TEXT NOT NULL DEFAULT '',
    info_hash      TEXT NOT NULL DEFAULT '',
    reason         TEXT NOT NULL,
    outcome        TEXT NOT NULL CHECK (outcome IN ('requested', 'ok', 'error', 'refused')),
    error          TEXT NOT NULL DEFAULT ''
);
CREATE TRIGGER backend_audit_no_update BEFORE UPDATE ON backend_audit
BEGIN
    SELECT RAISE(ABORT, 'backend_audit is append-only');
END;
CREATE TRIGGER backend_audit_no_delete BEFORE DELETE ON backend_audit
BEGIN
    SELECT RAISE(ABORT, 'backend_audit is append-only');
END;

-- What an acquired file carries beyond a scanned one: the info hash of the
-- release it came from, the acquisition, the quality score its release got
-- under the profile it was grabbed with (NULL: never scored), and the
-- identification hints (search context, manifest evidence) to use again
-- when the asset is re-identified.
ALTER TABLE media_assets ADD COLUMN info_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE media_assets ADD COLUMN acquisition_id INTEGER REFERENCES acquisitions (id) ON DELETE SET NULL;
ALTER TABLE media_assets ADD COLUMN quality_score INTEGER;
ALTER TABLE media_assets ADD COLUMN ident_hints TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(ident_hints));
CREATE INDEX media_assets_acquisition ON media_assets (acquisition_id) WHERE acquisition_id IS NOT NULL;
