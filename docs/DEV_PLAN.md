# ShipHub 详细开发计划与双端并行协作指南

**文档版本**：v1.0  
**关联文档**：[PRODUCT_SPEC.md](PRODUCT_SPEC.md) · [TECH_DESIGN.md](TECH_DESIGN.md) · [prototype.html](prototype.html)  
**协作分工**：
- **Codex**：全部非前端任务（Go 后端服务、SQLite WAL+FTS5 数据库、多驱动 OSS、GitHub 同步、远程 MCP Server、Docker/Caddy/备份脚本、后端自动化测试）。
- **Antigravity**：全部前端任务（`web/` 极简管理端 SPA、API 客户端、Mock 并行模式、原型交互落地、`web/dist` 生产构建）。

---

## 1. 目录所有权与防冲突边界

为确保双端并行开发 **零 Git 合并冲突**，严格按目录划分修改权限：

| 负责方 | 独占目录 / 文件 | 禁止修改区域 |
| :--- | :--- | :--- |
| **Codex（非前端）** | `cmd/`、`internal/`、`configs/`、`deploy/`、`go.mod`、`go.sum`、`Makefile`、`web/embed.go`（仅当 `web/dist` 不存在时可放临时占位文件） | `web/src/`、`web/package.json`、`web/vite.config.ts` 等前端工程文件 |
| **Antigravity（前端）** | `web/` 下除 `web/embed.go` 外的所有前端源码与构建产物（`web/src/`、`web/dist/`、`web/package.json` 等） | `cmd/`、`internal/`、`deploy/`、`go.mod` |

### Go 嵌入前端约定（`web/embed.go`）
Codex 在 `web/embed.go` 中使用如下统一封装，保证前端构建输出到 `web/dist` 后单二进制自动托管 `/admin/*`：
```go
package web

import "embed"

//go:embed all:dist
var DistFS embed.FS
```

---

## 2. 前后端联调接口契约补充（冻结版）

严格遵循 [TECH_DESIGN.md](TECH_DESIGN.md) 第 6 节的统一响应格式：
```json
{
  "code": 0,
  "message": "ok",
  "data": {},
  "request_id": "req_xxx"
}
```

### 核心 Admin API 路由清单（供 Codex 实现、Antigravity 对接）

| 分组 | 方法与路径 | 说明 |
| :--- | :--- | :--- |
| **鉴权** | `POST /admin/api/auth/login` | 校验 `{"admin_key": "..."}`，签发 HttpOnly Cookie `shiphub_session` |
| **鉴权** | `POST /admin/api/auth/logout` | 清除会话 Cookie |
| **鉴权** | `GET /admin/api/auth/me` | 检查当前登录状态 |
| **仪表盘** | `GET /admin/api/dashboard` | 返回应用数、今日下载/更新统计、OSS 分流占比、本地缓存占用、文档数、最近同步任务 |
| **应用管理** | `GET /admin/api/apps` | 获取所有应用及运行态（最新稳定版/测试版、最低兼容版、启用状态） |
| **应用管理** | `POST /admin/api/apps` | 新增应用 → 校验并原子回写 `apps.yaml` → 热重载 → 触发首次同步 |
| **应用管理** | `PUT /admin/api/apps/:app_id` | 编辑应用配置（含停用/启用、适配器开关）→ 原子回写 `apps.yaml` |
| **应用管理** | `DELETE /admin/api/apps/:app_id` | 从 `apps.yaml` 移除应用（默认保留远程 OSS 物理文件） |
| **版本管理** | `GET /admin/api/apps/:app_id/releases` | 获取该应用所有 Releases 及 Release Assets 明细 |
| **版本管理** | `PUT /admin/api/apps/:app_id/releases/:release_id` | 修改 `force_update` / `status` (`active` / `yanked`) |
| **版本管理** | `PUT /admin/api/apps/:app_id/min-version` | 更新按平台的 `min_supported_version` |
| **商店管理** | `GET /admin/api/store/assets` | 查询全量商店资源（支持 `scope` / `app_id` / `category` / `q` / `app_version`） |
| **存储管理** | `GET /admin/api/storage` | 获取 `storage_policy`、`storage_providers`（凭证脱敏）与本地缓存文件列表 |
| **存储管理** | `POST /admin/api/storage/policy` | 更新 `auto_oss_threshold_mb`、`default_large_storage`、`local_cache_max_mb` |
| **存储管理** | `POST /admin/api/storage/providers` | 新增或更新 OSS 驱动并热重载 `apps.yaml` |
| **存储管理** | `POST /admin/api/storage/providers/:provider/test` | 执行 Put → Presign → Delete 连通性探针，返回 `{ok, latency_ms, error}` |
| **存储管理** | `POST /admin/api/storage/local/purge` | 清理本地冷缓存或指定 `object_key` |
| **远程配置** | `GET /admin/api/apps/:app_id/config` | 读取当前远程配置 JSON、版本号与 `ETag` |
| **远程配置** | `PUT /admin/api/apps/:app_id/config` | 校验并保存新 JSON，递增版本并重算 `ETag` |
| **灰度与崩溃** | `GET / POST / DELETE /admin/api/apps/:app_id/whitelist` | 管理 `beta_whitelist` 设备白名单 |
| **灰度与崩溃** | `GET /admin/api/crashes` | 按 `app_id` 分页查询崩溃日志与堆栈 |
| **文档与 MCP** | `GET /admin/api/docs/projects` | 获取文档项目与文件树 |
| **文档与 MCP** | `GET /admin/api/docs/search?q=&project_id=` | FTS5 全文搜索文档 |
| **文档与 MCP** | `GET /admin/api/docs/content?project_id=&path=` | 读取文档全文与元信息 |
| **系统与运维** | `POST /admin/api/sync/:target_id` | 手动触发同步（`target_id=all` 为全量同步） |
| **系统与运维** | `GET /admin/api/sync/jobs` | 获取同步任务与 Webhook 审计日志 |
| **系统与运维** | `GET /admin/api/system/config-yaml` | 只读返回当前生效的 `apps.yaml` 文本与校验状态 |
| **系统与运维** | `POST /admin/api/system/backup` | 触发一次 SQLite `.backup` 快照 |

