CREATE TABLE IF NOT EXISTS storage_credentials (
    provider_id           TEXT PRIMARY KEY,
    access_key_id_enc     BLOB NOT NULL,
    access_key_secret_enc BLOB NOT NULL,
    session_token_enc     BLOB,
    key_id_hint           TEXT NOT NULL DEFAULT '',
    updated_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
