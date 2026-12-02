-- File lookups ask ani.zip's file-record API (files.ani.zip) before AniDB's
-- UDP API (ADR 0023). The two channels share one row per (ED2K, exact
-- size): the columns added here are the ani.zip side, the existing ones
-- stay the AniDB UDP side, and `state` stays the outcome of the lookup as
-- a whole.
--
-- anizip_state:
--   'pending'    ani.zip was never asked;
--   'not_found'  ani.zip answered 404; asked again at anizip_next_attempt_at
--                on the schedule the UDP side uses, which ends;
--   'no_record'  the end of that schedule; never asked again;
--   'mismatch'   ani.zip returned a record whose size or ED2K is not the
--                file's; anizip_note says which. Never asked again;
--   'unresolved' ani.zip returned a matching record whose episode IDs Kura
--                cannot translate to coordinates yet; the record is kept in
--                anizip_record and tried again at anizip_next_attempt_at
--                without a request to the file API;
--   'found'      the record is the lookup's result (state = 'found',
--                source = 'anizip-files').
--
-- AniDB's UDP API is asked only about rows ani.zip does not hold a record
-- for ('not_found', 'no_record', 'mismatch'), or about every row while the
-- ani.zip channel is off.
ALTER TABLE anidb_file_lookups ADD COLUMN anizip_state TEXT NOT NULL DEFAULT 'pending'
    CHECK (anizip_state IN ('pending', 'found', 'not_found', 'no_record', 'mismatch', 'unresolved'));
ALTER TABLE anidb_file_lookups ADD COLUMN anizip_attempts INTEGER NOT NULL DEFAULT 0 CHECK (anizip_attempts >= 0);
ALTER TABLE anidb_file_lookups ADD COLUMN anizip_last_attempt_at TEXT;
ALTER TABLE anidb_file_lookups ADD COLUMN anizip_next_attempt_at TEXT;
-- The parsed file record as ani.zip returned it.
ALTER TABLE anidb_file_lookups ADD COLUMN anizip_record TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(anizip_record));
ALTER TABLE anidb_file_lookups ADD COLUMN anizip_note TEXT NOT NULL DEFAULT '';
-- Who supplied the record of a found lookup: 'anidb-udp' or 'anizip-files'.
ALTER TABLE anidb_file_lookups ADD COLUMN source TEXT NOT NULL DEFAULT '';
UPDATE anidb_file_lookups SET source = 'anidb-udp' WHERE state = 'found';

-- The limiter state of the ani.zip file channel (requests used today, the
-- back-off in force) is one more row of anidb_state, channel
-- 'anizip_files': that table is the persisted limiter state of every
-- file-record and metadata channel, whatever its name says.
