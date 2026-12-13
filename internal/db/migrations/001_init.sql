-- 1. 托管应用镜像表（以 apps.yaml 为配置源，此表保存运行态元数据与更新策略）
CREATE TABLE IF NOT EXISTS apps (
    id                    TEXT PRIMARY KEY,              -- 如 music-hub
    name                  TEXT NOT NULL,
    description           TEXT NOT NULL DEFAULT '',
    icon                  TEXT NOT NULL DEFAULT '',
    icon_url              TEXT NOT NULL DEFAULT '',
    repo                  TEXT NOT NULL,
    is_private            INTEGER NOT NULL DEFAULT 0,
    storage_provider      TEXT NOT NULL DEFAULT 'local',
    enabled               INTEGER NOT NULL DEFAULT 1,
    min_supported_json    TEXT NOT NULL DEFAULT '{}',    -- 按平台最低可用版本 {"android":"1.1.0","windows":"1.0.0"}
    last_release_sync_at  DATETIME,
    last_assets_sync_at   DATETIME,
    last_docs_sync_at     DATETIME,
    created_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- 2. 应用版本发布表（同步自 GitHub Releases）
CREATE TABLE IF NOT EXISTS releases (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id                TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    github_release_id     INTEGER NOT NULL,
    tag_name              TEXT NOT NULL,                 -- 如 v1.2.0
    version               TEXT NOT NULL,                 -- 规范化 SemVer，如 1.2.0
    channel               TEXT NOT NULL DEFAULT 'stable',-- stable | beta
    title                 TEXT NOT NULL DEFAULT '',
    changelog             TEXT NOT NULL DEFAULT '',
    is_prerelease         INTEGER NOT NULL DEFAULT 0,
    force_update          INTEGER NOT NULL DEFAULT 0,    -- 管理员可手工标记强制更新
    status                TEXT NOT NULL DEFAULT 'active',-- active | yanked | draft
    published_at          DATETIME NOT NULL,
    synced_at             DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(app_id, github_release_id),
    UNIQUE(app_id, tag_name)
);
CREATE INDEX IF NOT EXISTS idx_releases_app_channel ON releases(app_id, channel, status, published_at DESC);

-- 3. 版本构建产物表（对应 GitHub Release Assets）
CREATE TABLE IF NOT EXISTS release_assets (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    release_id            INTEGER NOT NULL REFERENCES releases(id) ON DELETE CASCADE,
    app_id                TEXT NOT NULL,
    github_asset_id       INTEGER NOT NULL,
    file_name             TEXT NOT NULL,
    platform              TEXT NOT NULL,                 -- android | ios | macos | windows | linux | universal
    arch                  TEXT NOT NULL DEFAULT 'universal', -- arm64 | x64 | x86 | universal
    file_format           TEXT NOT NULL DEFAULT '',      -- apk | ipa | dmg | exe | msi | appimage | zip
    content_type          TEXT NOT NULL DEFAULT 'application/octet-stream',
    size_bytes            INTEGER NOT NULL DEFAULT 0,
    sha256                TEXT NOT NULL DEFAULT '',
    signature             TEXT NOT NULL DEFAULT '',      -- Tauri / Sparkle 可选签名内容
    github_api_url        TEXT NOT NULL,                 -- 私有仓库代理回源 API URL
    storage_provider      TEXT NOT NULL DEFAULT 'local', -- 路由决策后的实际存储驱动
    object_key            TEXT NOT NULL DEFAULT '',      -- OSS 对象 Key 或本地缓存相对路径
    sync_status           TEXT NOT NULL DEFAULT 'pending', -- pending | syncing | synced | failed
    sync_error            TEXT NOT NULL DEFAULT '',
    download_count        INTEGER NOT NULL DEFAULT 0,
    created_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(release_id, github_asset_id)
);
CREATE INDEX IF NOT EXISTS idx_release_assets_lookup ON release_assets(app_id, platform, arch, release_id);

-- 4. 通用资源商店注册表（Asset Registry）
CREATE TABLE IF NOT EXISTS store_assets (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    asset_id              TEXT NOT NULL,                 -- manifest.id，如 smoked-obsidian-glass
    app_id                TEXT NOT NULL,                 -- 具体 app_id 或 '*'（当 scope='shared'）
    scope                 TEXT NOT NULL,                 -- app_exclusive | shared
    category              TEXT NOT NULL,                 -- theme | font | plugin | rule
    name                  TEXT NOT NULL,
    version               TEXT NOT NULL,
    author                TEXT NOT NULL DEFAULT '',
    description           TEXT NOT NULL DEFAULT '',
    platforms_json        TEXT NOT NULL DEFAULT '[]',    -- ["android","ios"]
    tags_json             TEXT NOT NULL DEFAULT '[]',    -- ["dark","glass"]
    min_app_version       TEXT NOT NULL DEFAULT '',
    max_app_version       TEXT NOT NULL DEFAULT '',
    icon                  TEXT NOT NULL DEFAULT '',      -- Lucide 图标名
    icon_url              TEXT NOT NULL DEFAULT '',      -- 托管后的图标访问路径
    preview_json          TEXT NOT NULL DEFAULT '{}',    -- swatches, screenshots 等
    payload_json          TEXT NOT NULL DEFAULT '{}',    -- 品类专属扩展字段
    artifact_file         TEXT NOT NULL,
    artifact_size_bytes   INTEGER NOT NULL DEFAULT 0,
    artifact_sha256       TEXT NOT NULL,
    storage_provider      TEXT NOT NULL DEFAULT 'local',
    object_key            TEXT NOT NULL DEFAULT '',
    source_repo           TEXT NOT NULL,
    source_path           TEXT NOT NULL,                 -- 仓库内目录路径
    source_commit_sha     TEXT NOT NULL DEFAULT '',
    download_count        INTEGER NOT NULL DEFAULT 0,
    status                TEXT NOT NULL DEFAULT 'active',-- active | archived | invalid
    manifest_updated_at   DATETIME NOT NULL,
    synced_at             DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(app_id, category, asset_id)
);
CREATE INDEX IF NOT EXISTS idx_store_assets_query ON store_assets(scope, app_id, category, status);
CREATE INDEX IF NOT EXISTS idx_store_assets_updated ON store_assets(manifest_updated_at DESC);

-- 5. 聚合文档表（面向 AI MCP 与 Web 文档中心）
CREATE TABLE IF NOT EXISTS docs_files (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id            TEXT NOT NULL,                 -- app_id 或 'global'
    repo                  TEXT NOT NULL,
    path                  TEXT NOT NULL,                 -- 如 docs/TECH_DESIGN.md
    title                 TEXT NOT NULL DEFAULT '',
    content               TEXT NOT NULL,
    content_hash          TEXT NOT NULL,                 -- 内容 SHA256，用于跳过无变更重建
    commit_sha            TEXT NOT NULL DEFAULT '',
    line_count            INTEGER NOT NULL DEFAULT 0,
    size_bytes            INTEGER NOT NULL DEFAULT 0,
    updated_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, path)
);
CREATE INDEX IF NOT EXISTS idx_docs_project ON docs_files(project_id, path);

