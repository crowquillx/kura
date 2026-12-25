-- The checksum of each cached image (2026-12-24).
--
-- A plan compares the checksum and size of every image with the owned
-- manifest. It used to read and hash every cached file to learn them; now it
-- reads them here and opens a file only to publish it.
--
-- checksum: hex SHA-256 of the cached file, '' when it is not known yet. The
--           first plan that needs the image reads it once and stores it, so
--           nothing is filled in here or at start-up.
ALTER TABLE metadata_images ADD COLUMN checksum TEXT NOT NULL DEFAULT '';
