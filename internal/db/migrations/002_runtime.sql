ALTER TABLE releases ADD COLUMN upstream_yanked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE releases ADD COLUMN admin_yanked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE release_assets ADD COLUMN sha512 TEXT NOT NULL DEFAULT '';
ALTER TABLE release_assets ADD COLUMN source_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE store_assets ADD COLUMN manifest_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE store_assets ADD COLUMN source_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE store_assets ADD COLUMN source_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE docs_files ADD COLUMN blob_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE docs_files ADD COLUMN metadata_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE sync_jobs ADD COLUMN event_json TEXT NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS idx_sync_jobs_queue ON sync_jobs(status, id);
CREATE TABLE webhook_receipts (
    delivery TEXT PRIMARY KEY,
    event TEXT NOT NULL,
    repository TEXT NOT NULL,
    action TEXT NOT NULL,
    jobs INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE daily_metrics (
    day TEXT NOT NULL,
    metric TEXT NOT NULL,
    count INTEGER NOT NULL,
    PRIMARY KEY(day, metric)
);
CREATE TABLE doc_project_sync (
    project_id TEXT PRIMARY KEY,
    repo TEXT NOT NULL,
    synced_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
