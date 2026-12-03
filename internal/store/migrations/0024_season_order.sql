-- Season order of franchise shows (ADR 0027).
--
-- A presentation's season order is 'release' (a plan renumbers a show
-- whose season numbers are not in the order of release, ADR 0027) or
-- 'frozen' (only the explicit renumber does, as ADR 0015 decided). Every
-- presentation starts in 'release': that is what the owner asked for.
ALTER TABLE presentations ADD COLUMN season_order TEXT NOT NULL DEFAULT 'release'
    CHECK (season_order IN ('release', 'frozen'));

-- A show's own order: 'release' follows the presentation; 'manual' is an
-- order a person set (PUT .../season-order, or a placement with a season
-- number), which no plan changes.
ALTER TABLE presentation_shows ADD COLUMN season_order TEXT NOT NULL DEFAULT 'release'
    CHECK (season_order IN ('release', 'manual'));

-- When a plan last renumbered the show into the order of release; '' when
-- none ever did.
ALTER TABLE presentation_shows ADD COLUMN reordered_at TEXT NOT NULL DEFAULT '';
