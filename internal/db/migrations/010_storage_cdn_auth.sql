ALTER TABLE storage_credentials ADD COLUMN cdn_auth_key_enc BLOB;
ALTER TABLE storage_credentials ADD COLUMN cdn_key_hint TEXT NOT NULL DEFAULT '';
