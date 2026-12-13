# ShipHub（个人应用分发与研发中台）完整产品需求文档（PRD）

**文档版本**：v2.0（基于需求草案 v1.1 全面深化）  
**产品代号**：ShipHub（Personal App Hub）  
**更新日期**：2026-12-10  
**目标读者**：独立开发者（产品/架构/研发）、AI 辅助研发代理、未来协作开发者  
**部署形态**：单台香港服务器（Go 单二进制 + SQLite + Caddy + 多驱动 OSS）

---

## 1. 产品概述与战略定位

### 1.1 产品愿景
为个人独立开发者打造一套**极简、零冗余、可扩展、声明式与可视化并存**的「应用分发与研发中台」。通过单一中台底座，统一承接旗下所有跨端应用（公有/私有仓库）的版本升级、大文件 OSS 分流、通用资源商店以及多机 AI 研发文档中心，彻底消除「每个 App 重复造后端轮子」与「多台开发机知识割裂」的效率损耗。

### 1.2 核心痛点与解决策略

| 痛点维度 | 现状问题 | ShipHub 解决策略 |
| :--- | :--- | :--- |
| **后端重复维护** | 工具类/客户端应用本身无需重业务后端，却都需要更新检查、公告开关、主题/字体/插件分发。 | 统一抽象为多租户（按 `app_id` 隔离）的通用分发中台，新项目通过配置接入，零代码复用。 |
| **私有仓库分发受限** | GitHub Private Release 无法匿名下载；客户端内置 PAT 极易泄露；国内直连 GitHub 慢且不稳定。 | 后端统一托管 GitHub 凭证，对外签发短效 HMAC 下载 Token；命中本地缓存或 OSS 签名直链分发，客户端永不接触密钥。 |
| **单机出口带宽瓶颈** | 香港小水管服务器直出大体积安装包（如百兆级浏览器、全量中文字体包）极易打满带宽并导致超时。 | 控制面与数据面解耦，引入**多驱动 OSS 存储抽象层**与**双层分流策略**（应用绑定 + 体积阈值自动兜底），香港服务器仅做 302 签名跳转，零流量消耗。 |
| **资源归属与复用混杂** | 主题、插件、规则包属于单个 App 独有，而字体库等基础资源可跨 App 复用；缺乏统一图标与预览规范。 | Asset Registry 引入 `scope`（`app_exclusive` / `shared`）归属隔离机制，统一 `manifest.json` 规范与图标/色板/截图预览标准。 |
| **多机开发与 AI 读文档割裂** | 在办公室、家里、笔记本多台设备间切换开发时，PRD/设计文档分散在各私有仓库，AI 工具无法跨项目检索最新文档。 | 以 Git 仓库为唯一真相源（Single Source of Truth），中台自动聚合所有项目 Markdown 文档构建 FTS5 全文索引，并暴露远程 MCP Server 供多机 AI 工具直连读取。 |

### 1.3 用户角色与核心场景

| 角色 | 典型身份 | 核心诉求 | 访问入口 |
| :--- | :--- | :--- | :--- |
| **终端用户（Client App）** | 音乐 App / KTV / 邮件 / 浏览器客户端程序 | 自动检查更新、高速断点续传下载、安全校验安装包、浏览并一键安装兼容的主题/字体/插件/规则包、拉取远程公告与配置。 | 公网只读 API (`/api/v1/*`) |
| **独立开发者（Admin）** | 平台所有者与运维者 | 可视化快速接入新 App、配置多厂商 OSS 驱动与分流阈值、手动触发同步、查看同步/下载状态、在线查阅全项目文档。 | 内网/Tailscale 管理后台 (`/admin/*`) + 直接编辑 `apps.yaml` |
| **AI 编程助手（MCP Client）** | Codex、Cursor、Claude Code、Antigravity 等 | 跨台式机/笔记本实时列出所有托管项目、按关键词检索设计文档与接口契约、精确读取指定 Markdown 文件内容。 | 远程 MCP 端点 (`/mcp`, Bearer Token 鉴权) |
| **自动化事件源（GitHub）** | GitHub Webhook 推送服务 | 发布 Release 或 Push 资源/文档变更后，秒级通知中台完成元数据刷新、OSS 转存与索引重建。 | Webhook 端点 (`/api/v1/webhooks/github`, HMAC 验签) |

---

## 2. 接入项目矩阵与业务全景

### 2.1 首批托管项目能力规划

