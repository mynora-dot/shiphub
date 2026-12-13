# ShipHub — 个人应用分发与研发中台（Personal App Hub）

部署于单台香港服务器的**极简单体、声明式配置与可视化管理并存、多驱动 OSS 分流、多项目隔离**的个人应用分发与研发中台。

## 核心能力
- **统一应用更新中心**：公/私有 GitHub Release 自动同步、短效 HMAC 签名下载代理、多端多通道匹配、支持 Tauri / Electron / Sparkle 协议适配。
- **多驱动 OSS 智能分流**：统一存储抽象层（HK 本地缓存 / 阿里云 OSS / Cloudflare R2 / 腾讯云 COS / S3），支持「应用级绑定 + 体积阈值（默认 20MB）兜底」双层分流与 302 签名直链，保护服务器带宽。
- **通用资源与扩展商店（Asset Registry）**：支持「应用独有 (`app_exclusive`)」与「跨应用共享 (`shared`)」归属隔离，统一管理主题、字体库、电脑插件与规则/音效包，内置图标预览与 SemVer 版本兼容性过滤。
- **多机开发与 AI 文档中心（Remote MCP）**：自动聚合多项目 GitHub 仓库 Markdown 文档构建 SQLite FTS5 全文索引，暴露远程 MCP Server（Streamable HTTP + SSE），供多台开发机上的 AI 编程工具跨项目检索与直读。

## 设计文档索引
- **完整产品需求文档（PRD）**：[docs/PRODUCT_SPEC.md](docs/PRODUCT_SPEC.md)
  - 包含产品愿景、角色场景、首批接入项目矩阵、7 大模块完整功能需求与验收标准、非功能安全底线及三期路线图。
- **详细开发设计文档（TDD）**：[docs/TECH_DESIGN.md](docs/TECH_DESIGN.md)
  - 包含系统架构与核心时序图、Go 工程目录结构、`apps.yaml` 与 `.env` 配置热重载机制、SQLite (WAL + FTS5) 完整 DDL、多驱动 OSS 与短效代理核心算法、远程 MCP Server 协议与 Tools 定义、完整 RESTful API 契约、Caddy/Docker 部署与 SQLite 在线热备方案。
