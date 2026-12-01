-- An asset no library link points at any more.
--
-- The importer sets it for an asset on a mount that Kura did not acquire
-- and whose last library link was removed or pointed at another file: the
-- external manager no longer uses the file. It is cleared when a link to
-- the asset is seen again and when an acquisition takes the asset. The
-- planner prefers a referenced asset over an unreferenced one.
ALTER TABLE media_assets ADD COLUMN unreferenced INTEGER NOT NULL DEFAULT 0 CHECK (unreferenced IN (0, 1));