| 项目 ID (`app_id`) | 项目名称 | 图标标识 | 目标平台 | 应用更新 | 资源商店（独有） | 资源商店（共享） | 推荐存储驱动 |
| :--- | :--- | :--- | :--- | :---: | :--- | :--- | :--- |
| `music-hub` | 聚合音乐管理 App | `disc-3` | Android, iOS, macOS, Windows | 全端升级 | 手机端主题 (`theme`)、电脑端插件 (`plugin`) | 字体库 (`font`) | `aliyun-oss`（或 `r2`） |
| `ktv-app` | KTV 项目 | `mic-vocal` | Android, iOS | 全端升级 | 音效预设/歌词皮肤 (`rule`/`theme`，预留) | 字体库 (`font`) | `local`（大包自动兜底 OSS） |
| `mail-platform` | 邮件管理平台 | `mail` | Windows, macOS | 桌面端升级 | 暂无 | 按需启用 | `local` |
| `incognito-browser` | 谷歌内核无痕浏览器 | `shield-half` | Windows, macOS, Android | 全端升级 | 指纹/反追踪规则库 (`rule`，预留) | 暂无 | `r2`（Cloudflare R2） |

### 2.2 产品能力边界（明确不做）
为了恪守「极简单体、低运维」原则，ShipHub 明确**不包含**以下重业务能力：
1. 不做终端用户账号体系、登录鉴权与付费结算（资源商店面向客户端免登录分发）。
2. 不做 CI/CD 编译构建（编译打包由 GitHub Actions 或本地构建完成，ShipHub 仅负责 Release 产物托管、转存与分发）。
3. 不做在线文档协同编辑（Git 仓库是唯一真相源，Web 文档中心与 MCP 仅提供只读检索与阅读，杜绝双写冲突）。
4. 不做复杂的分布式微服务拆分（坚持单二进制 + 单机 SQLite）。

---

## 3. 核心功能模块详细需求

### 3.1 模块一：应用接入与声明式配置管理

#### 3.1.1 业务目标
实现「声明式配置文件（`apps.yaml`）」与「可视化 Web 管理端」双向打通：开发者既可以通过 Git/SSH 直接编辑 `apps.yaml` 触发热重载，也可以在管理端表单一键新增/编辑应用并自动持久化回写 `apps.yaml`，无需重启服务。

#### 3.1.2 核心功能需求
1. **可视化新增/编辑应用**
   - **基础信息**：`app_id`（全局唯一，仅允许小写字母、数字、连字符 `^[a-z0-9][a-z0-9-]{1,31}$`，创建后不可修改）、应用名称 `name`、描述 `description`。
   - **视觉图标**：支持 Lucide 图标标识 `icon`（如 `disc-3`）与自定义图标 `icon_url`（支持上传 `.webp`/`.png` 或填写相对路径，上传时自动校验体积 ≤ 100KB）。
   - **代码仓库绑定**：主应用仓库 `repo`（`owner/repo`）、是否私有仓库 `private`（布尔值）、可选独立资源商店仓库 `assets_repo`、文档监听路径列表 `doc_paths`（默认 `["docs/", "README.md", "AGENTS.md", "DEV_PLAN.md"]`）。
   - **平台与通道**：勾选支持平台 `platforms`（`android` / `ios` / `macos` / `windows` / `linux`），配置启用通道（默认 `stable`, `beta`）。
   - **存储策略**：绑定默认存储驱动 `storage`（下拉选择已配置的 `storage_providers` 键名，默认 `local`），可选覆盖全局大包分流阈值。
   - **功能模块开关**：独立控制该应用启用哪些能力（`updates`、`store`、`docs`、`remote_config`、`crash_report`）。
2. **配置校验与原子热重载**
   - 提交表单或修改磁盘 `apps.yaml` 时，系统先执行完整 Schema 校验（如引用了不存在的 `storage` 驱动、重复 `app_id`、非法仓库格式等）。
   - 校验通过后采用「写临时文件 → 校验 → 原子 `rename` 替换」更新 `apps.yaml`，并在内存中原子切换配置快照，同时更新 SQLite 中的 `apps` 镜像表。
   - 新增应用提交成功后，自动异步触发一次全量初始化任务：拉取最近 N 个 Release、初始化空 Remote Config、同步该仓库文档入 FTS5 索引、同步资源商店 Manifest（如配置了 `assets_repo`）。
   - 校验失败时保留旧配置继续服务，并返回精确字段级错误提示。
