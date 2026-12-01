-- The long strings an identification's evidence refers to (a library link
-- path, the release name) are stored once per identification instead of
-- once per evidence row. origins is a JSON list of them; an evidence row
-- whose provenance names one holds "<scheme>:" followed by the unit
-- separator (0x1F) and the index. Rows written before this migration hold
-- the full text and an empty list, and read the same.
ALTER TABLE identifications ADD COLUMN origins TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(origins));
