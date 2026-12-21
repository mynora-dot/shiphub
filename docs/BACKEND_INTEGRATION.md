# ShipHub 后端实现与联调

| 阶段 | 交付 |
| --- | --- |
| Phase 0 | Go 1.23+、Gin、`/healthz`、请求 ID、开发 CORS、嵌入 `/admin/` |
| Phase 1 | SQLite WAL 和 FTS5 自动迁移、`apps.yaml` 原子更新与热重载、GitHub Webhook 和定时同步、双层存储分流、短效下载、Admin API、MCP 文档检索 |
| Phase 2 | Asset Registry、共享与独有资源隔离、SemVer 过滤、媒体托管、Tauri/Electron/Sparkle 更新源 |
| Phase 3 | 远程配置与 ETag、灰度白名单、崩溃上报、Caddy/Compose、定时加密在线备份与恢复 |

## 本地启动

在仓库根目录将 `configs/.env.example` 复制为 `configs/.env`，将 `configs/apps.example.yaml` 复制为 `configs/apps.yaml`。设置 `SHIPHUB_DEV=true`、`SHIPHUB_PUBLIC_URL=http://127.0.0.1:8080`。填写 `SHIPHUB_ADMIN_PASSWORD` 可在管理员表为空时创建账号，`SHIPHUB_ADMIN_USER` 默认是 `admin`。初始密码至少 8 个字符，最多 72 字节。此后从「配置、Webhook 与备份」的「账号安全」修改密码。脚本继续使用 `SHIPHUB_ADMIN_KEY`。访问私有仓库、接收 Webhook、调试 MCP 或测试备份时，分别填写 `GITHUB_TOKEN`、`SHIPHUB_WEBHOOK_SECRET`、`SHIPHUB_MCP_TOKEN`、`BACKUP_PASSPHRASE`。 [环境变量模板](../configs/.env.example) · [应用配置模板](../configs/apps.example.yaml)

两步验证默认关闭。启用前需配置固定的 `SHIPHUB_HMAC_SECRET`，至少 32 字节。恢复 SQLite 备份时同时恢复原密钥，验证器才能继续使用。如果启动时已经建好管理员账号，可以从 `.env` 移除初始密码。

```sh
go run ./cmd/shiphub
curl -i http://127.0.0.1:8080/healthz
```

Windows 可在仓库根目录运行 `.\shiphub.exe`，或双击根目录的 `shiphub.exe`。浏览器打开 `http://127.0.0.1:8080/admin/`，可用账号密码登录，也可切换到 Admin Key 登录。

Admin 联调使用 Vite 5173 的同源代理。直接跨域时，开发模式允许 `http://localhost:5173` 与 `http://127.0.0.1:5173`，请求需启用 `credentials: "include"`。Cookie 登录时使用相同主机名。

`apps.yaml` 保存后约 300 ms 开始重载。校验失败时继续使用上一次生效配置，可从 `GET /admin/api/system/config-yaml` 查看 `data.valid` 和 `data.error`。通过管理 API 改配置时，服务会原子替换 YAML 文件。生产挂载整个 `configs/` 目录。`.env` 和对象存储凭证在进程启动时读取。

## API 约定