3. **应用下线 / 归档**
   - 支持将应用标记为 `disabled`（暂停对外更新/商店分发与同步任务，保留历史数据与配置）或删除配置（删除前二次确认，默认不自动删除 OSS 远程物理文件以防误删）。

#### 3.1.3 验收标准（AC）
- [ ] 在管理端填写新应用表单并保存后，1 秒内磁盘 `apps.yaml` 更新完毕且格式规范、注释尽量保留或结构清晰。
- [ ] 无需重启进程，立刻调用 `/api/v1/apps/{new_app_id}/updates/latest` 即可正常响应（若仓库已有 Release 则同步完成后返回最新版本）。
- [ ] 手动修改 `apps.yaml` 并保存，系统在 2 秒内自动检测到文件变更并完成热重载；若手工改坏 YAML 语法，服务不崩溃并在日志与管理端告警。

---

### 3.2 模块二：统一应用更新中心（Update Center）

#### 3.2.1 业务目标
统一管理所有托管 App 的版本生命周期，解决公/私有 GitHub Release 的安全分发、多平台多架构精准匹配、强制更新控制及桌面端主流更新框架兼容问题。

#### 3.2.2 核心功能需求
1. **GitHub Release 自动与兜底同步**
   - **实时触发**：接收 GitHub `release` 事件 Webhook（`published`、`edited`、`deleted`、`prerelease`、`released`），验签通过后异步拉取该 Release 的 Tag、Release Notes、是否为 Prerelease 及所有 Assets 元数据。
   - **定时兜底**：内置定时巡检器（默认每 30 分钟执行一次，可配置），比对各仓库最新 Release，防止 Webhook 偶发丢包或网络抖动导致漏同步。
   - **手动触发**：管理端支持对单个 App 或全部 App 一键触发「立即同步」。
   - **产物自动识别（Platform / Arch / Format 解析）**：
     - 自动根据 Asset 文件名规则识别 `platform`（`android`/`ios`/`macos`/`windows`/`linux`）与 `arch`（`arm64`/`armv7`/`x64`/`x86`/`universal`），同时支持在 `apps.yaml` 中为特殊命名项目配置自定义正则映射规则。
     - 自动提取或计算 `sha256`（优先读取同 Release 下的 `SHA256SUMS.txt` / `.sha256` 文件；若未提供，则在拉取转存 OSS 或本地缓存时实时流式计算并回填入库）。
2. **多维度版本检查逻辑**
   - 客户端请求携带：`app_id`、`platform`、`arch`（可选）、`channel`（默认 `stable`，可选 `beta`）、`current_version`（SemVer，如 `1.2.3`）、`device_id`（灰度可选）。
   - **版本匹配规则**：
     - 过滤 `channel` 匹配（`stable` 仅匹配正式版；`beta` 匹配正式版与预发布版中更高者）、`platform` 与 `arch` 匹配且状态为 `active` 的最新 Release。
     - 严格按 SemVer 语义化版本号比较 `latest_version` 与 `current_version`：若 `latest_version > current_version`，返回 `has_update: true`；否则返回 `has_update: false`。
   - **强制更新（Force Update）判定**：
     - 支持在管理端为每个 App 按平台配置 `min_supported_version`（最低可用版本），或为单个 Release 勾选 `force_update: true`。
     - 当 `current_version < min_supported_version` 或目标版本及中间任一跨越版本标记为 `force_update` 时，响应中返回 `force_update: true`。
3. **短效签名安全下载代理**
   - 更新检查接口不直接暴露 GitHub 原始 URL 或 OSS 原始 Key，而是返回中台签发的短效下载链接：`/api/v1/dl/{signed_token}`（默认有效期 30 分钟）。
   - 客户端请求 `/api/v1/dl/{signed_token}` 时：
     1. 校验 HMAC 签名有效性及过期时间（无效返回 `403`，过期返回 `410 Gone`）。
     2. 根据存储路由策略执行分发：
        - **分支 A（已同步至 OSS/R2）**：动态生成 15–30 分钟有效期的 OSS Presigned URL，返回 `302 Found` 跳转，香港服务器不消耗出站流量。
        - **分支 B（命中本地缓存）**：直接通过高效文件发送（支持 HTTP `Range` 请求头实现断点续传与多线程下载），返回 `200`/`206` 及正确 `Content-Length`、`Content-Disposition`、`ETag`。
        - **分支 C（本地未命中 / OSS 尚未转存完成）**：后端携带 GitHub Token 发起私有/公有仓库 Asset 流式拉取，边向客户端透传响应流、边写入本地临时缓存（并发请求同一文件通过 `singleflight` 合并回源，避免重复打爆带宽），落盘校验完整后转为正式缓存，并按需触发后台异步转存 OSS。
