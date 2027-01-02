---
name: fancun-workdocs
description: 当用户需要查找、阅读、检索、浏览大纲、整理、修订、归档个人或项目工作文档（需求文档、架构方案、会议纪要、表格台账、汇报 PPT、PDF、流程图等，区别于当前代码仓库源码）时，优先通过 fancun-workdocs MCP 工具进行自动脱敏读写，不得绕过 MCP 直接访问宿主机原始文档目录。
---

# Fancun 工作文档使用规范

`fancun-workdocs` MCP 将本机 Fancun 工作文档工作台以**自动双向脱敏、目录权限隔离、覆盖前快照留痕**的方式安全暴露给 Agent。

## 一、何时优先使用本 MCP

当任务涉及以下资料时，应默认优先调用 `fancun-workdocs` MCP，而不是用 shell 或本地文件工具直接扫描宿主机文档目录：

- 工作区中的 Word（`.docx`）、Excel/CSV（`.xlsx`/`.csv`）、PPT（`.pptx`）、PDF、Markdown、TXT、HTML、Draw.io / XMind / Mermaid、以及已建 OCR 索引的图片资料；
- 需求文档、架构设计、实施方案、运维台账、验收材料、周报/汇报、会议记录、制度规范等业务与项目资料；
- 需要基于工作文档内容进行分析、总结、改写、补全或回写归档的任务。

> 仅当任务操作的是当前开发工程源码仓库时，继续使用常规代码工具。

## 二、可用工具与推荐调用链路

| 工具名 | 用途 | 关键参数 |
| --- | --- | --- |
| `docs_list_workspaces` | 列出已授权工作区、文档数及是否开启覆盖写入 | 无 |
| `docs_list_tree` | 浏览脱敏目录树与文档列表（自动过滤禁止访问目录） | `workspace_id?`, `dir_rel?`, `kind?`, `limit?` |
| `docs_search` | 全文 / 文件名 / 标签 / OCR / 拼音跨文档检索（支持用脱敏令牌检索） | `query`, `workspace_id?`, `kind?`, `limit?` |
| `docs_get_outline` | 低 Token 获取文档结构大纲、Excel 工作表名、PDF 页数与标签 | `doc_id` |
| `docs_read` | 按 `doc_id` 分段读取脱敏正文（默认每段 24,000 字符，上限 60,000） | `doc_id`, `offset?`, `limit?` |
| `docs_overwrite_file` | **整文件覆盖写入**：提交完整修订文件，Fancun 本地自动还原可逆令牌、备份快照并原子落盘 | `doc_id` 或 (`workspace_id` + `rel_path`), `source_file_path` / `upload_id` / `content` / `content_base64`, `expected_sha256?` |
| `docs_list_snapshots` | 查询覆盖前本地历史快照与行级差异（自动过滤禁止目录） | `doc_id?`, `limit?` |
| `docs_update_metadata` | 仅更新文档本地标签与摘要备注，不改动原文件 | `doc_id`, `tags?`, `note?` |

### 推荐执行步骤