---

## 3. 分阶段详细开发计划

### Phase 0：工程初始化与并行基线（0.5 天）
- **Codex**：
  1. 初始化 `go.mod`（Go 1.23+），搭建 `cmd/shiphub/main.go` 与 `internal/` 目录骨架。
  2. 创建 `configs/.env.example`、`configs/apps.example.yaml`、`web/embed.go`（带占位 `web/dist/index.html`）。
  3. 跑通 `GET /healthz` 与基础 Gin 路由、CORS（开发环境允许 Vite 5173 跨域）、`slog` 日志中间件。
- **Antigravity（前端）**：
  1. 初始化 `web/`（Vite + React 19 + TypeScript + TailwindCSS v4 + Lucide React）。
  2. 配置 `vite.config.ts`（`base: '/admin/'`，开发代理 `/admin/api`、`/api`、`/mcp` → `http://127.0.0.1:8080`）。
  3. 搭建统一 API Client 层（支持「真实后端模式 / 本地 Mock 演示模式」一键切换，保证无需等待后端即可验证全部 UI）。

### Phase 1（MVP）：核心分发、OSS 分流与 AI MCP 闭环（4–5 天）
- **Codex（后端）**：
  1. **SQLite WAL + FTS5**：实现 `internal/db`（读写分离连接池、PRAGMA 优化、`embed.FS` 自动执行 `001_init.sql` 全部 9 张表与 FTS5 trigram 触发器）。
  2. **声明式配置与热重载**：实现 `internal/config`（`.env` 加载、`apps.yaml` 校验器、`atomic.Pointer` 无锁读、`fsnotify` 300ms 防抖热重载、互斥原子 `tmp + sync + rename` 回写）。
  3. **多驱动 OSS 存储层**：实现 `internal/storage`（`StorageProvider` 接口、`local` 驱动 + LRU 清理、`s3_compat` 适配 R2 / 阿里云 OSS / 腾讯云 COS / S3、双层路由分流决策器 `StorageRouter`、探针连通性测试）。
  4. **GitHub 集成与更新中心**：实现 `internal/github`（PAT 客户端、Webhook HMAC-SHA256 验签、Asset 平台/架构与 `SHA256SUMS` 解析器）、`internal/token`（短效 HMAC 下载 Token）、`internal/update`（更新检查、SemVer 比较、`force_update` 判定、`/api/v1/dl/:token` 302/SendFile/`singleflight` 流式代理）。
  5. **文档聚合与远程 MCP Server**：实现 `internal/docs`（GitHub Tree API 增量拉取 Markdown + FTS5 检索 + 短词降级）与 `internal/mcp`（Streamable HTTP `POST /mcp` + 兼容 SSE `GET /mcp/sse`、Bearer Token 鉴权、4 个标准 Tools）。
  6. **异步调度与 Phase 1 Admin API**：Worker Pool + 30 分钟定时巡检，暴露 Dashboard / Apps / Releases / Storage / Docs / Sync / System 全部管理接口。
