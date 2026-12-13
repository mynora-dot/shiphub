CREATE TABLE IF NOT EXISTS github_tokens (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    owner_hint  TEXT NOT NULL DEFAULT '',
    token_enc   BLOB NOT NULL,
    token_hint  TEXT NOT NULL DEFAULT '',
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
