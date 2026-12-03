-- Remote storage reliability (2026-12-03).
--
-- What a backend last reported for an acquisition's current job, so that a
-- job whose progress stops changing is noticed however far it came, and a
-- job that is complete at the backend but never resolves on the mount is
-- given up after a deadline. All three are reset when a job is submitted.
--
-- progress:    the last progress the backend reported (0..1); -1 before
--              the first report.
-- progress_at: when that progress was first seen; the stall clock. Set to
--              the submission time when the job is submitted.
-- complete_at: when the backend first reported the job complete; '' until
--              then. The resolve deadline counts from it.
ALTER TABLE acquisitions ADD COLUMN progress REAL NOT NULL DEFAULT -1;
ALTER TABLE acquisitions ADD COLUMN progress_at TEXT NOT NULL DEFAULT '';
ALTER TABLE acquisitions ADD COLUMN complete_at TEXT NOT NULL DEFAULT '';