- **Antigravity（前端）**：
  1. 登录鉴权页（Admin Key 登录/锁屏）与全局框架（侧边栏、HK 节点状态卡、深浅色主题切换、Toast 通知）。
  2. **概览仪表盘**：4 大 KPI 卡、OSS 分流占比条、快捷运维入口、同步任务流。
  3. **应用与更新中心**：应用卡片/搜索筛选、新增/编辑应用抽屉（带实时 `apps.yaml` 预览）、版本发布与强制更新策略抽屉、客户端更新接口与文件名解析联调器。
  4. **多驱动 OSS & 缓存**：全局分流阈值调节、双层路由模拟器、多厂商驱动 CRUD 与探针测速、HK 本地缓存 LRU 明细与清理。
  5. **AI 文档 & MCP 工作台**：项目树 + FTS5 实时搜索高亮阅读器、MCP 配置生成器、交互式 MCP 联调沙盒。
  6. **YAML 配置与审计日志**：实时 `apps.yaml` 快照查看与同步日志表。

### Phase 2：通用资源商店闭环与桌面更新适配（2–3 天）
- **Codex（后端）**：
  1. 实现 `internal/store`（GitHub Tree API 扫描 `/{scope_or_app}/{category}/{asset_id}/manifest.json`、Schema 与图标 ≤100KB 校验、静态媒体托管、大包自动分流 OSS）。
  2. 实现商店公开接口（`GET /api/v1/apps/:app_id/assets` 与详情接口，严格执行 `app_exclusive` + `shared` 隔离与 SemVer 兼容过滤）及管理端商店列表接口。
  3. 实现 `internal/update/adapters.go`（Tauri JSON、Electron `latest.yml`、macOS Sparkle `appcast.xml`）。
- **Antigravity（前端）**：
  1. **通用资源商店页面**：归属隔离 Tab（全部 / 应用独有 / 跨应用共享）、分类/应用筛选、客户端 `app_version` SemVer 兼容模拟过滤、`include_shared` 开关、色板/字体样句视觉预览与 Manifest 详情抽屉。
  2. 在应用更新联调器中对接真实后端 Tauri / Electron / Sparkle 适配路由预览。

### Phase 3：演进能力、部署编排与联调验收（1.5–2 天）
- **Codex（后端）**：
  1. 实现 `internal/remoteconfig`（Remote Config CRUD + `ETag` 计算 + `If-None-Match` 304 响应）。
  2. 实现灰度白名单（`beta_whitelist`）校验与极简崩溃上报接口（`POST /api/v1/apps/:app_id/crashes`，限体 32KB）。
  3. 完善 `deploy/Caddyfile`、`deploy/Dockerfile`（多阶段构建自动打包 `web/dist`）、`deploy/docker-compose.yml`、`deploy/backup.sh`（SQLite `.backup` + AES-256 加密）。
  4. 补齐 `go test -race ./...` 单元测试与 `httptest` 端到端集成测试。
- **Antigravity（前端）**：
  1. **远程配置页面**：JSON 格式化编辑器、版本与 `ETag` 展示、304 零流量模拟器。
  2. **灰度白名单 & 崩溃日志页面**：设备白名单管理、崩溃日志筛选与完整 `Stack Trace` 抽屉。
  3. **系统运维增强**：SQLite 备份触发与状态展示、关闭 Mock 模式与 Codex 后端全链路实测联调、执行 `pnpm build` 输出最终 `web/dist`。

---

## 4. 给 Codex 的执行提示词（直接复制使用）

### 方式 A：推荐分阶段执行（质量最稳、便于每阶段 Review）

