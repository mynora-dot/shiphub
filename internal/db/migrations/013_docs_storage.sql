-- Track OSS storage provider and object key for indexed Docs & MCP documents
ALTER TABLE docs_files ADD COLUMN storage_provider TEXT NOT NULL DEFAULT 'local';
ALTER TABLE docs_files ADD COLUMN object_key TEXT NOT NULL DEFAULT '';
