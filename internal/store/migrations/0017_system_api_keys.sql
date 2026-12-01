-- An API key may have no owning user. `kura apikey create` makes such a
-- "system" key from the command line, so a deployment can hand a key to a
-- script or a media-server plugin before any web account exists. user_id
-- NULL is that key; a key made through the API keeps its user, and is still
-- deleted with it.
--
-- SQLite cannot drop NOT NULL from a column, so the table is rebuilt. No
-- table references api_keys, and every row is copied with its id.

CREATE TABLE api_keys_new (
    id           INTEGER PRIMARY KEY,
    -- NULL: a system key, created with `kura apikey create`.
    user_id      INTEGER REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    -- The first characters of the key, shown so a person can tell keys apart.
    prefix       TEXT NOT NULL,
    key_hash     TEXT NOT NULL UNIQUE CHECK (length(key_hash) = 64),
    created_at   TEXT NOT NULL,
    last_used_at TEXT,
    revoked_at   TEXT,
    -- A JSON list of scope names. An empty list is a key without limits.
    scopes       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(scopes))
);
INSERT INTO api_keys_new (id, user_id, name, prefix, key_hash, created_at, last_used_at, revoked_at, scopes)
SELECT id, user_id, name, prefix, key_hash, created_at, last_used_at, revoked_at, scopes FROM api_keys;
DROP TABLE api_keys;
ALTER TABLE api_keys_new RENAME TO api_keys;
CREATE INDEX api_keys_user ON api_keys (user_id);