#### Codex 提示词 1（Phase 0 + Phase 1：核心后端 + OSS + 更新代理 + MCP）
> 请先完整阅读仓库中的 `docs/PRODUCT_SPEC.md`、`docs/TECH_DESIGN.md` 和 `docs/DEV_PLAN.md`。
>
> 你负责 **ShipHub 全部非前端（Go 后端与工程基础设施）任务**。前端 `web/src` 由其他开发者并行负责，**请不要创建或修改任何前端业务源码**，仅创建 `web/embed.go`（`//go:embed all:dist`）和最小占位文件 `web/dist/index.html` 以保证 `go build` 编译通过。
>
> 请完成 **Phase 0 + Phase 1（MVP）** 的全部后端开发与测试：
> 1. 初始化 `go.mod`（Go 1.23+，使用 Gin、`modernc.org/sqlite` 纯 Go SQLite 含 FTS5、`gopkg.in/yaml.v3`、`fsnotify`、`aws-sdk-go-v2`、`Masterminds/semver/v3`、`golang.org/x/sync/singleflight`），创建 `configs/.env.example` 与 `configs/apps.example.yaml`。
> 2. 实现 `internal/db`：SQLite WAL 模式（写连接池 1、读连接池 8、PRAGMA 优化）与 `embed.FS` 自动迁移，完整落地 `TECH_DESIGN.md` 中的 9 张表与 `docs_fts`（trigram）虚拟表及触发器。
> 3. 实现 `internal/config`：`.env` 加载、`apps.yaml` 完整结构体与校验、`atomic.Pointer` 无锁读取、`fsnotify` 300ms 防抖热重载、以及 `writeMu` 保护的原子回写（写临时文件 + `Sync` + `Rename`）。
> 4. 实现 `internal/storage`：统一 `StorageProvider` 接口、`local` 本地缓存驱动（含目录扫描与 LRU 清理）、`s3_compat` 多厂商驱动（兼容 Cloudflare R2 / 阿里云 OSS / 腾讯云 COS / S3，支持自定义加速域名签名与 `HealthCheck` 探针），以及双层路由分流决策器 `StorageRouter`（应用绑定优先 + 超 `auto_oss_threshold_mb` 自动升级至 `default_large_storage`）。
> 5. 实现 `internal/github`、`internal/token`、`internal/update`、`internal/scheduler`：
>    - GitHub PAT 客户端、Webhook `X-Hub-Signature-256` 验签、Release Asset 文件名解析器（含 `SHA256SUMS`/`.sig` 关联回填）。
>    - 无状态短效 HMAC-SHA256 下载 Token（无效 403、过期 410）。
>    - `GET /api/v1/apps/:app_id/updates/latest` 与 `GET /api/v1/dl/:token`（OSS 302 跳转、本地缓存 `http.ServeContent` Range 支持、未命中时 `singleflight` 合并回源 + 流式边转发边落盘）。
>    - 异步 Worker Pool + 30 分钟定时巡检兜底。
> 6. 实现 `internal/docs` 与 `internal/mcp`：
>    - 通过 GitHub Tree API 增量同步各项目及 `global_docs` 仓库的 Markdown 文档入 SQLite + FTS5（query < 3 字符自动降级 `LIKE`）。
>    - 远程 MCP Server：支持 `POST /mcp`（Streamable HTTP）和 `GET /mcp/sse` + `POST /mcp/messages`（SSE 兼容），强制 Bearer Token 鉴权，完整实现 `list_projects`、`get_project_overview`、`search_docs`、`read_doc`（行号切片）。
> 7. 实现 `internal/api`：严格遵守 `DEV_PLAN.md` 第 2 节的统一响应格式 `{code, message, data, request_id}` 与 Phase 1 全部 Admin API（鉴权 Cookie、Dashboard、Apps CRUD、Releases 策略、Storage/Policy/Probe/Purge、Docs 浏览搜索、Sync 触发与日志、YAML 快照、`/healthz`），并开启开发模式 CORS 支持。
> 8. 为 `config`、`storage`、`token`、`github`、`update`、`docs`、`mcp` 编写单元测试与 `httptest` 集成测试，运行 `go test -race ./...` 确保全部通过。