4. **桌面端自动更新框架原生适配**
   - 为减少客户端改造成本，中台提供标准适配路由（按需开启）：
     - **Tauri Updater**：`GET /api/v1/apps/{app_id}/updates/tauri/{target}/{arch}/{current_version}`（返回 Tauri 规范 JSON，含 `version`, `notes`, `pub_date`, `url`, `signature`）。
     - **Electron (`electron-updater`)**：`GET /api/v1/apps/{app_id}/updates/electron/{channel}/latest.yml`（及 `latest-mac.yml` / `latest-linux.yml`）。
     - **macOS Sparkle**：`GET /api/v1/apps/{app_id}/updates/sparkle/appcast.xml`。

#### 3.2.3 异常流与边界处理
- **私有仓库 Token 失效**：同步任务记录明确错误 `GITHUB_AUTH_FAILED`，在管理端首页展示红色告警横幅，但不清空历史已入库版本，确保客户端仍可正常下载已缓存/已转存的历史稳定版。
- **GitHub Release 被撤回/删除**：同步时将对应版本软标记为 `yanked`，客户端检查更新时自动忽略该版本。
- **单版本多产物**：如 Android 同时有 `arm64-v8a` 与 `universal` APK，若客户端未传 `arch` 或精确 `arch` 缺失，自动降级匹配 `universal`。

---

### 3.3 模块三：多驱动 OSS 对象存储与智能分流

#### 3.3.1 业务目标
通过统一的存储抽象层兼容多家主流云存储（阿里云 OSS、腾讯云 COS、Cloudflare R2、任意 S3 兼容存储及 HK 本地磁盘缓存），实现「成本最优 + 国内/海外下载速度最优 + 香港服务器带宽保护」。

#### 3.3.2 双层分流策略（核心业务规则）
当一个 Release 产物或商店资源包需要入库分发时，按以下优先级决定其最终存储驱动（`resolved_storage`）：

1. **资源级显式覆盖（最高优先级）**：若资源商店 `manifest.json` 中显式指定了 `artifact.storage`（且该驱动已启用），优先使用该驱动。
2. **应用级绑定**：读取该应用在 `apps.yaml` 中配置的默认 `storage` 驱动（例如 `music-hub` → `aliyun-oss`，`incognito-browser` → `r2`，`ktv-app` → `local`）。
3. **全局大包体积阈值兜底**：
   - 若前两步解析结果为 `local`，但文件体积 `size_bytes > storage_policy.auto_oss_threshold_mb * 1024 * 1024`（默认 `20 MB`），系统**强制自动升级路由**至 `storage_policy.default_large_storage`（如 `r2` 或 `aliyun-oss`）。
   - 典型效果：`ktv-app` 默认走 `local`，其 12MB 的普通安装包直接由 HK 本地缓存秒出；若某次发版或共享字体包达到 45MB，自动分流至 R2/OSS，防止打满 HK 带宽。

#### 3.3.3 管理端存储治理能力
- **可视化管理 OSS 驱动**：新增/编辑/停用存储驱动（配置驱动类型、Endpoint、Region、Bucket、自定义加速域名 `domain`、签名有效期 `sign_ttl`、路径前缀 `prefix`）。
- **凭证安全隔离**：AccessKey ID / SecretAccessKey **绝不写入 `apps.yaml` 或前端明文回显**，仅通过环境变量名引用（如 `secret_ref: ALIYUN_OSS` 对应 `.env` 中的 `ALIYUN_OSS_ACCESS_KEY_ID` / `ALIYUN_OSS_ACCESS_KEY_SECRET`）。
- **连通性一键测试**：支持在管理端点击「测试连通性」，后端执行写入极小探针文件 → 生成签名 URL 校验 → 删除探针文件的完整闭环测试，返回耗时与结果。
- **本地缓存水位管理**：配置 HK 本地缓存最大磁盘上限（如 `5 GB`），超过水位线时按 LRU（最近最少使用）策略自动清理冷门缓存文件，保护服务器磁盘不爆满。

---

### 3.4 模块四：通用资源与扩展商店（Asset Registry）

#### 3.4.1 业务目标
将所有非主程序二进制的可热更新静态资源（主题、字体、插件、音效预设、浏览器规则库等）统一收口到一套标准化的商店体系，支持**应用独有与跨应用共享隔离**、**富视觉图标预览**、**版本兼容性过滤**与 **Git 驱动发布**。

