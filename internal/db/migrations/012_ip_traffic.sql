-- Per-IP daily download traffic aggregation for monitoring & anti-abuse
CREATE TABLE IF NOT EXISTS ip_traffic_daily (
    day         TEXT NOT NULL,
    ip          TEXT NOT NULL,
    downloads   INTEGER NOT NULL DEFAULT 0,
    total_bytes INTEGER NOT NULL DEFAULT 0,
    oss_bytes   INTEGER NOT NULL DEFAULT 0,
    last_app_id TEXT NOT NULL DEFAULT '',
    last_file   TEXT NOT NULL DEFAULT '',
    last_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY(day, ip)
);
CREATE INDEX IF NOT EXISTS idx_ip_traffic_day_bytes ON ip_traffic_daily(day, total_bytes DESC);
