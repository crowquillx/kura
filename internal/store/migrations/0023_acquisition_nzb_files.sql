-- The file list of the NZB a usenet acquisition was submitted with, and
-- what Kura made of it (2026-12-03, ADR 0028).
--
-- nzb_files:      a JSON array of {"name", "size", "index"}, one element
--                 per file the NZB names, in the order of the NZB's <file>
--                 elements (usually the posting order). index is the
--                 position of the <file> element among all of them,
--                 counting from 0, including files whose subject quotes no
--                 name. '[]' when Kura did not read the NZB: a torrent, a
--                 grab submitted by its link, an acquisition from before
--                 this migration. The NZB's link is never stored here.
-- nzb_obfuscated: 1 when the NZB is an obfuscated pack: at least two of
--                 its video files have scrambled names.
-- last_resort:    1 when every other candidate failed and the acquisition
--                 went back to an obfuscated pack it had passed over
--                 (search.obfuscated_packs = avoid). Cleared by a retry.
ALTER TABLE acquisitions ADD COLUMN nzb_files TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(nzb_files));
ALTER TABLE acquisitions ADD COLUMN nzb_obfuscated INTEGER NOT NULL DEFAULT 0 CHECK (nzb_obfuscated IN (0, 1));
ALTER TABLE acquisitions ADD COLUMN last_resort INTEGER NOT NULL DEFAULT 0 CHECK (last_resort IN (0, 1));