管理路由遵循开发计划第 2 节的冻结清单，客户端路由遵循技术设计第 6 节。 [管理路由契约](DEV_PLAN.md#2-前后端联调接口契约补充冻结版) · [客户端路由契约](TECH_DESIGN.md#6-完整-restful-api-契约文档)

REST JSON 响应固定为以下结构。失败时 `code` 为业务错误码，`data` 为 `null`，响应头 `X-Request-ID` 对应同一请求。

```json
{"code":0,"message":"ok","data":{},"request_id":"req_..."}
```

`POST /admin/api/auth/login` 接受 `{"username":"admin","password":"…"}` 或 `{"admin_key":"…"}`。直接登录时签发 HttpOnly、SameSite=Strict Cookie `shiphub_session`，HTTPS 下 Cookie 带 `Secure`。账号启用两步验证后，密码登录先返回 `requires_2fa: true` 和一个有效期为 5 分钟的 `challenge_token`。向 `POST /admin/api/auth/2fa/verify` 提交 `{"challenge_token":"…","code":"…"}`，可用 6 位 TOTP 或一次性恢复码换取会话 Cookie。同一 IP 对登录和验证各有每分钟 10 次的请求上限。

`GET /admin/api/auth/me` 返回 `authenticated`、`username`、`totp_enabled` 和 `auth_mode`。`POST /admin/api/auth/logout` 注销。命令行可直接使用 `X-Admin-Key` 或 `Authorization: Bearer <SHIPHUB_ADMIN_KEY>`。账号安全接口使用账号会话。

| 管理接口 | 请求体或查询 |
| --- | --- |
| `POST /admin/api/auth/password` | `{"current_password":"…","new_password":"…"}`。当前会话保留，其他账号会话失效 |
| `POST /admin/api/auth/2fa/setup` | 无请求体。返回 `secret`、`otpauth_uri`、`qr_png_base64`。10 分钟内用同一会话确认绑定 |
| `POST /admin/api/auth/2fa/enable` | `{"code":"…"}`。成功返回 8 个备用恢复码，仅显示一次 |
| `POST /admin/api/auth/2fa/disable` | `{"password":"…"}` 或 `{"code":"…"}`。清除验证器密钥与剩余恢复码 |
| `POST /admin/api/apps` | 直接提交应用对象，最少提供 `{"id":"sample-app","name":"Sample","repo":"owner/repo"}`。可提交 `modules`、`assets_repo`、`platforms`、`storage` 等 YAML 同名字段 |
| `PUT /admin/api/apps/:app_id` | 提交需要修改的应用字段。`id` 固定，`enabled:false` 暂停分发和同步 |
| `PUT /admin/api/apps/:app_id/releases/:release_id` | `{"force_update":true,"status":"yanked"}`，可单独修改任一字段。`release_id` 使用管理列表中的 `id` |
| `PUT /admin/api/apps/:app_id/min-version` | `{"min_supported_version":{"android":"1.2.0"}}`，替换整张平台映射 |
| `POST /admin/api/storage/policy` | `{"auto_oss_threshold_mb":20,"default_large_storage":"r2","local_cache_max_mb":5120}` |
| `POST /admin/api/storage/providers` | `{"id":"r2","type":"cloudflare-r2","enabled":true,"endpoint":"https://ACCOUNT.r2.cloudflarestorage.com","region":"auto","bucket":"shiphub-assets","secret_ref":"R2","sign_ttl":"20m"}` |
| `POST /admin/api/storage/providers/:provider/test` | 无请求体。查看 `data.ok`、`data.latency_ms`、`data.error` |
| `POST /admin/api/storage/local/purge` | 空请求体清理冷缓存，`{"object_key":"releases/…"}` 清理单个对象 |
| `PUT /admin/api/apps/:app_id/config` | 直接传配置对象，例如 `{"maintenance":true,"banner":"测试公告"}`。管理读取返回 `data.version`、`data.etag`、`data.data` |
| `POST /admin/api/apps/:app_id/whitelist` | `{"device_id":"test-device","note":"内测机"}` |
| `DELETE /admin/api/apps/:app_id/whitelist` | `?device_id=test-device` 或 `{"device_id":"test-device"}` |
| `POST /admin/api/sync/:target_id` | `{"job_type":"full"}`，可选 `release`、`store_assets`、`docs`。目标可为应用 ID、`all`、`global` 或 `shared_assets` |
| `GET /admin/api/sync/jobs` | `?target_id=sample-app&page=1&page_size=20`，返回任务与 Webhook 审计 |
| `POST /admin/api/system/backup` | 无请求体。成功返回 `201` 和归档文件名。`GET /admin/api/dashboard` 的 `data.last_backup` 提供最近一次状态 |

客户端按 HTTP 状态处理原生协议响应。

| 接口 | 协议响应 |
| --- | --- |
| `GET /api/v1/dl/:token` | OSS `302` 或本地文件 `200`/`206`。支持 `Range`。无效 Token 为 `403`，过期为 `410`，应重新获取链接。若返回 `429` 或 `503`，按 `Retry-After` 指定的秒数稍后重试 |
| `GET /api/v1/media/*` | 图片内容，可用 ETag 缓存 |
| Tauri 更新源 | 原生 JSON，有新版本时返回 `200`，无更新返回空 `204` |
| Electron / Sparkle 更新源 | 分别返回 YAML 与 RSS XML |
| `GET /api/v1/apps/:app_id/config` | `200` 时 REST 响应的 `data` 为配置对象。原样发送 ETag 到 `If-None-Match`，匹配时返回空 `304` |
| `/mcp` 和 `/mcp/sse` | JSON-RPC 和 SSE 协议消息 |

## 发布和商店

GitHub Webhook 使用 `POST /api/v1/webhooks/github`，选择 JSON、Release 和 Push 事件，Secret 与 `SHIPHUB_WEBHOOK_SECRET` 一致。验签基于原始请求体的 `X-Hub-Signature-256`。收到 `202` 后可从同步日志查看任务结果。定时兜底间隔由 `SHIPHUB_SYNC_INTERVAL` 配置，默认为 `30m`。

`SHIPHUB_SYNC_TIMEOUT` 控制单个同步任务的总时限，也用于网关单个文件的后台回源，默认 `2h`。同步时限包括该任务中所有文件的下载和上传。网络较慢时可在 `configs/.env` 中调整，重启服务后生效。安装包和商店资源在重试时会检查同一版本的缓存大小并核对已有的 SHA-256，校验通过即可复用。读取正文时连接中断或提前结束，最多尝试 3 次，每次从头写入新的临时文件。

新安装包在同步时下载并校验，首次导入会消耗额外带宽和本地空间。取源失败且没有可用副本时，更新接口继续选择符合条件的上个版本。若只有远端上传失败，已校验的本地副本仍可下载。仅当同一安装包的 `.sig` 仍在附件清单内但暂时读不到时，保留原签名。

下载签名有效期为 30 分钟。公开页点击时会刷新即将过期的链接，版本或文件变更时提示重新选择。客户端收到 `410` 也应重新查询并核对文件摘要。`HEAD` 会检查实际可读性，缓存未命中时可能触发回源。网关先校验文件再交付。缓存清理后的首次 `Range` 请求如等待超过 350 毫秒，会收到 `503` 和 `Retry-After: 2`，后台继续同一次回源。每个 IP 在同一分钟内对同一链接发起的递增且不重叠的单段请求，每段最多 16 MiB，最多 64 段合计占一次限额。多段、开放区间和带 `If-Range` 的请求独立计数。

监控页检查 ShipHub 自身版本时，若 GitHub 拒绝 `GITHUB_TOKEN`（HTTP 401 或 403），会匿名重试公开的 Release 或标签接口。这只影响版本检查。私有仓库同步出现鉴权错误时，仍需检查该应用绑定的令牌或环境变量中的默认令牌。

1. 在 Release 上传包含平台与架构的安装包，例如 `sample-app-1.2.0-android-arm64.apk`。可随包上传 `SHA256SUMS.txt` 或 `<文件名>.sha256`，也可由同步任务计算。用 `/updates/latest?platform=android&arch=arm64&current_version=1.1.0` 检查 `data.asset`，随后请求其中的 `download_url`。标准 JSON 接口支持可选的 `formats=exe,msi` 等格式过滤（最多 8 个小写扩展名，不含点号），先过滤再选最新版本。未指定时保留原有行为。仅 ZIP 已就绪的版本不会被推送给只接受安装器的客户端。
2. 启用 `updater_adapters.tauri`、`electron` 或 `sparkle` 后使用各框架对应的路由。Tauri 和 Sparkle 从同名 `<文件名>.sig` 读取签名。Sparkle 支持纯 EdDSA 签名以及 `sign_update` 输出中的 `edSignature="…"`。Electron 使用计算出的 SHA-512，Windows、macOS、Linux 分别使用 EXE、ZIP、AppImage，按需传入 `arch`。上线前用目标客户端验证客户端的签名配置和安装包格式。
3. 将资源置于 `<app_id>/<category>/<asset_id>/manifest.json` 或 `shared/<category>/<asset_id>/manifest.json`。共享资源的 `app_id` 为 `"*"`。安装包可来自 Git blob、Git LFS 或 manifest 内 `artifact.github_release_asset_id` 指定的同仓库 Release Asset。旧字段 `artifact.github_asset_id` 仍可使用，两者同时填写时值须一致。Manifest 必须声明文件大小与 SHA-256，JSON 附件同样按这两项校验。图标支持 WebP 或 PNG，截图使用 WebP，每张最多 100 KiB。详情接口先匹配独有资源，再查共享资源。客户端可传 `app_version`、`platform` 和 `include_shared` 来约束结果。
4. 在 `beta_mode: whitelist` 下，未授权 `device_id` 请求 `channel=beta` 时回退稳定版。开启 `modules.crash_report` 后可提交 `app_version`、`platform`、`os_version`、`error_message` 和 `stack_trace`，每条最多 32 KiB，同一 IP 每分钟最多 5 次，保留 30 天。

## 存储联调

配置中的 `secret_ref: R2` 对应 `R2_ACCESS_KEY_ID`、`R2_ACCESS_KEY_SECRET` 和可选的 `R2_SESSION_TOKEN`。每个驱动应使用限定到目标桶及前缀的凭证。管理端探针执行 Put、签名 GET、Delete，并实际比对下载的内容。

- 单个驱动的探活时限为 30 秒，临时对象清理另有 5 秒。遇到网络中断、HTTP 408 或 5xx 时，探针会重试一次 GET。签名被拒绝或内容不匹配会直接报错。
- `aliyun-oss`、`cloudflare-r2`、`s3` 和 `tencent-cos` 上传达到 16 MiB 的可定位文件时，默认使用 8 MiB 分片，最多并发上传两片。SDK 可单独重试失败的分片。凭证需允许初始化、上传、完成和取消分片上传。探活会额外用一个很小的分片执行初始化、上传和合并，失败时尝试取消，并清理测试对象。
- 驱动的签名 GET 探测失败时暂停跳转并清除该驱动的文件检查记录，签名读取恢复后重新启用。网关按对象和大小缓存读取检查结果一分钟。网络错误、HTTP 408 或 5xx 最多重试一次，两次合计不超过 8 秒。若最后一次探测超时，普通下载可以沿用过去 10 分钟内同一对象的成功检查结果，续传还要求曾确认支持 Range。每次跳转仍会重新签名。`HEAD` 强制检查，不接受过期记录；鉴权拒绝、文件不存在或大小不符会立即清除记录。
- 无法跳转时依次尝试已校验缓存、存储源站和 GitHub。客户端收到 `302` 后若下载域名发生故障，应重新请求网关链接。网关返回 `410` 时应重新获取下载链接，续传前须确认版本、大小及 SHA-256 没有变化。
- 资源指定的驱动优先于应用绑定。路由结果为 `local` 且体积高于阈值时，分流到 `default_large_storage`。默认阈值为 20 MiB，未配置默认远程驱动时保留在本地。应用可覆盖阈值。
- `aliyun-oss` 使用阿里云 OSS V4 签名。`endpoint` 使用对应地域的服务地址，`domain` 可填已经绑定至该桶的 CNAME。`tencent-cos` 与 `s3` 使用 SigV4，经自定义 `domain` 下载时，网关须识别签名使用的主机名与路径中的桶名。首次配置先保持 `domain` 为空并运行探针。
- `cloudflare-r2` 默认直签到 R2 S3 API，`region` 填 `auto`。使用加速域名时，将 Worker 绑定到专用下载域名，设置 `R2_API_ORIGIN` 为与 `endpoint` 相同的 HTTPS 源站，`R2_BUCKET` 为与 `bucket` 相同的桶名。将 Worker 域名填入 `domain` 后再跑探针。Worker 仅转发该桶的签名 GET，保留 Range，由 R2 校验签名。桶保持私有。 [R2 Worker](../deploy/r2-download-worker.js)

## MCP 联调

客户端使用 `Authorization: Bearer <SHIPHUB_MCP_TOKEN>`。Streamable HTTP 端点为 `POST /mcp`，无状态运行，协商 `2025-03-26`、`2025-06-18` 或 `2025-11-25`。旧版 SSE 客户端从 `GET /mcp/sse` 接收 `endpoint` 事件，向给出的 `/mcp/messages?session_id=…` 投递请求，使用 `2024-11-05` 协议。

```sh
SHIPHUB_URL="${SHIPHUB_URL:-http://127.0.0.1:8080}"
curl -sS "$SHIPHUB_URL/mcp" \
  -H "Authorization: Bearer $SHIPHUB_MCP_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"smoke","version":"1.0"}}}'
```

客户端在初始化后发送 `notifications/initialized`，用 `tools/list` 获取 Schema，再以 `tools/call` 调用 `list_projects`、`get_project_overview`、`search_docs`、`read_doc`。`read_doc` 的行号从 1 开始，每次最多 500 行或 32 KiB。文档项目的 `doc_paths` 可填写 `docs/` 这类目录前缀和 `README.md` 这类文件路径。

## 部署与恢复

在 `configs/.env` 设置 `SHIPHUB_DOMAIN` 与至少 32 字节的 `SHIPHUB_HMAC_SECRET`。设置管理员初始账号密码，或配置至少 32 字节的 `SHIPHUB_ADMIN_KEY`。通过 DNS 将域名指向部署节点以签发 HTTPS 证书。Caddy 根据连接源地址只允许本机或 Tailscale 网段访问 `/admin`。内网客户端应经由该节点的 Tailscale 地址访问同一域名。发布后从公网和 tailnet 各请求一次 `/admin/`，确认分别得到 `403` 和登录页面。

```sh
docker compose --env-file configs/.env -f deploy/docker-compose.yml up -d --build
```

日备份在配置 `BACKUP_PASSPHRASE` 后使用 `--profile backup` 启用，默认在容器时区每天 03:30 执行。也可运行 `shiphub backup` 或调用手动备份 API。归档使用 SQLite 在线快照、gzip 和 AES-256-GCM，包含 `shiphub.db`、生效的 `apps.yaml` 与小型媒体，保存在数据目录的 `backups/` 下。`.env` 和解密口令单独保管。发行包和资源包可在恢复后重新同步。

本地归档保留 14 天。配置 `SHIPHUB_BACKUP_PROVIDER` 后，备份会额外上传到该驱动的 `<prefix>/backups/`，请在目标桶为此路径配置 14 天的生命周期过期规则。上传失败时本地归档仍然可用，后台显示 `upload_failed`，可在恢复连通后再触发。

恢复时，在进程环境中设置原来的 `BACKUP_PASSPHRASE`，先将归档解密至临时目录并验明内容。

```sh
mkdir -p ./restore
shiphub decrypt-backup /path/to/shiphub-backup.tar.gz.enc ./restore/shiphub.tar.gz
tar -tzf ./restore/shiphub.tar.gz
tar -xzf ./restore/shiphub.tar.gz -C ./restore
```

暂停服务和定时备份，保留旧数据目录，再将快照的 `shiphub.db` 放入新 `SHIPHUB_DATA_DIR`，媒体 `media/` 放入 `cache/` 或所配本地缓存目录，将 `apps.yaml` 放回配置目录。恢复 `.env` 后启动服务，依次检查 `/healthz`、远程配置、文档搜索及版本和资源同步。

## 本地验收命令

```sh
go vet ./...
go test -race ./...
npm --prefix web run build
go build -o shiphub.exe ./cmd/shiphub      # Linux/macOS 使用 -o shiphub
node scripts/smoke-local.mjs --browser
node deploy/r2-download-worker.test.mjs
docker compose --env-file configs/.env.example -f deploy/docker-compose.yml --profile backup config --no-env-resolution --quiet
caddy validate --config deploy/Caddyfile --adapter caddyfile
```

`go test -race` 在 Windows 上需要启用 CGO 并安装兼容的 GCC。生产 Linux 构建使用 `CGO_ENABLED=0`。可执行文件冒烟测试在 `.shiphub-work/` 生成临时配置和数据库，使用自带的测试凭据。`--browser` 需要 Chrome 或 Edge，可用 `SHIPHUB_SMOKE_BROWSER` 指定路径。集成测试用 `httptest` 模拟 GitHub 和对象存储，覆盖签名跳转、Range、MCP、商店隔离、原生桌面更新源、远程配置、灰度、崩溃上报和备份恢复。
