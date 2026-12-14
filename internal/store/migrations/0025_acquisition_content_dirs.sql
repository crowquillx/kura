-- The folders of an acquisition whose backend split the job (2026-12-05).
--
-- content_dirs: a JSON array of the folders, as Kura sees them, that
--               together hold the files of the job, when the backend put
--               them in more than one: Decypharr splits a multi-season
--               pack into one entry and one symlink folder per season
--               unless skip_multi_season is set. '[]' when content_path
--               alone holds the files.
ALTER TABLE acquisitions ADD COLUMN content_dirs TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(content_dirs));
