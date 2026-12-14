-- Retention for the event log. Events stay append-only: UPDATE is still
-- refused, and DELETE is refused for every row at or above the low-water
-- mark in events_retention. Pruning raises the mark and deletes below it in
-- one transaction, so a stray DELETE cannot remove a retained event and the
-- table itself records how far the log has been cut. The mark only rises.
CREATE TABLE events_retention (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    -- Events with an ID below this may be deleted.
    prune_before_id INTEGER NOT NULL DEFAULT 0 CHECK (prune_before_id >= 0),
    updated_at      TEXT NOT NULL DEFAULT ''
);
INSERT INTO events_retention (id, prune_before_id) VALUES (1, 0);

CREATE TRIGGER events_retention_monotonic BEFORE UPDATE ON events_retention
WHEN NEW.prune_before_id < OLD.prune_before_id
BEGIN
    SELECT RAISE(ABORT, 'the event retention mark only rises');
END;

CREATE TRIGGER events_retention_no_delete BEFORE DELETE ON events_retention
BEGIN
    SELECT RAISE(ABORT, 'events_retention holds exactly one row');
END;

DROP TRIGGER events_no_delete;

CREATE TRIGGER events_no_delete BEFORE DELETE ON events
WHEN OLD.id >= (SELECT prune_before_id FROM events_retention WHERE id = 1)
BEGIN
    SELECT RAISE(ABORT, 'events is append-only');
END;

CREATE INDEX jobs_finished ON jobs (finished_at) WHERE finished_at IS NOT NULL;
