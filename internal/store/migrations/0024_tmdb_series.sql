-- TMDB series records, for season posters (2026-12-05, ADR 0029).
--
-- One row per TMDB series Kura asked about: the reply of
-- GET /3/tv/{id} as it came, or not_found = 1 for a series TMDB does not
-- know. A row is used for 30 days and deleted when it is older than 180
-- days: TMDB's terms allow no longer cache of its data. The API key is
-- never stored here.
CREATE TABLE tmdb_series (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    fetched_at TEXT NOT NULL,
    not_found  INTEGER NOT NULL DEFAULT 0 CHECK (not_found IN (0, 1)),
    body       TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(body))
);
