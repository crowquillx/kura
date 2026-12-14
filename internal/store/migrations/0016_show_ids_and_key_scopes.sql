-- Show IDs in tvshow.nfo, and API key scopes.
--
-- A presentation says which provider ID the tvshow.nfo of its shows
-- carries: 'none' (the behaviour before this migration), 'synthetic_imdb'
-- (an IMDb-shaped ID no real title has) or 'tmdb' (the TMDB series of the
-- show's first member). A show may override it; '' on a show means "as the
-- presentation says". See ADR 0022.
ALTER TABLE presentations ADD COLUMN show_id_mode TEXT NOT NULL DEFAULT 'none'
    CHECK (show_id_mode IN ('none', 'synthetic_imdb', 'tmdb'));

ALTER TABLE presentation_shows ADD COLUMN show_id_mode TEXT NOT NULL DEFAULT ''
    CHECK (show_id_mode IN ('', 'none', 'synthetic_imdb', 'tmdb'));

-- The synthetic ID of a show: "tt9", the installation's three-digit salt
-- and the show's row ID in six digits. It is written when the show first
-- needs one and is never changed afterwards, whatever the mode becomes.
ALTER TABLE presentation_shows ADD COLUMN synthetic_imdb TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX presentation_shows_synthetic_imdb ON presentation_shows (synthetic_imdb) WHERE synthetic_imdb <> '';

-- The scopes of an API key, a JSON list of names. An empty list is a key
-- without limits, which is what every key was before this migration.
ALTER TABLE api_keys ADD COLUMN scopes TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(scopes));