#### 3.4.2 归属隔离模型（`scope`）
| 归属类型 | `scope` 值 | `app_id` 取值 | 可见性规则 | 典型应用场景 |
| :--- | :--- | :--- | :--- | :--- |
| **应用独有** | `app_exclusive` | 具体应用 ID（如 `music-hub`） | 仅当客户端请求 `app_id=music-hub` 时可见 | 聚合音乐手机主题、电脑端音源插件、KTV 混响预设、浏览器指纹规则库 |
| **跨应用共享** | `shared` | `"*"` | 所有应用请求商店列表时，只要 `include_shared=true`（默认开启）且满足平台/分类条件均可见 | 开源中文字体库（思源黑体、霞鹜文楷等）、通用图标/基础素材包 |

#### 3.4.3 商店资源仓库目录规范（GitOps）
开发者在独立资源仓库（如 `owner/shiphub-assets` 或应用专属 `assets_repo`）中按如下约定维护资源：
```text
/
├── shared/                              # 跨应用共享资源 (scope: shared, app_id: *)
│   └── font/
│       ├── lxgw-wenkai/
│       │   ├── manifest.json
│       │   ├── package.zip              # 或通过 GitHub Release / LFS / 外部大文件关联
│       │   └── assets/
│       │       ├── icon.webp
│       │       └── preview-1.webp
├── music-hub/                           # 聚合音乐独有资源 (scope: app_exclusive)
│   ├── theme/
│   │   └── smoked-obsidian-glass/
│   │       ├── manifest.json
│   │       ├── package.zip
│   │       └── assets/
│   │           ├── icon.webp
│   │           ├── preview-1.webp
│   │           └── preview-2.webp
│   └── plugin/
│       └── netease-lyrics-provider/
│           ├── manifest.json
│           ├── package.zip
│           └── assets/icon.webp
└── incognito-browser/
    └── rule/
        └── anti-fingerprint-2026/
            ├── manifest.json
            └── package.zip
```

#### 3.4.4 视觉与图标预览规范
每个资源包在 `manifest.json` 的 `preview` 字段中**必须**至少提供 `icon_url` 或 `icon` 之一：
- `icon`：标准 Lucide 矢量图标名（作为兜底或轻量展示，如 `moon-star`、`type`、`puzzle`、`shield-check`）。
- `icon_url`：相对路径图片（强烈推荐 `.webp`，强制单张 ≤ 100KB，同步时由中台自动托管至 OSS/本地静态缓存并改写为可访问 URL）。
- `swatches`（可选，主题类推荐）：2–6 个十六进制主色调数组（如 `["#120F15", "#1F222B", "#8E9AAF"]`），客户端可在列表卡片直接渲染色卡预览。
- `screenshots`（可选）：最多 5 张详情页预览截图，统一 `.webp` 格式。

#### 3.4.5 品类专属 `payload` 业务契约
1. **主题包 (`category: "theme"`)**
   - `mode`: `"light" | "dark" | "system"`
   - `accent_color`: 主强调色（HEX）
   - `entry_file`: 主题入口描述文件（如 `"theme.json"`）
   - `supports_glass`: 布尔值（是否支持毛玻璃/液态玻璃特效）
2. **字体库 (`category: "font"`)**
   - `font_family`: 字体家族名称（如 `"LXGW WenKai"`）
   - `format`: `"ttf" | "otf" | "woff2"`
   - `weights`: 支持字重数组（如 `[400, 500, 700]`）
   - `subset`: 字符集范围（`"zh-CN" | "zh-TW" | "latin" | "full"`）
   - `preview_text`: 预览样句（如 `"落霞与孤鹜齐飞，秋水共长天一色 123456"`）
3. **电脑端插件 (`category: "plugin"`)**
   - `runtime`: 运行时沙箱类型（`"js-sandbox" | "wasm"`）
   - `entry`: 入口脚本或模块路径（如 `"dist/index.js"`）
   - `hooks`: 扩展点声明数组（如 `["music_source", "lyrics_provider", "scrobbler"]`）
   - `permissions`: 声明权限列表（如 `["network:https", "storage:local"]`），供客户端安装前向用户展示授权提示
   - `settings_schema`: 可选 JSON Schema，用于客户端自动渲染插件配置表单
