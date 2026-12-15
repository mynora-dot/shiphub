---
name: shiphub-docs
description: Query project architecture, specs, and shared engineering docs from ShipHub MCP. Use whenever the user asks about project docs, design specs, APIs, changelogs, or cross-project conventions, and automatically resolve which ShipHub project applies to the current conversation.
---

# ShipHub Docs — 按项目检索与阅读文档

当你使用 `shiphub-docs` MCP 工具检索或阅读项目文档时，严格按以下步骤先锁定 `project_id`，再查文档，避免跨项目搜串。

## 第一步：确定当前对话对应的 `project_id`（按优先级）

1. **对话中显式点名**：如果用户明确提到了项目名/仓库名（例如“查 NoraMusic 的架构”或“查全局规范”）：
   - 全局规范直接使用 `project_id = "global"`。
   - 指定项目时调用 `resolve_project(hint="<用户提到的项目名>")` 锁定 `project_id`。
2. **工作区声明文件**：如果当前工作区根目录存在 `.shiphub.json`，读取其中的 `project_id` 字段。
3. **Git 仓库自动推导（最常用，零配置）**：
   - 运行 `git remote get-url origin` 获取远程地址（如 `https://github.com/owner/repo.git` 或 `git@github.com:owner/repo.git`）。
   - 调用 `resolve_project(repo="<origin_url>", hint="<当前目录名>")`，一次获取精确的 `project_id` 和文档目录树。
4. **兜底确认**：如果以上都未命中，调用 `list_projects` 列出所有已索引项目，请用户确认或按上下文选择。

## 第二步：携带 `project_id` 精准检索与分段阅读

1. **先看目录或检索**：
   - 已知项目但不知文档路径：调用 `get_project_overview(project_id)` 查看文档树（`resolve_project` 返回结果已包含文档树，无需重复调用）。
   - 按关键词查细节：调用 `search_docs(query, project_id)`，**始终传入已锁定的 `project_id`**；需要查跨项目通用规范时再额外查 `project_id="global"`。
2. **分段阅读正文**：
   - 调用 `read_doc(project_id, path, start_line, end_line)` 按需读取，避免一次性拉取超大文档。