1. **先定位工作区与文档**：调用 `docs_list_workspaces` 确认工作区与 `allow_overwrite` 权限；随后用 `docs_search`（优先关键词检索）或 `docs_list_tree` 定位目标 `doc_id`。
2. **先大纲后分段阅读**：对长文档、多 Sheet 表格或方案书，先调用 `docs_get_outline` 了解标题/工作表结构，再用 `docs_read` 读取正文；若返回 `has_more: true`，按 `offset` 与 `limit` 续读，切勿臆测未读内容。
3. **修订与回写（整文件覆盖模式）**：
   - `docs_overwrite_file` 接收**完整文件内容**，切勿只发送局部 diff 片段；
   - **纯文本文件**（`.md`/`.txt`/`.csv`/`.json`/`.html` 等）直接传 `content`；
   - **二进制与大文件（`.docx`/`.xlsx`/`.pptx`/`.pdf` 等，严禁内联超长 Base64）**：
     - **同机 / WSL2 优先用 `source_file_path`**：先将生成的完整文件保存到本机临时/输出目录（WSL2 请保存到 `/mnt/<盘符>/...`，Windows 端会自动映射盘符），可选附带 `expected_sha256`（64 位十六进制 SHA-256），再调用 `docs_overwrite_file`；源文件受扩展名一致、容器完整性与敏感目录隔离护栏保护；
     - **跨机 / 局域网 / WSL 内部路径用 `POST /mcp/upload` + `upload_id`**：先向 `docs_list_workspaces` 返回的 `upload_endpoint`（同鉴权 `Authorization: Bearer <token>`）以原始二进制或 `multipart/form-data` 上传文件，取得 `upload_id` 与 `sha256` 后再传给 `docs_overwrite_file`（`upload_id` + `expected_sha256`），彻底避免大段 Base64 传输截断或字节损坏；
     - `content_base64` 仅作极小二进制文件（< 24 KB）的兜底方式；
   - 写回后可通过返回的 `snapshot_id`、`payload_sha256`、`restored_tokens`、`blocked_secrets` 与 `docs_list_snapshots` 确认变更已安全留痕。
4. **仅补标签或摘要**：优先调用 `docs_update_metadata`，避免无谓覆盖原文件。

## 三、脱敏占位符与同实体词组约定

Fancun 会在返回内容与路径前自动完成全局词典、内置高危凭证规则、敏感表头整格规则及可选本地模型脱敏：

- **可逆确定性令牌**（整文件覆盖写回时 Fancun 在本地自动还原为真实明文）：
  - `⟪ORG_001⟫` 组织/客户、`⟪PERSON_001⟫` 人名、`⟪TERM_001⟫` 系统/项目代号、`⟪HOST_001⟫` 内网域名、`⟪IP_001⟫` IP 地址、`⟪PHONE_001⟫` 手机号、`⟪EMAIL_001⟫` 邮箱、`⟪ID_001⟫` 证件号。
- **同实体敏感词组**：
  - 共享同一主前缀的多个令牌（例如 `⟪ORG_001⟫`、`⟪ORG_001_001⟫`、`⟪ORG_001_002⟫`，以及响应中的 `same_entity_groups` 字段）表示**同一个实体的不同简称或全称**；
  - 分析语义时应将其理解为同一实体，**写回文档时必须原样保留各自精确令牌**，切勿擅自合并、删改编号或替换成其他写法。
- **不可逆高危密钥令牌**：
  - `⟪SECRET_001⟫` 表示口令、密码、Token、私钥、AK/SK、URL 内联凭证或密码列单元格，**严禁还原落盘**；
  - 写回文档时应原样保留该占位符或提醒用户在本地手工填充，不得猜测、反推或索要明文密码。
- **图片隐私保护**：
  - 图片类文档仅返回脱敏后的 OCR 文本，不下发原始图片二进制。

## 四、权限边界与安全红线

1. **严禁绕过 MCP 读原盘**：无论文档脱敏、目录隔离还是写权限受限，均禁止通过本地 shell、`cat`/`type`/文件系统工具去读取、搜索或修改工作文档在宿主机上的原始文件。
2. **尊重禁止访问目录**：若目录已被用户设为「禁止 AI 访问」，该目录会自动从 `docs_list_tree`、`docs_search`、`docs_list_snapshots` 中隐藏，且 `docs_read` / `docs_get_outline` / `docs_update_metadata` / `docs_overwrite_file` 会返回拒绝错误；此时直接向用户说明权限受限即可。
3. **尊重只读策略**：当目录为「只读 · 脱敏」或工作区未开启覆盖写入时，不得尝试绕过限制写盘，可直接输出修订稿文本交由用户审阅。
4. **OneDrive 云端占位文件**：若 `docs_read` 提示文件尚未同步到本地，请提示用户在 Fancun 工作文档中点击「同步到本地」后再重试。
