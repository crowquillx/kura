-- A match rule may name the season the file it was remembered from states.
-- A pack can hold several seasons in one folder ("[Group] S1 - 01",
-- "[Group] S2 - 01"); assigning a season 2 file to the sequel must not pin
-- the sequel for the season 1 files beside it. season -1 is a rule for every
-- file of the scope, the meaning every rule had before.
--
-- The season joins the unique key, so one folder can hold a rule per stated
-- season. SQLite cannot change a table's constraints, so the table is
-- rebuilt. No table references match_rules, and every row keeps its id.

CREATE TABLE match_rules_new (
    id             INTEGER PRIMARY KEY,
    scope_kind     TEXT NOT NULL CHECK (scope_kind IN ('release_folder', 'title_group')),
    scope_value    TEXT NOT NULL,
    action         TEXT NOT NULL CHECK (action IN ('assign_anime', 'offset', 'ignore')),
    anidb_aid      INTEGER CHECK (anidb_aid IS NULL OR anidb_aid > 0),
    episode_offset INTEGER NOT NULL DEFAULT 0,
    note           TEXT NOT NULL DEFAULT '',
    enabled        INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at     TEXT NOT NULL,
    -- The season a file's name must state for the rule to apply to it, or
    -- -1 for every file. A file that states no season is always in scope.
    season         INTEGER NOT NULL DEFAULT -1 CHECK (season >= -1),
    UNIQUE (scope_kind, scope_value, action, season),
    CHECK (action <> 'assign_anime' OR anidb_aid IS NOT NULL)
);
INSERT INTO match_rules_new (id, scope_kind, scope_value, action, anidb_aid, episode_offset, note, enabled, created_at)
SELECT id, scope_kind, scope_value, action, anidb_aid, episode_offset, note, enabled, created_at FROM match_rules;
DROP TABLE match_rules;
ALTER TABLE match_rules_new RENAME TO match_rules;
