# ShipHub（个人应用分发与研发中台）详细开发设计文档（TDD）

**文档版本**：v2.0  
**对应产品文档**：[PRODUCT_SPEC.md](file:///d:/project/github-project/shiphub/docs/PRODUCT_SPEC.md)  
**更新日期**：2026-12-10  
**技术栈**：Go 1.23+ (Gin) + SQLite (WAL + FTS5) + Caddy v2 + Multi-Driver OSS (S3/OSS/R2/Local) + Embedded Web Admin

---

## 1. 系统总体架构设计

### 1.1 逻辑架构与部署拓扑

ShipHub 采用**单二进制极简单体架构（Single-Binary Monolith）**，将公网分发 API、私有仓库流式代理、多驱动 OSS 控制面、通用资源商店、远程 MCP 服务及内嵌 Web 管理端打包为单一 Go 可执行文件，部署于香港服务器，前置 Caddy 负责 TLS 终结、HTTP/3 与限流隔离。

```mermaid
flowchart TB
    subgraph Clients["外部客户端与工具"]
        App["跨端 App 客户端<br/>(Music / KTV / Mail / Browser)"]
        AI["多机 AI 工具<br/>(Codex / Cursor / Claude Code)"]
        AdminBrowser["开发者管理浏览器<br/>(经 Tailscale / SSH 隧道)"]
        GHWebhook["GitHub Webhook"]
    end

    subgraph HKServer["香港服务器 (Single Host)"]
        Caddy["Caddy v2<br/>HTTPS / HTTP3 / IP 限流 / 内网隔离"]
        subgraph ShipHub["ShipHub Go 单二进制服务"]
            API["HTTP & API 层 (Gin)<br/>Public API / Admin API / Webhook"]
            MCP["Remote MCP Server<br/>Streamable HTTP & SSE"]
            AdminUI["内嵌静态管理端 (embed.FS)"]
            ConfigMgr["配置热重载引擎<br/>apps.yaml + fsnotify + RWMutex"]
            UpdateSvc["应用更新与签名代理引擎"]
            StoreSvc["通用资源商店引擎 (Asset Registry)"]
            DocsSvc["文档聚合与 FTS5 检索引擎"]
            SyncPool["异步同步任务调度器 (Worker Pool)"]
            StorageLayer["多驱动 OSS 存储抽象层<br/>双层路由分流决策器"]
        end
        SQLite[("SQLite (WAL + FTS5)<br/>shiphub.db")]
        LocalCache[("HK 本地磁盘缓存<br/>/app/data/cache")]
        AppsYAML[("apps.yaml<br/>声明式配置")]
    end

    subgraph External["外部云服务"]
        GitHub["GitHub API<br/>(Public & Private Repos)"]
        AliOSS["阿里云 OSS"]
        CFR2["Cloudflare R2"]
        CosS3["腾讯云 COS / S3"]
    end

    App -->|公网 HTTPS| Caddy
    AI -->|Bearer Token| Caddy
    GHWebhook -->|HMAC-SHA256| Caddy
    AdminBrowser -->|Tailscale 100.64.0.0/10| Caddy

    Caddy --> API
    Caddy --> MCP
    Caddy --> AdminUI

    API --> UpdateSvc & StoreSvc & ConfigMgr
    MCP --> DocsSvc
    ConfigMgr <--> AppsYAML
    SyncPool --> UpdateSvc & StoreSvc & DocsSvc
    UpdateSvc & StoreSvc & DocsSvc --> SQLite
    UpdateSvc & StoreSvc --> StorageLayer

    StorageLayer --> LocalCache
    StorageLayer -->|PutObject / PresignURL| AliOSS & CFR2 & CosS3
    SyncPool -->|PAT / GitHub App| GitHub
    UpdateSvc -.->|302 签名直链跳转| App
    App -.->|直连高速下载 (零 HK 流量)| AliOSS & CFR2 & CosS3
```

### 1.2 核心业务时序图

#### 1.2.1 GitHub Release 同步与双层 OSS 自动分流时序
```mermaid
sequenceDiagram
    participant GH as GitHub
    participant WH as Webhook Handler
    participant Pool as Sync Worker Pool
    participant Policy as Storage Router
    participant OSS as OSS Provider (Aliyun/R2)
    participant DB as SQLite

    GH->>WH: POST /api/v1/webhooks/github (release.published)
    WH->>WH: 校验 X-Hub-Signature-256
    WH->>DB: 写入 sync_jobs (status=queued)
    WH-->>GH: 202 Accepted
    Pool->>DB: 拉取 queued 任务 (status=running)
    Pool->>GH: GET /repos/{owner}/{repo}/releases/{id}
    GH-->>Pool: Release 元数据 + Assets 列表
    Pool->>Pool: 解析 platform/arch + 提取 SHA256SUMS
    loop 遍历每个可分发 Asset
        Pool->>Policy: ResolveStorage(app.Storage, asset.SizeBytes)
        alt 路由到 OSS/R2 (绑定或 > 20MB 阈值)
            Pool->>GH: 流式下载 Private Asset (Accept: octet-stream)
            Pool->>Pool: io.TeeReader 边流式计算 SHA256 边上传
            Pool->>OSS: PutObject(objectKey, reader, size)
            OSS-->>Pool: 上传成功
            Pool->>DB: 写入 release_assets (storage=oss, sync_status=synced)
        else 路由到 local
            Pool->>DB: 写入 release_assets (storage=local, sync_status=pending_on_demand)
        end
    end
    Pool->>DB: 更新 sync_jobs (status=success)
```

#### 1.2.2 客户端更新检查与短效签名安全下载时序
```mermaid
sequenceDiagram
    participant Client as 客户端 App
    participant API as ShipHub API
    participant DB as SQLite
    participant Cache as Local Cache / Singleflight
    participant OSS as OSS / R2
    participant GH as GitHub Private Repo

    Client->>API: GET /api/v1/apps/music-hub/updates/latest?platform=android&arch=arm64&current_version=1.0.0
    API->>DB: 查询匹配通道/平台/架构的最新版本 + force_update 判定
    DB-->>API: Release & Asset 元数据
    API->>API: 生成短效 HMAC Token (TTL 30m)
    API-->>Client: 200 OK {has_update:true, sha256, download_url:"/api/v1/dl/<token>"}

    Client->>API: GET /api/v1/dl/<token> (可选 Range 头)
    API->>API: 校验 HMAC 签名与过期时间
    alt 分支 A: 已同步至 OSS / R2
        API->>OSS: 本地签名生成 Presigned GET URL (TTL 20m)
        API-->>Client: 302 Found (Location: https://r2.../signed-url)
        Client->>OSS: 直连下载安装包 (支持 Range)
    else 分支 B: 命中 HK 本地缓存
        API->>Cache: http.ServeContent (支持 Range 断点续传)
        API-->>Client: 200 OK / 206 Partial Content
    else 分支 C: 未命中缓存 (流式回源并写盘)
        API->>Cache: singleflight 合并同文件并发回源
        API->>GH: 携带 PAT 流式拉取 Private Asset
        GH-->>API: Stream
        API-->>Client: 边转发边写入临时文件 → 完成后原子重命名落盘
    end
    Client->>Client: 校验本地文件 SHA256 == 响应 sha256
```

#### 1.2.3 多机 AI 工具远程 MCP 调用时序
```mermaid
sequenceDiagram
    participant AI as AI 工具 (Codex / Cursor)
    participant MCP as ShipHub MCP (/mcp)
    participant Docs as Docs & FTS5 Service
    participant DB as SQLite (docs_fts)

    AI->>MCP: POST /mcp (Bearer Token, method: "tools/call", name: "search_docs")
    MCP->>MCP: 校验 Bearer Token + 解析 JSON-RPC 2.0
    MCP->>Docs: SearchDocs(query="OSS 分流", project_id="shiphub", limit=8)
    Docs->>DB: SELECT ... FROM docs_fts WHERE docs_fts MATCH ? ORDER BY bm25(...)
    DB-->>Docs: 命中文档路径、标题、高亮片段
    Docs-->>MCP: 结构化结果
    MCP-->>AI: JSON-RPC Result (text/json content)

    AI->>MCP: POST /mcp (name: "read_doc", args: {project_id, path, start_line:1, end_line:200})
    MCP->>Docs: ReadDoc(...)
    Docs->>DB: 查询 docs_files 内容并按行号切片
    Docs-->>MCP: 文档片段 + total_lines + commit_sha
    MCP-->>AI: JSON-RPC Result
```

---

## 2. 技术栈选型与工程目录结构

### 2.1 核心依赖选型

| 维度 | 选型 | 理由 |
| :--- | :--- | :--- |
| **语言与框架** | Go 1.23+ / `github.com/gin-gonic/gin` | 单二进制部署、低内存（20–40MB）、高并发流式 IO 极佳 |
| **SQLite 驱动** | `modernc.org/sqlite`（纯 Go，零 CGO，内置 FTS5） | 跨平台交叉编译无障碍，Docker scratch/alpine 镜像体积 < 25MB；若需极致写性能可切换 `mattn/go-sqlite3` + `-tags fts5` |
| **配置与热重载** | `gopkg.in/yaml.v3` + `github.com/fsnotify/fsnotify` | 原生支持 YAML 结构体编解码与文件监听 |
| **对象存储 SDK** | `github.com/aws/aws-sdk-go-v2`（统一适配 R2 / 腾讯云 COS / 阿里云 OSS S3 兼容端点 / MinIO）+ 可选原生阿里云 OSS V2 SDK | S3 协议高度统一，一套代码覆盖几乎全部主流云厂商，减少依赖膨胀 |
| **SemVer 比较** | `github.com/Masterminds/semver/v3` | 严谨处理 `v1.2.0-beta.1`、预发布权重及版本区间比较 |
| **并发去重** | `golang.org/x/sync/singleflight` | 防止缓存未命中时多客户端并发回源 GitHub 打爆带宽 |
| **结构化日志** | Go 标准库 `log/slog` | 零外部依赖，原生 JSON/Text 格式，支持请求 TraceID |
| **管理端前端** | Vite + React + TailwindCSS（构建产物通过 `embed.FS` 打入 Go 二进制） | 无独立前端容器，单文件即可运行完整管理后台 |

### 2.2 标准工程目录结构

```text
shiphub/
├── cmd/
│   └── shiphub/
│       └── main.go                 # 入口：加载 env/config、初始化 DB/Storage/Scheduler/Router、优雅停机
├── internal/
│   ├── config/
│   │   ├── env.go                  # .env 环境变量与密钥加载（GitHub PAT、OSS AK/SK、HMAC Secret、Admin Key）
│   │   ├── apps_yaml.go            # apps.yaml 结构体定义、Schema 校验、原子写入回写
│   │   └── manager.go              # 内存快照管理（atomic.Pointer）+ fsnotify 热重载
│   ├── db/
│   │   ├── sqlite.go               # SQLite 连接池配置（WAL、busy_timeout、foreign_keys）
│   │   ├── migrations/             # embed.FS 管理的 SQL 迁移脚本 (001_init.sql ...)
│   │   └── migrate.go              # 启动自动迁移执行器
│   ├── storage/
│   │   ├── provider.go             # StorageProvider 统一接口定义
│   │   ├── local.go                # HK 本地磁盘缓存驱动 + LRU 淘汰管理器
│   │   ├── s3_compat.go            # 通用 S3 兼容驱动（Cloudflare R2 / 阿里云 OSS / 腾讯云 COS / S3）
│   │   ├── router.go               # 双层路由分流决策器（应用绑定 + 体积阈值兜底）
│   │   └── manager.go              # 驱动注册表（随配置热重载动态重建实例）
│   ├── github/
│   │   ├── client.go               # GitHub REST API 客户端（支持 PAT / GitHub App、ETag 条件请求、限流退避）
│   │   ├── webhook.go              # X-Hub-Signature-256 验签与事件解析
│   │   └── parser.go               # Release Asset 文件名 → platform/arch/format 智能解析器
│   ├── token/
│   │   └── hmac.go                 # 短效下载 Token 签发与校验（Base64URL + HMAC-SHA256）
│   ├── update/
│   │   ├── service.go              # 更新检查核心逻辑、force_update 判定、版本比较
│   │   ├── sync.go                 # Release 同步与自动转存 OSS 流程
│   │   ├── proxy.go                # /api/v1/dl/{token} 分发代理（302 / SendFile / 流式回源）
│   │   └── adapters.go             # Tauri / Electron / Sparkle 协议适配输出
│   ├── store/
│   │   ├── manifest.go             # manifest.json v1 结构体与严格校验器（含图标体积/品类 payload 校验）
│   │   ├── sync.go                 # 资源仓库 GitHub Tree API 增量扫描与同步
│   │   └── service.go              # 商店列表查询（scope 隔离 + SemVer 过滤 + 详情）
│   ├── docs/
│   │   ├── sync.go                 # 多仓库 Markdown 增量拉取与 Frontmatter 解析
│   │   └── search.go               # SQLite FTS5 检索引擎与行号切片读取
│   ├── mcp/
│   │   ├── protocol.go             # JSON-RPC 2.0 & MCP 协议结构定义
│   │   ├── server.go               # Streamable HTTP (/mcp) + SSE (/mcp/sse) 传输层与 Bearer 鉴权
│   │   └── tools.go                # 4 个核心 Tools 实现与 JSON Schema 定义
│   ├── remoteconfig/
│   │   └── service.go              # 远程配置读写与 ETag 计算（预留三期）
│   ├── scheduler/
│   │   └── scheduler.go            # 异步同步 Worker Pool + 30 分钟定时巡检 + 缓存清理定时器
│   └── api/
│       ├── router.go               # Gin 路由注册与中间件组装
│       ├── middleware.go           # RequestID、slog、Admin 鉴权、CORS、Recovery
│       ├── response.go             # 统一响应封装与错误码定义
│       ├── public_handlers.go      # 更新、下载代理、资源商店、远程配置、崩溃上报 Handler
│       ├── webhook_handlers.go     # GitHub Webhook Handler
│       └── admin_handlers.go       # 应用 CRUD、OSS 管理与测试、手动同步、文档浏览 Handler
├── web/                            # 极简管理端前端源码（构建至 web/dist 由 embed.FS 嵌入）
├── deploy/
│   ├── Caddyfile                   # 生产反向代理配置（TLS + 限流 + Tailscale 隔离）
│   ├── Dockerfile                  # 多阶段构建（Node 构建前端 + Go 静态编译）
│   ├── docker-compose.yml          # 一键部署编排
│   └── backup.sh                   # SQLite 在线热备 + 加密上传脚本
├── configs/
│   ├── apps.example.yaml           # 配置模板
│   └── .env.example                # 环境变量密钥模板
└── docs/
    ├── PRODUCT_SPEC.md
    └── TECH_DESIGN.md
```

---

## 3. 核心配置文件与热重载设计

### 3.1 环境变量与密钥清单（`.env`）

所有敏感凭证严格存于 `.env`（宿主机权限 `chmod 600`），严禁写入 `apps.yaml`：

```dotenv
# 服务监听
SHIPHUB_ADDR=:8080
SHIPHUB_PUBLIC_URL=https://hub.yourdomain.com
SHIPHUB_DATA_DIR=/app/data
SHIPHUB_CONFIG_PATH=/app/config/apps.yaml

# 安全密钥（使用 openssl rand -hex 32 生成）
SHIPHUB_HMAC_SECRET=replace_with_64_hex_chars
SHIPHUB_ADMIN_KEY=replace_with_strong_admin_key
SHIPHUB_MCP_TOKEN=replace_with_strong_mcp_bearer_token
SHIPHUB_WEBHOOK_SECRET=replace_with_github_webhook_secret

# GitHub 访问凭证（需具备私有仓库 contents:read 权限）
GITHUB_TOKEN=github_pat_xxxxxxxxxxxxx

# 多驱动 OSS 凭证（与 apps.yaml 中 secret_ref 字段前缀对应）
ALIYUN_OSS_ACCESS_KEY_ID=LTAIxxxxxxxx
ALIYUN_OSS_ACCESS_KEY_SECRET=xxxxxxxxxxxx
CF_R2_ACCESS_KEY_ID=xxxxxxxxxxxx
CF_R2_ACCESS_KEY_SECRET=xxxxxxxxxxxx
TENCENT_COS_ACCESS_KEY_ID=AKIDxxxxxxxx
TENCENT_COS_ACCESS_KEY_SECRET=xxxxxxxxxxxx

# 同步与缓存参数
SHIPHUB_SYNC_INTERVAL=30m
SHIPHUB_LOCAL_CACHE_MAX_MB=5120
```

### 3.2 `apps.yaml` 完整结构定义（v2）

```yaml
schema_version: 1

storage_policy:
  auto_oss_threshold_mb: 20         # 超过此体积（MB）且应用绑定 local 时，自动分流至 default_large_storage
  default_large_storage: r2         # 大包兜底驱动键名
  local_cache_max_mb: 5120          # HK 本地缓存上限（MB），超出触发 LRU 清理

storage_providers:
  local:
    type: local
    enabled: true
    bucket: /app/data/cache
    domain: https://hub.yourdomain.com/api/v1/dl
    sign_ttl: 30m

  aliyun-oss:
    type: aliyun-oss                # local | aliyun-oss | cloudflare-r2 | tencent-cos | s3
    enabled: true
    endpoint: https://oss-cn-hongkong.aliyuncs.com
    region: cn-hongkong
    bucket: shiphub-releases-hk
    prefix: shiphub/
    domain: https://oss-dl.yourdomain.com   # 可选自定义加速域名（替换签名 URL 的 Host）
    secret_ref: ALIYUN_OSS                  # 对应 .env 中的 ALIYUN_OSS_ACCESS_KEY_ID / _SECRET
    sign_ttl: 30m

  r2:
    type: cloudflare-r2
    enabled: true
    endpoint: https://<account_id>.r2.cloudflarestorage.com
    region: auto
    bucket: shiphub-large-assets
    prefix: shiphub/
    domain: https://r2.yourdomain.com
    secret_ref: CF_R2
    sign_ttl: 30m

# 可选：全局研发文档仓库（映射为 MCP 中的 project_id: "global"）
global_docs:
  enabled: true
  repo: owner/dev-standards
  branch: main
  private: true
  doc_paths:
    - "docs/"
    - "standards/"
    - "README.md"
    - "AGENTS.md"

# 可选：跨应用共享资源仓库（存放 scope: shared 资源）
shared_assets_repo:
  enabled: true
  repo: owner/shiphub-shared-assets
  branch: main
  private: true

apps:
  - id: music-hub
    name: 聚合音乐管理
    description: 跨端聚合音乐播放器与管理中心
    enabled: true
    icon: disc-3
    icon_url: "assets/icons/music-hub.webp"
    repo: owner/music-hub
    branch: main
    private: true
    platforms: [android, ios, macos, windows]
    channels: [stable, beta]
    assets_repo: owner/music-hub-assets
    assets_branch: main
    storage: aliyun-oss
    modules:
      updates: true
      store: true
      docs: true
      remote_config: true
      crash_report: false
    doc_paths: ["docs/", "README.md", "AGENTS.md", "DEV_PLAN.md"]
    updater_adapters:
      tauri: false
      electron: true
      sparkle: false
    asset_match_rules: []           # 可选：自定义文件名正则 → platform/arch 映射
```

### 3.3 配置热重载与原子回写机制

1. **无锁并发读**：`ConfigManager` 内部持有 `atomic.Pointer[AppConfig]`，所有公网请求直接 `mgr.Get()` 获取不可变快照，零锁竞争。
2. **文件监听热重载**：使用 `fsnotify` 监听 `apps.yaml` 所在目录（避免 vim/rename 导致的 inode 变化丢失监听），采用 **300ms 防抖（Debounce）** 触发重载：
   - 解析新 YAML → 执行 `Validate()` 校验（检查重复 `app_id`、非法正则、引用未定义或已禁用的 `storage` 驱动、非法 `sign_ttl`）。
   - 校验通过：原子替换内存快照 → 触发回调更新 `StorageManager` 驱动池 → 同步写入 SQLite `apps` 表。
   - 校验失败：保留旧快照不中断服务，记录 `slog.Error` 并将错误信息暴露给管理端状态栏。
3. **管理端可视化回写防竞态**：
   - 管理端修改操作串行化通过 `writeMu sync.Mutex` 加锁保护。
   - 校验新配置 → 写入同目录临时文件 `apps.yaml.tmp.<pid>` → 调用 `file.Sync()` 刷盘 → `os.Rename()` 原子替换 `apps.yaml`。
   - 内部写入时设置自触发标记窗口（或比较内容 Hash），避免 `fsnotify` 重复触发无意义重载。

---

## 4. 数据库详细设计（SQLite WAL + FTS5）

### 4.1 SQLite 性能与并发配置

启动初始化连接时执行以下 PRAGMA，确保单机高并发读不阻塞写、零锁超时：

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;
PRAGMA foreign_keys = ON;
PRAGMA cache_size = -32000;      -- 32MB 页缓存
PRAGMA temp_store = MEMORY;
```

Go 连接池策略：
- **写连接（WriteDB）**：`SetMaxOpenConns(1)`，避免多线程并发写触发 `SQLITE_BUSY`。
- **读连接（ReadDB）**：只读模式连接池 `SetMaxOpenConns(8)`，充分利用 WAL 模式下的读写并发能力。

### 4.2 完整 DDL 表结构设计

```sql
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
    arch                  TEXT NOT NULL DEFAULT 'universal', -- arm64 | armv7 | x64 | x86 | universal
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
```

---

## 5. 核心模块详细设计与算法

### 5.1 多驱动 OSS 存储抽象层与双层分流引擎

#### 5.1.1 统一驱动接口
```go
type ObjectMeta struct {
    Key         string
    SizeBytes   int64
    ContentType string
    ETag        string
}

type StorageProvider interface {
    Name() string
    Type() string // local | aliyun-oss | cloudflare-r2 | tencent-cos | s3
    IsRemote() bool
    PutObject(ctx context.Context, key string, body io.Reader, size int64, contentType string) error
    StatObject(ctx context.Context, key string) (*ObjectMeta, error)
    PresignGetURL(ctx context.Context, key string, filename string, ttl time.Duration) (string, error)
    DeleteObject(ctx context.Context, key string) error
    HealthCheck(ctx context.Context) (time.Duration, error)
}
```

#### 5.1.2 各厂商适配器实现要点
- **`cloudflare-r2` / `tencent-cos` / `aliyun-oss` / `s3`**：
  - 统一基于 `aws-sdk-go-v2` 的 `s3.Client` + `s3.PresignClient` 实现。
  - 阿里云 OSS 与腾讯云 COS 均原生支持 S3 兼容协议（需配置 `UsePathStyle = false` 虚拟主机风格，R2 需关闭默认 Checksum 计算差异或使用 `RequestChecksumCalculationWhenRequired`）。
  - **自定义加速域名替换**：生成 Presigned URL 时，若配置了 `domain`（如 `https://r2.yourdomain.com`），需使用自定义 `BaseEndpoint` 直接面向该域名签名，确保签名 Host 与实际请求 Host 严格一致，防止 403 `SignatureDoesNotMatch`。
  - 下载头设置：在 `GetObjectInput` 中设置 `ResponseContentDisposition: attachment; filename="<file_name>"`，确保客户端下载保存正确文件名。
- **`local`（HK 本地缓存驱动）**：
  - 根目录 `/app/data/cache`，对象 Key 规范：
    - Release 产物：`releases/{app_id}/{tag}/{file_name}`
    - 商店资源包：`store/{scope}/{app_id}/{category}/{asset_id}/{version}/{file_name}`
    - 图标/预览图：`media/{app_id}/{hash}.webp`
  - **LRU 磁盘淘汰机制**：后台每小时扫描缓存目录，若总占用超过 `local_cache_max_mb`，按文件 `atime`/`mtime` 升序清理最久未访问的冷门安装包，直到水位降至上限的 80%（图标与小预览图豁免清理）。

#### 5.1.3 双层分流决策算法
```go
func (r *StorageRouter) Resolve(explicitStorage string, appDefaultStorage string, sizeBytes int64) (string, error) {
    cfg := r.configMgr.Get()
    chosen := appDefaultStorage
    if explicitStorage != "" {
        chosen = explicitStorage
    }
    if chosen == "" {
        chosen = "local"
    }

    // 兜底规则：若解析为 local 且体积超过全局阈值，强制升级到大包默认 OSS 驱动
    thresholdBytes := int64(cfg.StoragePolicy.AutoOSSThresholdMB) * 1024 * 1024
    if chosen == "local" && thresholdBytes > 0 && sizeBytes > thresholdBytes {
        if fallback := cfg.StoragePolicy.DefaultLargeStorage; fallback != "" && r.HasEnabled(fallback) {
            chosen = fallback
        }
    }

    if !r.HasEnabled(chosen) {
        return "", fmt.Errorf("storage provider %q is not configured or disabled", chosen)
    }
    return chosen, nil
}
```

---

### 5.2 短效 HMAC 下载 Token 与安全代理引擎

#### 5.2.1 Token 结构设计
不依赖 Redis/数据库存储 Token 状态，采用无状态自包含紧凑格式：`base64url(json_payload) + "." + base64url(hmac_sha256(payload, SHIPHUB_HMAC_SECRET))`

```json
{
  "k": "release",        // "release" | "store"
  "id": 1024,            // release_assets.id 或 store_assets.id
  "exp": 1765356000      // Unix 秒级过期时间戳
}
```

#### 5.2.2 下载代理分发逻辑（`GET /api/v1/dl/:token`）
1. 拆分 Token，使用 `hmac.Equal` 常量时间验证签名；解析 `exp` 检查是否过期（过期返回 `410 Gone`）。
2. 查询对应产物记录（`release_assets` 或 `store_assets`），异步递增 `download_count`（内存缓冲每 10 秒批量刷库，避免下载热点写放大）。
3. 路由执行：
   - **情况 1：`storage_provider != "local"` 且 `sync_status == "synced"`**：
     调用 `provider.PresignGetURL(ctx, asset.ObjectKey, asset.FileName, providerTTL)`，返回 `302 Found`，`Cache-Control: no-store`。
   - **情况 2：本地缓存文件已存在**：
     直接调用 `http.ServeContent` 输出文件，自动支持 `Range`、`If-Range`、`ETag` 与断点续传。
   - **情况 3：本地未命中或 OSS 尚在转存中（实时流式代理）**：
     - 使用 `singleflight` 按 `asset_key` 协调后台回源缓存写入任务；
     - 面向当前请求：向 GitHub API 发起带 `Authorization: Bearer <GITHUB_TOKEN>` 与 `Accept: application/octet-stream` 的请求，使用 64KB 缓冲流式 `io.Copy` 边向客户端输出边落盘至 `.part` 临时文件；
     - 下载完整且校验大小一致后，计算 SHA256 并原子重命名为正式缓存文件；若配置了 OSS，后台补发转存任务。

---

### 5.3 GitHub 集成与产物智能解析器

#### 5.3.1 Webhook 验签与事件路由
- 入口：`POST /api/v1/webhooks/github`
- 读取原始 Body（限制最大 5MB），计算 `HMAC-SHA256(body, SHIPHUB_WEBHOOK_SECRET)`，比对请求头 `X-Hub-Signature-256`（前缀 `sha256=`）。
- 事件分发：
  - `X-GitHub-Event: release`：匹配 `repository.full_name` 对应的 `app_id`，向 Worker Pool 投递 `job_type: "release"` 任务。
  - `X-GitHub-Event: push`：
    1. 若仓库为某 App 的 `assets_repo` 或 `shared_assets_repo` 且分支匹配，投递 `job_type: "store_assets"` 任务。
    2. 若推送 `commits[].added/modified/removed` 中存在命中该仓库 `doc_paths` 的 `.md` 文件，投递 `job_type: "docs"` 任务。

#### 5.3.2 Release Asset 平台与架构自动识别规则
按以下优先级匹配（先走 `apps.yaml` 中自定义 `asset_match_rules`，再走内置规则）：
- **排除非安装包**：跳过 `.sha256`、`SHA256SUMS*`、`*.sig`、`*.asc`、`*.blockmap`、`latest*.yml`（其中 `.sha256` / `SHA256SUMS` / `.sig` 会被解析器读取并关联回填到对应主安装包记录的 `sha256` 和 `signature` 字段！）。
- **平台识别**：
  - `.apk` / `.aab` → `android`
  - `.ipa` → `ios`
  - `.dmg` / `.pkg` / 含 `macos`/`darwin`/`osx` → `macos`
  - `.exe` / `.msi` / `.msix` / 含 `win`/`windows` → `windows`
  - `.AppImage` / `.deb` / `.rpm` / 含 `linux` → `linux`
- **架构识别**：
  - `arm64` / `aarch64` / `arm64-v8a` / `apple-silicon` → `arm64`
  - `x86_64` / `amd64` / `x64` / `win64` → `x64`
  - `armeabi-v7a` / `armv7` / `armhf` → `armv7`
- `x86` / `i386` / `ia32` → `x86`
  - 未匹配到特定架构或含 `universal` → `universal`

---

### 5.4 通用资源商店（Asset Registry）同步与查询设计

#### 5.4.1 GitHub Tree API 增量同步算法
无需在服务器上 `git clone` 完整仓库（节省磁盘与 Git 依赖），直接通过 GitHub API 高效同步：
1. 调用 `GET /repos/{owner}/{repo}/git/trees/{branch}?recursive=1` 获取全仓库文件树与 Blob SHA。
2. 过滤出所有匹配 `^([^/]+)/([^/]+)/([^/]+)/manifest\.json$` 的路径：
   - 第 1 段：`shared`（映射 `scope="shared", app_id="*"`）或具体 `app_id`（映射 `scope="app_exclusive"`）。
   - 第 2 段：`category`（必须属于 `theme | font | plugin | rule`）。
   - 第 3 段：`asset_id`。
3. 对比每个目录 `manifest.json` 的 Blob SHA 与数据库记录的 `source_commit_sha`，仅对新增或变更的资源拉取 `manifest.json` 校验：
   - 校验必填字段、`schema_version == 1`、`preview.icon` 或 `preview.icon_url` 至少存在一个、`artifact.sha256` 为 64 位合法 Hex。
   - 若包含 `preview.icon_url` 或 `preview.screenshots`，拉取对应 `.webp` 文件并校验体积 ≤ 100KB，转存至 `/app/data/cache/media/`（或对应 OSS 公共/签名路径）。
   - 若资源包 `artifact.file` 体积超过阈值或配置了 OSS，通过存储路由器决策后自动同步至目标 OSS 驱动。
4. 仓库中已删除的目录，在数据库将对应资源标记为 `status = 'archived'`。

#### 5.4.2 商店列表查询与 SemVer 过滤
SQL 基础查询（实现 `app_exclusive` 与 `shared` 归属隔离）：
```sql
SELECT * FROM store_assets
WHERE status = 'active'
  AND (
      (scope = 'app_exclusive' AND app_id = :app_id)
      OR (:include_shared = 1 AND scope = 'shared' AND app_id = '*')
  )
  AND (:category = '' OR category = :category)
  AND (:q = '' OR name LIKE '%' || :q || '%' OR description LIKE '%' || :q || '%' OR tags_json LIKE '%' || :q || '%')
ORDER BY manifest_updated_at DESC;
```
在 Go 内存层对候选集执行精准过滤（单应用资源量级通常在几十到几千条，内存过滤 < 1ms）：
1. 校验 `platform` 是否在 `platforms_json` 中（若不为空）。
2. 若客户端传入 `app_version`，使用 `semver.NewVersion` 检查：
   - 若 `min_app_version != ""` 且 `clientVer.LessThan(minVer)` → 过滤剔除；
   - 若 `max_app_version != ""` 且 `clientVer.GreaterThan(maxVer)` → 过滤剔除。
3. 执行分页切片，并把静态图标路径转换为完整 URL，为每个条目附带 `scope` 标签。

---

### 5.5 远程 MCP Server 详细设计

#### 5.5.1 协议传输与安全鉴权
- **鉴权中间件**：强制校验 `Authorization: Bearer <SHIPHUB_MCP_TOKEN>`（常量时间比对），未通过返回 `401 Unauthorized`。
- **双协议支持**：
  1. **Streamable HTTP（推荐，MCP 2025-03-26 规范）**：`POST /mcp` 直接处理 JSON-RPC 2.0 请求（`initialize`、`notifications/initialized`、`tools/list`、`tools/call`、`ping`），返回 `application/json`。
  2. **SSE 兼容模式（旧版客户端）**：`GET /mcp/sse` 建立 SSE 长连接并下发 `endpoint` 事件（指向 `/mcp/messages?session_id=xxx`），`POST /mcp/messages` 接收 JSON-RPC 请求并将响应推回 SSE 流。

#### 5.5.2 MCP Tools 契约规范

| Tool Name | 参数 Schema | 返回内容与限制 |
| :--- | :--- | :--- |
| `list_projects` | `{}`（无参数） | 返回所有启用文档同步的项目列表（含 `global`），每项包含 `project_id`、`name`、`repo`、`doc_count`、`last_synced_at`。 |
| `get_project_overview` | `{ "project_id": string (required) }` | 返回项目简介、支持平台、存储驱动摘要，以及所有文档路径清单（含 `path`、`title`、`line_count`、`updated_at`），核心文档（`README.md`, `AGENTS.md`, `PRD`, `TECH_DESIGN`）优先排序。 |
| `search_docs` | `{ "query": string (required), "project_id": string (optional), "limit": integer (default 8, max 20) }` | 基于 SQLite FTS5 `trigram` 执行全文检索，自动对用户 query 进行 FTS5 特殊符号转义，返回 `project_id`、`path`、`title`、`snippet`（带高亮上下文）与 `score`。注：当 query 长度 < 3 字符时自动降级为 `LIKE` 查询，避免 trigram 最小 3 字符限制导致漏召回。 |
| `read_doc` | `{ "project_id": string (required), "path": string (required), "start_line": integer (default 1), "end_line": integer (default 300) }` | 按行号切片读取指定 Markdown 文档（单次最多返回 500 行或 32KB，防止撑爆 AI 上下文），响应附带 `total_lines`、`has_more`、`commit_sha`。 |

#### 5.5.3 多机 AI 工具接入配置示例（管理端自动生成）
```json
{
  "mcpServers": {
    "shiphub-docs": {
      "url": "https://hub.yourdomain.com/mcp",
      "headers": {
        "Authorization": "Bearer <YOUR_SHIPHUB_MCP_TOKEN>"
      }
    }
  }
}
```

---

## 6. 完整 RESTful API 契约文档

### 6.1 统一响应格式与错误码

所有非二进制/非框架适配的 JSON 接口统一遵循以下结构：
```json
// 成功响应
{
  "code": 0,
  "message": "ok",
  "data": { ... },
  "request_id": "req_01JXYZ..."
}

// 错误响应
{
  "code": 40001,
  "message": "invalid app_id format",
  "request_id": "req_01JXYZ..."
}
```

| 业务错误码 | HTTP 状态码 | 含义 |
| :--- | :---: | :--- |
| `0` | 200 | 成功 |
| `40001` | 400 | 请求参数校验失败（缺参、非法 SemVer、非法平台名等） |
| `40101` | 401 | 鉴权失败（Admin Key / MCP Bearer Token 无效） |
| `40301` | 403 | 下载 Token 签名无效或 Webhook 签名校验失败 |
| `40401` | 404 | 应用、版本或资源包不存在 |
| `41001` | 410 | 下载短效 Token 已过期（请重新调用检查更新/资源详情接口获取新链接） |
| `42901` | 429 | 触发单 IP 频率限制 |
| `50001` | 500 | 服务端内部错误 |
| `50201` | 502 | 上游 GitHub API 或 OSS 通信异常 |

### 6.2 公开客户端接口（`/api/v1/*`）

#### 1. 检查应用最新版本
- **请求**：`GET /api/v1/apps/{app_id}/updates/latest`
- **Query 参数**：
  - `platform`（必填）：`android | ios | macos | windows | linux`
  - `arch`（可选）：`arm64 | armv7 | x64 | x86 | universal`
  - `channel`（可选，默认 `stable`）：`stable | beta`
  - `current_version`（可选）：客户端当前 SemVer，如 `1.1.0`
  - `device_id`（可选）：灰度白名单标识
- **响应示例（200 OK）**：
```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "app_id": "music-hub",
    "has_update": true,
    "force_update": false,
    "min_supported_version": "1.0.0",
    "latest_version": "1.2.0",
    "tag_name": "v1.2.0",
    "channel": "stable",
    "published_at": "2026-12-10T08:00:00Z",
    "changelog": "## 新特性\n- 支持液态玻璃主题商店\n- 修复歌词同步偏移",
    "asset": {
      "file_name": "music-hub-1.2.0-android-arm64.apk",
      "platform": "android",
      "arch": "arm64",
      "size_bytes": 38451200,
      "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
      "storage": "aliyun-oss",
      "download_url": "https://hub.yourdomain.com/api/v1/dl/eyJrIjoicmVsZWFzZSI...",
      "expires_at": "2026-12-10T08:51:00Z"
    }
  }
}
```

#### 2. 桌面端更新框架适配路由（按需开启）
- `GET /api/v1/apps/{app_id}/updates/tauri/{target}/{arch}/{current_version}` → 无更新返回 `204 No Content`，有更新返回 Tauri 规范 JSON。
- `GET /api/v1/apps/{app_id}/updates/electron/{channel}/{filename}`（如 `latest.yml`、`latest-mac.yml`）→ 动态生成 YAML，其中 `url` 指向短效签名代理 `/api/v1/dl/{token}`。
- `GET /api/v1/apps/{app_id}/updates/sparkle/appcast.xml` → 动态输出 Sparkle RSS XML。

#### 3. 安全下载代理
- **请求**：`GET /api/v1/dl/{signed_token}`（支持 `Range: bytes=0-` 请求头）
- **响应**：
  - 命中 OSS：`302 Found`，`Location: <Presigned OSS URL>`
  - 命中本地缓存/流式回源：`200 OK` 或 `206 Partial Content`，附带 `Content-Disposition`、`Content-Length`、`Accept-Ranges: bytes`

#### 4. 获取资源商店列表
- **请求**：`GET /api/v1/apps/{app_id}/assets`
- **Query 参数**：
  - `category`（可选）：`theme | font | plugin | rule`
  - `platform`（可选）：`android | ios | macos | windows | linux`
  - `app_version`（可选）：用于 SemVer 兼容性过滤
  - `include_shared`（可选，默认 `true`）：是否包含跨应用共享资源
  - `tag`（可选）：按标签过滤
  - `q`（可选）：关键词检索
  - `sort`（可选，默认 `updated_desc`）：`updated_desc | downloads_desc | name_asc`
  - `page`（默认 `1`）、`page_size`（默认 `20`，最大 `100`）
- **响应示例（200 OK）**：
```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "total": 2,
    "page": 1,
    "page_size": 20,
    "items": [
      {
        "id": "smoked-obsidian-glass",
        "app_id": "music-hub",
        "scope": "app_exclusive",
        "category": "theme",
        "name": "熏黑液态玻璃",
        "version": "1.1.0",
        "author": "owner",
        "description": "低饱和中性暗色主题，适配高对比歌词与唱片播放页",
        "platforms": ["android", "ios"],
        "tags": ["dark", "minimal", "glass"],
        "preview": {
          "icon": "moon-star",
          "icon_url": "https://hub.yourdomain.com/api/v1/media/music-hub/smoked-obsidian-icon.webp",
          "swatches": ["#120F15", "#1F222B", "#8E9AAF", "#E2E8F0"],
          "screenshots": ["https://hub.yourdomain.com/api/v1/media/music-hub/smoked-1.webp"]
        },
        "size_bytes": 184320,
        "download_count": 42,
        "updated_at": "2026-12-10T06:00:00Z"
      },
      {
        "id": "lxgw-wenkai",
        "app_id": "*",
        "scope": "shared",
        "category": "font",
        "name": "霞鹜文楷",
        "version": "1.330.0",
        "author": "lxgw",
        "description": "开源温润手写风格中文字体，全应用共享",
        "platforms": ["android", "ios", "macos", "windows"],
        "tags": ["serif", "zh-CN"],
        "preview": {
          "icon": "type",
          "icon_url": "https://hub.yourdomain.com/api/v1/media/shared/lxgw-icon.webp"
        },
        "size_bytes": 14680064,
        "download_count": 128,
        "updated_at": "2026-12-08T12:00:00Z"
      }
    ]
  }
}
```

#### 5. 获取单个资源详情与下载直链
- **请求**：`GET /api/v1/apps/{app_id}/assets/{category}/{asset_id}`
- **说明**：自动先查 `app_exclusive`，若不存在且为共享资源则回退匹配 `scope='shared'`。响应返回完整 `manifest`（含 `compatibility`、`preview`、`payload`）以及短效 `download_url`、`sha256`、`size_bytes`、`expires_at`。

#### 6. 获取远程配置（支持 ETag 304）
- **请求**：`GET /api/v1/apps/{app_id}/config`（可携带 `If-None-Match: "<etag>"`）
- **响应**：未变更返回 `304 Not Modified`；已变更返回 `200 OK` + `ETag` 头 + JSON 配置体。

### 6.3 内部管理端接口（`/admin/api/*`，内网 + Admin Key 双重保护）

| 方法与路径 | 功能说明 |
| :--- | :--- |
| `POST /admin/api/auth/login` | 校验 `SHIPHUB_ADMIN_KEY`，签发 HttpOnly + SameSite=Strict 会话 Cookie |
| `GET /admin/api/dashboard` | 概览统计（应用数、今日更新/下载量、缓存磁盘占用、文档总数、最近同步任务） |
| `GET /admin/api/apps` | 获取所有托管应用列表及运行态摘要 |
| `POST /admin/api/apps` | 可视化新增应用，校验并原子回写 `apps.yaml`，热重载并触发首次同步 |
| `PUT /admin/api/apps/{app_id}` | 更新应用配置（图标、仓库、存储驱动、模块开关等）并热重载 `apps.yaml` |
| `DELETE /admin/api/apps/{app_id}` | 停用或删除应用配置 |
| `PUT /admin/api/apps/{app_id}/releases/{release_id}` | 修改单个版本的 `force_update` / `status` |
| `PUT /admin/api/apps/{app_id}/min-version` | 更新应用各平台的 `min_supported_version` |
| `GET /admin/api/storage` | 获取当前所有 OSS 驱动配置、分流策略、本地缓存占用 |
| `POST /admin/api/storage` | 新增或更新 OSS 驱动与全局 `auto_oss_threshold_mb` 策略并回写 `apps.yaml` |
| `POST /admin/api/storage/{provider}/test` | 执行 OSS 连通性探针测试（Put → Presign → Delete） |
| `POST /admin/api/storage/local/purge` | 手动触发清理 HK 本地缓存 |
| `GET /admin/api/store/assets` | 管理端查看全量商店资源（支持按 `app_id` / `scope` / `category` / `status` 筛选） |
| `POST /admin/api/sync/{target_id}` | 手动触发同步（支持 `job_type`: `full` / `release` / `store_assets` / `docs`） |
| `GET /admin/api/sync/jobs` | 分页查看历史同步任务日志与错误堆栈 |
| `GET /admin/api/docs/projects` | 获取文档项目树 |
| `GET /admin/api/docs/search` | Web 管理端全文搜索文档 |
| `GET /admin/api/docs/content` | 读取指定文档 Markdown 原文 |
| `GET /admin/api/system/config-yaml` | 只读查看当前生效的 `apps.yaml` 内容与校验状态 |
| `POST /admin/api/system/backup` | 手动触发一次 SQLite 在线快照备份 |

---

## 7. 安全架构、部署运维与灾备方案

### 7.1 Caddy 生产配置（`deploy/Caddyfile`）

```caddyfile
hub.yourdomain.com {
    encode zstd gzip

    # 1. 管理端严格隔离：仅允许本机回环或 Tailscale 内网网段访问
    @admin path /admin*
    @not_internal {
        path /admin*
        not remote_ip 127.0.0.1 ::1 100.64.0.0/10
    }
    respond @not_internal "Forbidden" 403

    # 2. 公网 API 限流（需使用含 caddy-ratelimit 插件的构建，或配合 Cloudflare WAF）
    # rate_limit {
    #     zone public_api {
    #         key {remote_host}
    #         events 60
    #         window 1m
    #     }
    # }

    # 3. 转发至 Go 单体服务
    reverse_proxy shiphub:8080 {
        flush_interval -1    # 确保 MCP SSE 与流式下载代理零缓冲实时输出
        header_up X-Real-IP {remote_host}
    }
}
```

### 7.2 Docker 多阶段构建与 Compose 编排

**`deploy/Dockerfile`**（产物镜像 < 25MB）：
```dockerfile
# Stage 1: 构建极简管理端前端
FROM node:22-alpine AS web-builder
WORKDIR /web
COPY web/package.json web/pnpm-lock.yaml ./
RUN corepack enable && pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

# Stage 2: 编译 Go 单二进制（内嵌前端产物）
FROM golang:1.23-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web-builder /web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o /out/shiphub ./cmd/shiphub

# Stage 3: 极简运行时镜像
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata sqlite
WORKDIR /app
COPY --from=go-builder /out/shiphub /app/shiphub
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --retries=3 CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/app/shiphub"]
```

**`deploy/docker-compose.yml`**：
```yaml
services:
  shiphub:
    build:
      context: ..
      dockerfile: deploy/Dockerfile
    container_name: shiphub
    restart: unless-stopped
    env_file:
      - ../configs/.env
    volumes:
      - ../data:/app/data
      - ../configs/apps.yaml:/app/config/apps.yaml
    networks:
      - shiphub-net

  caddy:
    image: caddy:2-alpine
    container_name: shiphub-caddy
    restart: unless-stopped
    ports:
      - "80:80"
      - "443:443"
      - "443:443/udp"
    volumes:
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
      - caddy_data:/data
      - caddy_config:/config
    depends_on:
      - shiphub
    networks:
      - shiphub-net

volumes:
  caddy_data:
  caddy_config:

networks:
  shiphub-net:
```

### 7.3 SQLite 在线热备与容灾脚本（`deploy/backup.sh`）

使用 `sqlite3 .backup` 在 WAL 模式下安全热备（不锁表、不丢事务），加密后上传至备用 OSS（如腾讯云 COS 或 Cloudflare R2）：

```bash
#!/usr/bin/env bash
set -euo pipefail

BACKUP_DIR="/tmp/shiphub-backup-$(date +%Y%m%d_%H%M%S)"
mkdir -p "$BACKUP_DIR"

# 1. SQLite 在线一致性热备
sqlite3 /app/data/shiphub.db ".backup '${BACKUP_DIR}/shiphub.db'"
cp /app/config/apps.yaml "${BACKUP_DIR}/apps.yaml"

# 2. 压缩并使用对称密钥加密（AES-256-CBC + PBKDF2）
ARCHIVE="/tmp/shiphub_$(date +%Y%m%d).tar.gz.enc"
tar -czf - -C "$BACKUP_DIR" . | openssl enc -aes-256-cbc -pbkdf2 -salt -pass env:BACKUP_PASSPHRASE -out "$ARCHIVE"

# 3. 上传至备用对象存储（示例：rclone / aws s3 cp）
# rclone copy "$ARCHIVE" backup-r2:shiphub-backups/

# 4. 清理临时文件
rm -rf "$BACKUP_DIR" "$ARCHIVE"
```
配合宿主机 `crontab` 每日凌晨 03:30 自动执行：`30 3 * * * /opt/shiphub/deploy/backup.sh >> /var/log/shiphub-backup.log 2>&1`。

### 7.4 可观测性与健康检查
- **`GET /healthz`**：检查 SQLite 读写连通性、当前配置加载状态、磁盘剩余空间（低于 500MB 返回 `503`）。
- **结构化日志（`slog`）**：记录每次请求 `request_id`、`method`、`path`、`status`、`latency_ms`、`client_ip`；所有密钥（Token、Secret、Authorization Header）在日志中间件中严格脱敏。

---

## 8. 测试策略与工程实施拆解

### 8.1 自动化测试覆盖要求
1. **单元测试（Unit Tests）**：
   - `internal/config`：合法/非法 `apps.yaml` 校验、原子写入回写、热重载防抖。
   - `internal/storage`：双层分流路由边界（19.9MB vs 20.1MB、显式覆盖、降级逻辑）、本地缓存 LRU 淘汰。
   - `internal/token`：HMAC 签发、篡改检测、过期返回 `410`。
   - `internal/github`：各类文件名（APK/DMG/EXE/AppImage/Universal/SHA256SUMS）解析准确率 100%。
   - `internal/store`：`app_exclusive` 与 `shared` 隔离、SemVer 区间边界过滤、`manifest.json` 非法输入拦截。
   - `internal/docs`：中文/英文 FTS5 检索与短词（<3 字符）降级检索、行号切片边界。
2. **集成测试（Integration Tests）**：
   - 使用 `httptest.NewServer` Mock GitHub API 与 S3 Endpoint，跑通「Webhook 触发 → Release 同步 → OSS 上传 → 更新检查 → 302 签名跳转」全链路。
   - 使用标准 MCP JSON-RPC 请求测试 `/mcp` 与 `/mcp/sse` 鉴权与 4 个 Tools 返回格式。

### 8.2 分期工程任务拆解（Work Breakdown）

| 阶段 | 核心模块 | 关键交付与验证点 | 预估工作量 |
| :--- | :--- | :--- | :---: |
| **Phase 1 (MVP)** | 1. 工程脚手架 + SQLite 迁移 + `apps.yaml` 热重载<br>2. Multi-Driver Storage (`local` + `s3_compat`) + 双层分流<br>3. GitHub Webhook/定时同步 + 更新检查 + 签名代理<br>4. 多仓库 Docs 同步 + FTS5 + 远程 MCP Server<br>5. 极简管理端（应用接入表单 + 同步触发 + MCP 配置）<br>6. Docker Compose + Caddy 香港服务器上线 | 首批 4 个项目接入；私有仓库 Release 自动同步至 OSS/R2 并完成 302 下载；Cursor/Codex 成功通过 `/mcp` 跨项目搜读文档。 | 7–10 人日 |
| **Phase 2 (商店闭环)** | 1. Asset Registry GitHub Tree 同步与 `manifest.json` 校验<br>2. 商店公开 API（`scope` 隔离 + SemVer 过滤 + 图标托管）<br>3. 桌面端更新适配器（Electron/Tauri/Sparkle）<br>4. 管理端商店面板 + OSS 连通性测试 + Web 文档阅读器 | 聚合音乐 App 接入主题商店、共享字体库与电脑插件商店；管理端可视化完成 OSS 测速与资源筛选。 | 5–7 人日 |
| **Phase 3 (运维增强)** | 1. Remote Config + `ETag` / `304`<br>2. 灰度白名单 (`beta_whitelist`) + 崩溃日志上报<br>3. 每日加密备份脚本 + KTV/浏览器规则包接入 | 全量灾备演练通过；客户端低流量轮询远程开关。 | 3–5 人日 |