4. **规则 / 音效包 (`category: "rule"`)**
   - `preset_type`: 规则类型（如 `"eq_preset" | "reverb_preset" | "fingerprint_rules" | "adblock_rules"`）
   - `engine`: 目标引擎标识（如 `"ktv-dsp-v1" | "chromium-stealth-v2"`）
   - `rule_count`: 规则/预设条目数
   - `entry_file`: 入口规则文件名

#### 3.4.6 客户端查询与过滤规则
- **查询条件**：`category`（可选，不传返回全部分类）、`platform`（必填或按需）、`app_version`（用于兼容性过滤）、`include_shared`（默认 `true`）、`tag`（按标签过滤）、`q`（按名称/描述/标签模糊检索）、`sort`（`updated_desc` / `downloads_desc` / `name_asc`）、`page` & `page_size`。
- **兼容性自动过滤**：若客户端传入 `app_version`，中台严格按 SemVer 过滤掉 `app_version < min_app_version` 或 `app_version > max_app_version` 的不兼容资源，避免旧版客户端安装后崩溃。
- **完整性安全底线**：每个资源包详情与下载响应均强绑定 `artifact.sha256` 与 `size_bytes`，客户端下载后必须校验一致方可解压加载。

---

### 3.5 模块五：多机开发与 AI 文档中心（AI Docs Hub & MCP）

#### 3.5.1 业务目标
打通「多台开发机（台式机/笔记本/Mac/Windows）× 多个公私有 GitHub 仓库 × 多种 AI 编程工具（Codex/Cursor/Claude Code/IDE）」的知识同步链路，让 AI 随时随地以毫秒级延迟检索并读取最新的项目设计文档、PRD、接口契约与全局研发规范。

#### 3.5.2 核心功能需求
1. **多源 Markdown 自动聚合**
   - 同步来源包括：所有托管 App 仓库 + 可选的「全局研发规范仓库（如 `owner/dev-standards`，映射为虚拟项目 `global`）」。
   - 按各项目配置的 `doc_paths` 白名单同步 `.md` / `.mdx` 文件（默认监听 `docs/**`、`README.md`、`AGENTS.md`、`DEV_PLAN.md`、`CHANGELOG.md`）。
   - 监听 GitHub `push` Webhook（仅当变更文件命中 `doc_paths` 且为默认分支时触发增量同步），配合定时全量校验兜底。
   - 自动解析 Markdown Frontmatter（标题、标签、版本）与一级标题作为文档 Title，记录 `commit_sha` 与最后修改时间。
2. **SQLite FTS5 全文检索引擎**
   - 支持中英文混合全文检索（使用 FTS5 `trigram` 或 unicode61 + 中文分词预处理），返回按相关性排序的命中片段（Snippet 高亮）。
   - 支持按 `project_id`、`path_prefix` 精准限定检索范围。
3. **远程 MCP Server（面向 AI 编程工具）**
   - 传输协议：支持 MCP 最新标准 **Streamable HTTP (`POST /mcp`)**，并向下兼容 **SSE (`GET /mcp/sse` + `POST /mcp/messages`)**，确保兼容 Codex、Cursor、Claude Code 等各类客户端。
   - 鉴权方式：`Authorization: Bearer <MCP_API_TOKEN>`（支持在管理端生成/轮换只读 Token）。
   - **标准工具集（Tools）**：
     1. `list_projects`：列出所有已索引项目（含 `global`）、文档数量、最后同步时间与简介。
     2. `get_project_overview(project_id)`：返回指定项目的目录树结构、平台/存储摘要、关键文档清单（优先置顶 `README.md`、`AGENTS.md`、`PRD`、`TECH_DESIGN`）。
     3. `search_docs(query, project_id?, limit?)`：跨项目或单项目全文检索文档，返回文件路径、标题、匹配摘要与相关性评分。
     4. `read_doc(project_id, path, start_line?, end_line?)`：读取指定文档全文或指定行范围内容（支持大文档分页读取，附带 `total_lines` 与 `commit_sha`）。
4. **管理端只读 Web 文档中心**
   - 提供左侧「项目切换 + 目录树」、顶部「全局实时全文搜索框」、右侧「Markdown 渲染阅读区（支持代码高亮与 Mermaid 图表）+ 复制原始路径/跳转 GitHub 链接」。

---

### 3.6 模块六：极简 Web 管理后台（Admin Console）

管理端作为单二进制内嵌静态页面提供，仅通过内网 / Tailscale / SSH 隧道访问，配合 `Admin Key` 登录（HttpOnly Cookie 或 Header）。

