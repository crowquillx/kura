-- Findings about library source links. A finding says that one link is
-- wrong although the asset's identity is not in doubt: "this library link
-- points at the wrong file". Rows are never deleted; a finding that no
-- longer holds gets resolved_at.
CREATE TABLE asset_source_findings (
    id              INTEGER PRIMARY KEY,
    asset_source_id INTEGER NOT NULL REFERENCES asset_sources (id),
    asset_id        INTEGER NOT NULL REFERENCES media_assets (id),
    kind            TEXT NOT NULL CHECK (kind IN ('wrong_link')),
    -- The episodes the link claims, and the episodes the file is, as JSON
    -- lists of {aid, kind, number}.
    claimed         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(claimed)),
    actual          TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(actual)),
    detected_at     TEXT NOT NULL,
    resolved_at     TEXT
);
CREATE UNIQUE INDEX asset_source_findings_open ON asset_source_findings (asset_source_id, kind) WHERE resolved_at IS NULL;
CREATE INDEX asset_source_findings_asset ON asset_source_findings (asset_id);
