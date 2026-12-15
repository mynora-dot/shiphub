-- 1. Phased rollout percentage for releases (1-100, default 100 = full rollout)
ALTER TABLE releases ADD COLUMN rollout_percent INTEGER NOT NULL DEFAULT 100;

-- 2. Dynamic IP blacklist to block abusive CDN/download traffic
CREATE TABLE IF NOT EXISTS ip_blacklist (
    ip         TEXT PRIMARY KEY,
    reason     TEXT NOT NULL DEFAULT '',
    expires_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- 3. Alert notification channels (Feishu, DingTalk, WeCom, Telegram, Bark, Webhook)
CREATE TABLE IF NOT EXISTS alert_channels (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT NOT NULL,
    kind         TEXT NOT NULL, -- feishu | dingtalk | wecom | bark | webhook
    webhook_url  TEXT NOT NULL,
    events_json  TEXT NOT NULL DEFAULT '["sync_failed","ssl_expiring","cdn_probe_failed","rate_limit"]',
    enabled      INTEGER NOT NULL DEFAULT 1,
    last_sent_at DATETIME,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- 4. Periodic storage/CDN probe history
CREATE TABLE IF NOT EXISTS probe_history (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    provider_id   TEXT NOT NULL,
    ok            INTEGER NOT NULL,
    latency_ms    INTEGER NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    checked_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_probe_history_provider ON probe_history(provider_id, checked_at DESC);

-- 5. Crash group triage status (open | resolved | ignored)
CREATE TABLE IF NOT EXISTS crash_group_status (
    fingerprint TEXT PRIMARY KEY,
    app_id      TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'open',
    updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
