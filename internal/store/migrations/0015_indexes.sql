-- Indexes found with EXPLAIN QUERY PLAN on the dashboard, library, review
-- and wanted queries, on the synthetic library of 50,000 assets
-- (docs/testing.md, "Store size and route timings").
--
-- The dashboard counts current identifications by status and tier, and the
-- review queue counts them by reason. Both read the partial index on
-- (status) and then fetched every row for the other columns. One index
-- that holds all three answers both from the index alone, and gives the
-- review queue its rows in the order of its first sort key.
DROP INDEX identifications_status;
CREATE INDEX identifications_status ON identifications (status, reason, tier) WHERE current = 1;

-- "Which published links point at this file?" is asked once per file of an
-- anime by the wanted set, by a search and before an acquisition is
-- retired, and read every published link each time.
CREATE INDEX published_links_target ON published_links (target);