#### Codex 提示词 2（Phase 2：通用资源商店 Asset Registry + 桌面端更新框架适配）
> 继续基于当前仓库与 `docs/TECH_DESIGN.md`、`docs/DEV_PLAN.md`，请完成 **Phase 2** 的全部后端任务（依然不要修改 `web/src/` 前端代码）：
> 1. 实现 `internal/store`：
>    - 基于 GitHub Tree API 增量扫描各应用 `assets_repo` 与 `shared_assets_repo` 中 `/{scope_or_app}/{category}/{asset_id}/manifest.json`。
>    - 严格校验 `manifest.json`（`schema_version==1`、`scope` 归属、`preview.icon/icon_url` 必填、图标与截图 `.webp` 体积 ≤ 100KB 校验、64 位合法 `sha256`）。
>    - 图标与预览图托管至本地媒体缓存并暴露 `GET /api/v1/media/*filepath`；资源包按 `StorageRouter` 双层分流策略同步至对应 OSS/本地缓存。
>    - 实现 `GET /api/v1/apps/:app_id/assets`（支持 `category`、`platform`、`app_version` SemVer 兼容过滤、`include_shared` 归属隔离、`tag`、`q`、`sort`、分页）与 `GET /api/v1/apps/:app_id/assets/:category/:asset_id`（返回短效签名下载直链），以及管理端 `GET /admin/api/store/assets`。
> 2. 实现 `internal/update/adapters.go`：
>    - Tauri Updater：`GET /api/v1/apps/:app_id/updates/tauri/:target/:arch/:current_version`（无更新返回 204）。
>    - Electron：`GET /api/v1/apps/:app_id/updates/electron/:channel/:filename`（动态生成 `latest.yml` / `latest-mac.yml`）。
>    - macOS Sparkle：`GET /api/v1/apps/:app_id/updates/sparkle/appcast.xml`。
> 3. 补充 `internal/store` 与桌面适配器的单元测试和集成测试，运行 `go test -race ./...` 确保全部通过。

#### Codex 提示词 3（Phase 3：远程配置 + 灰度白名单 + 崩溃上报 + 部署与灾备）
> 继续基于当前仓库与 `docs/TECH_DESIGN.md`、`docs/DEV_PLAN.md`，请完成 **Phase 3** 的全部后端与部署运维任务（不要修改 `web/src/`）：
> 1. 实现 `internal/remoteconfig`：`GET /api/v1/apps/:app_id/config`（支持 `ETag` 与 `If-None-Match` 返回 `304 Not Modified`）及管理端 `GET/PUT /admin/api/apps/:app_id/config`。
> 2. 实现灰度白名单与崩溃上报：
>    - `GET/POST/DELETE /admin/api/apps/:app_id/whitelist`，并在 `updates/latest` 的 `channel=beta` 判定中接入 `device_id` 白名单校验。
>    - `POST /api/v1/apps/:app_id/crashes`（限制 Body ≤ 32KB、防刷）与管理端 `GET /admin/api/crashes`，增加定时清理 30 天前崩溃记录任务。
> 3. 实现 `POST /admin/api/system/backup`（执行 SQLite 在线备份快照）与生产部署文件：`deploy/Caddyfile`（Tailscale 内网隔离 `/admin*` + 反向代理）、`deploy/Dockerfile`（多阶段构建：Node 构建 `web/` → Go 静态编译嵌入 `web/dist` → Alpine 运行时）、`deploy/docker-compose.yml`、`deploy/backup.sh`、`Makefile`。
> 4. 运行 `go vet ./...`、`go test -race ./...` 与 `go build ./cmd/shiphub` 确保零警告全通过。

---

### 方式 B：一键全量提示词（如果你希望 Codex 一次连续跑完 Phase 0–3）
> 请先完整阅读 `docs/PRODUCT_SPEC.md`、`docs/TECH_DESIGN.md` 和 `docs/DEV_PLAN.md`。
> 你负责 ShipHub 的全部非前端开发任务（Go 后端、SQLite WAL+FTS5、多驱动 OSS、GitHub 同步与代理、通用资源商店、远程 MCP Server、远程配置/灰度/崩溃接口、Docker/Caddy/备份脚本及全套测试）。
> 严格遵守目录边界：不要创建或修改 `web/src/` 下的前端业务代码，仅创建 `web/embed.go`（`//go:embed all:dist`）与占位 `web/dist/index.html` 以确保 `go build` 通过。
> 请按 `docs/DEV_PLAN.md` 的 Phase 0 → Phase 1 → Phase 2 → Phase 3 顺序完整实现所有后端模块、API 契约（严格匹配第 2 节路由与统一 JSON 响应格式）和部署脚本，最后执行 `go vet ./...`、`go test -race ./...` 和 `go build ./cmd/shiphub` 验证全部通过并输出实现总结。
