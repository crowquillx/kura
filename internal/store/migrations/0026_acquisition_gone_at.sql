-- When a backend first answered that it no longer knows an acquisition's
-- job (2026-12-05).
--
-- gone_at: the time of the first such answer in a row, '' when the last
--          answer found the job. A job is given up only when the backend
--          keeps not knowing it for a while: Decypharr answers with an
--          empty list while it starts, and SABnzbd moves a job from the
--          queue to the history between two requests.
ALTER TABLE acquisitions ADD COLUMN gone_at TEXT NOT NULL DEFAULT '';
