CREATE INDEX IF NOT EXISTS idx_crash_reports_retention ON crash_reports(created_at);
ALTER TABLE release_assets ADD COLUMN provider_revision TEXT NOT NULL DEFAULT '';
