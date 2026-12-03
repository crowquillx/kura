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

-- What Kura has done about an acquisition its backend keeps reporting
-- broken (Decypharr's repair health), and when:
--
-- broken_step:    '' nothing yet; 'checked' a recheck was asked for after
--                 the grace period; 'readded' the same release was added
--                 again; 'rechecked' a second recheck was asked for;
--                 'replace' still broken: the episodes are wanted and a
--                 replacement takes over the link once it is imported.
-- broken_step_at: when the step was taken; '' with no step.
--
-- Both are cleared when the backend stops reporting the entry broken.
ALTER TABLE acquisitions ADD COLUMN broken_step TEXT NOT NULL DEFAULT ''
    CHECK (broken_step IN ('', 'checked', 'readded', 'rechecked', 'replace'));
ALTER TABLE acquisitions ADD COLUMN broken_step_at TEXT NOT NULL DEFAULT '';