-- 6. SQLite FTS5 全文检索虚拟表（trigram 分词器天然支持中文与英文子串检索）
CREATE VIRTUAL TABLE IF NOT EXISTS docs_fts USING fts5(
    project_id UNINDEXED,
    path,
    title,
    content,
    content='docs_files',
    content_rowid='id',
    tokenize='trigram'
);

-- FTS5 同步触发器
CREATE TRIGGER IF NOT EXISTS docs_files_ai AFTER INSERT ON docs_files BEGIN
    INSERT INTO docs_fts(rowid, project_id, path, title, content)
    VALUES (new.id, new.project_id, new.path, new.title, new.content);
END;

CREATE TRIGGER IF NOT EXISTS docs_files_ad AFTER DELETE ON docs_files BEGIN
    INSERT INTO docs_fts(docs_fts, rowid, project_id, path, title, content)
    VALUES ('delete', old.id, old.project_id, old.path, old.title, old.content);
END;

CREATE TRIGGER IF NOT EXISTS docs_files_au AFTER UPDATE ON docs_files BEGIN
    INSERT INTO docs_fts(docs_fts, rowid, project_id, path, title, content)
    VALUES ('delete', old.id, old.project_id, old.path, old.title, old.content);
    INSERT INTO docs_fts(rowid, project_id, path, title, content)
    VALUES (new.id, new.project_id, new.path, new.title, new.content);
END;

-- 7. 同步任务日志表
CREATE TABLE IF NOT EXISTS sync_jobs (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    target_id             TEXT NOT NULL,                 -- app_id 或 'global' 或 'shared_assets'
    job_type              TEXT NOT NULL,                 -- release | store_assets | docs | full
    trigger_source        TEXT NOT NULL,                 -- webhook | cron | manual | config_add
    status                TEXT NOT NULL,                 -- queued | running | success | failed
    summary               TEXT NOT NULL DEFAULT '',
    error_message         TEXT NOT NULL DEFAULT '',
    started_at            DATETIME,
    finished_at           DATETIME,
    created_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_sync_jobs_recent ON sync_jobs(created_at DESC);

-- 8. 远程配置表（三期启用，一期建表留口）
CREATE TABLE IF NOT EXISTS remote_configs (
    app_id                TEXT PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    config_json           TEXT NOT NULL DEFAULT '{}',
    etag                  TEXT NOT NULL DEFAULT '',
    version               INTEGER NOT NULL DEFAULT 1,
    updated_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- 9. 预留表：灰度设备白名单 & 极简崩溃日志（三期启用）
CREATE TABLE IF NOT EXISTS beta_whitelist (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id                TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    device_id             TEXT NOT NULL,
    note                  TEXT NOT NULL DEFAULT '',
    created_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(app_id, device_id)
);

CREATE TABLE IF NOT EXISTS crash_reports (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id                TEXT NOT NULL,
    app_version           TEXT NOT NULL,
    platform              TEXT NOT NULL,
    os_version            TEXT NOT NULL DEFAULT '',
    error_message         TEXT NOT NULL,
    stack_trace           TEXT NOT NULL,
    created_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_crash_reports_app ON crash_reports(app_id, created_at DESC);
