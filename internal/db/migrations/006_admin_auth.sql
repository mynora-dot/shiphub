CREATE TABLE admin_users (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    totp_secret_enc BLOB,
    totp_enabled INTEGER NOT NULL DEFAULT 0 CHECK (totp_enabled IN (0, 1)),
    recovery_codes_json TEXT NOT NULL DEFAULT '[]',
    totp_last_step INTEGER NOT NULL DEFAULT -1,
    auth_version INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK ((totp_enabled = 0 AND totp_secret_enc IS NULL) OR
           (totp_enabled = 1 AND totp_secret_enc IS NOT NULL))
);