#### 信息架构（Sitemap）
1. **概览仪表盘（Dashboard）**
   - 核心指标卡片：托管应用总数、今日更新检查/下载次数、已接入 OSS 驱动数、本地缓存磁盘占用率、已索引文档总数。
   - 最近同步任务状态流（含失败告警一键重试）。
   - 快捷入口：「+ 新增应用」「触发全量同步」「查看 MCP 接入配置」。
2. **应用管理（Apps）**
   - 应用卡片/列表视图（展示应用图标、名称、`app_id`、私仓标识、绑定存储驱动、最新稳定版）。
   - 「新增/编辑应用」抽屉表单（提交即回写并热重载 `apps.yaml`）。
   - 应用详情页 Tabs：版本发布管理（强制更新/最低版本设置、产物 OSS 同步状态）、远程配置编辑、关联资源列表、同步日志。
3. **资源商店管理（Asset Store）**
   - 支持按「所属应用」「仅跨应用共享 (`shared`)」「资源分类 (`theme`/`font`/`plugin`/`rule`)」多维筛选。
   - 卡片直观展示资源图标、色板预览、版本号、归属标签（独有/共享）、存储驱动标识与下载次数。
   - 支持查看完整 `manifest.json`、查看校验状态（图标体积、SHA256）、手动触发商店索引重建。
4. **存储与 OSS 策略（Storage & OSS）**
   - 全局分流策略设置（`auto_oss_threshold_mb`、`default_large_storage`、本地缓存上限与一键清理缓存）。
   - 多驱动列表与配置表单、连通性测试按钮与延迟反馈。
5. **研发文档中心（Docs & MCP）**
   - 只读文档浏览与全文检索视图。
   - MCP 服务连接配置生成器（一键复制适用于 Cursor / Claude Code / Codex 的 JSON/TOML 配置片段，并可管理 Bearer Token）。
6. **系统与同步日志（System & Logs）**
   - Webhook 接收记录与同步任务历史明细。
   - 只读查看当前生效的 `apps.yaml` 快照与配置校验状态。
   - 数据库一键手动备份触发与最近备份状态展示。

---

### 3.7 模块七：预留演进能力（架构留口，按需启用）

| 能力 | 产品规格简述 | 启用阶段 |
| :--- | :--- | :--- |
| **远程配置（Remote Config）** | 按 `app_id` 存储一份结构化 JSON（如公告内容、维护模式开关、音乐音源热切配置）；接口返回 `ETag`，客户端带 `If-None-Match` 实现 `304 Not Modified` 零流量轮询。 | 第三期（数据库与路由一期留口） |
| **灰度发布与内测通道** | `beta` 通道支持两种模式：公开内测（任意传 `channel=beta` 可获取）或白名单内测（校验 `device_id` 是否在 `beta_whitelist` 中）。 | 第三期 |
| **极简崩溃日志上报** | `POST /api/v1/apps/{app_id}/crashes`，单条上报限大小 ≤ 32KB、单 IP 严格限流，仅采集 `app_version`、`platform`、`os_version`、`error_message`、`stack_trace`，保留最近 30 天自动清理。 | 第三期 |
| **多机非代码配置同步** | 面向开发者的加密 KV/片段存储（`.env` 模板、Prompt 模板），使用服务端主密钥 AES-256-GCM 加密落库，仅通过 Admin/MCP 鉴权访问。 | 第三期（按需） |

---

## 4. 非功能性需求（NFR）与安全底线

### 4.1 性能与资源占用指标
- **内存占用**：Go 服务常驻 RSS 内存 ≤ 60 MB（空闲约 20–40 MB），适配 1C1G / 2C2G 轻量香港云服务器。
- **接口响应延迟**：
  - 更新检查、商店列表、远程配置（SQLite 读取）：P95 < 50 ms。
  - 短效下载签名跳转（OSS 302）：P95 < 30 ms。
  - MCP 文档搜索（FTS5，1,000 篇文档以内）：P95 < 80 ms。
- **并发与流式代理**：支持至少 50 并发流式下载代理不 OOM（固定缓冲区流式拷贝，严禁将大文件整包读入内存）。

### 4.2 安全底线
1. **零客户端密钥暴露**：GitHub PAT/App 私钥、OSS AccessKey/SecretKey 仅存在于香港服务器 `.env`（权限 `0600`），严禁写入数据库、日志、前端代码或 `apps.yaml`。
2. **网络暴露面最小化**：`/admin/*` 默认仅绑定内网回环地址或由 Caddy 限制仅允许 Tailscale 网段 (`100.64.0.0/10`) / 本地回环访问，同时叠加 `Admin Key` 双重鉴权。
3. **防盗链与防刷**：
   - 下载链接强校验 HMAC-SHA256 签名与过期时间（默认 30 分钟）。
   - OSS Bucket 保持**私有读（Private）**，仅通过后端签发短期 Presigned URL 访问。
   - Caddy 层对公网 API 实施单 IP 速率限制（如更新/商店接口 60 req/min，下载接口 20 req/min）。
