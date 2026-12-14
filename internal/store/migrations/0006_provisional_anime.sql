-- A provisional anime (anidb_aid NULL, provisional = 1) is created by a
-- person for a show the datasets do not know. episode_count is what that
-- person said about its length; it fixes the zero padding of published
-- names until the anime is bound to an AniDB entry. NULL means unknown.
ALTER TABLE anime ADD COLUMN episode_count INTEGER CHECK (episode_count IS NULL OR episode_count > 0);