4. **客户端完整性校验**：所有更新包与资源包均强制提供 `sha256`，客户端 SDK 约定校验失败必须丢弃文件，拒绝安装/加载。
5. **Webhook 安全性**：强制校验 GitHub `X-Hub-Signature-256` 签名（使用常量时间比对 `hmac.Equal`），拒收未签名或验签失败请求。

### 4.3 可靠性与灾备
- **数据备份**：每日凌晨通过 SQLite 在线备份机制（无锁阻塞）导出数据库快照，连同 `apps.yaml` 打包压缩并加密上传至备用 OSS（或私有备份 Git 仓库），保留最近 14 天快照。
- **一键重建**：完整 Docker Compose 编排，服务器迁移或故障时，拉取镜像 + 还原 `.env`、`apps.yaml` 与 SQLite 备份文件，5 分钟内恢复全量服务。

---

## 5. 分期实施路线图与验收里程碑

### 第一期（MVP）：更新中心 + OSS 分流 + AI MCP 文档中心
- **目标**：解决私有仓库分发、大包带宽与多机 AI 读文档三大最高频痛点。
- **交付物**：
  1. 香港服务器 Caddy + Go + SQLite (WAL) 基础框架与 Docker Compose 部署方案。
  2. `apps.yaml` 加载器、热重载机制及管理端「新增/编辑应用」基础界面。
  3. GitHub Release Webhook + 30 分钟定时同步 + 统一更新检查接口。
  4. 多驱动 OSS 抽象层（首批支持 `local` + 阿里云 OSS + Cloudflare R2）及双层分流策略、短效签名 302/流式下载代理。
  5. 多仓库 Markdown 同步 + SQLite FTS5 索引 + 远程 MCP Server（`list_projects`、`get_project_overview`、`search_docs`、`read_doc`）。

### 第二期：通用资源商店闭环与管理端完善
- **目标**：打通聚合音乐 App 主题/字体/插件分发闭环，完善可视化运维体验。
- **交付物**：
  1. Asset Registry 同步引擎（Git 仓库扫描、`manifest.json` 校验、图标/预览图托管）。
  2. 资源商店公开 API（支持 `app_exclusive` / `shared` 归属隔离、SemVer 兼容过滤、搜索分页）。
  3. 桌面端更新框架适配器（按实际项目需要启用 Electron / Tauri / Sparkle）。
  4. 完善管理端：资源商店管理页、OSS 连通性测试与本地缓存 LRU 清理面板、只读 Web 文档中心。

### 第三期：运维治理与生态扩展（按需）
- **交付物**：
  1. 远程配置（Remote Config + `ETag` / `304`）及管理端 JSON 编辑器。
  2. 灰度发布（`beta` 通道 + 设备白名单）与极简崩溃日志收集面板。
  3. KTV 音效预设包、无痕浏览器指纹规则库接入；每日自动加密备份脚本上线。

---

## 6. 开发前待确认决策清单

在启动第一期编码前，建议确认以下 4 项具体环境参数（不影响核心架构设计，可先用默认值开发）：

| 编号 | 待确认项 | 影响范围 | 推荐默认方案 |
| :--- | :--- | :--- | :--- |
| Q1 | 香港服务器规格（CPU/内存/磁盘/月流量）与域名 | 缓存上限、Caddy HTTPS 配置 | 2C2G / 40GB SSD，准备主域名 `hub.yourdomain.com` |
| Q2 | 一期首选 OSS 厂商与加速域名 | `.env` 密钥配置与首选驱动联调 | 阿里云 OSS（国内快）+ Cloudflare R2（大包免流量费） |
| Q3 | 电脑端项目所用桌面框架 | 是否一期直接开启 Tauri/Electron/Sparkle 路由 | 默认先提供通用 JSON 更新接口，框架适配按项目逐一开启 |
| Q4 | 多机主力 AI 工具（Codex/Cursor/Claude Code） | MCP 传输协议优先级 | 同时实现 Streamable HTTP (`/mcp`) 与 SSE (`/mcp/sse`) 全兼容 |
