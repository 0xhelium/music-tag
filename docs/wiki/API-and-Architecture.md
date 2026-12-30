# 系统架构与 API 参考

## 一、技术栈与设计原则

| 模块 | 实现 | 说明 |
| :--- | :--- | :--- |
| **后端运行时** | Go 1.26（`CGO_ENABLED=0`） | 零 C 依赖，单二进制跨平台编译 |
| **音频读写** | `go.senan.xyz/taglib`（wazero WASM） | 内嵌原生 TagLib 2.x，支持 FLAC/MP3/M4A/OGG/OPUS/WAV/APE 等 |
| **本地数据库** | `modernc.org/sqlite`（WAL + FTS5） | 零外部数据库，承载索引、任务队列、暂存区、回滚快照与会话 |
| **前端工作台** | React 19 + TypeScript + Tailwind CSS v4 + TanStack Virtual | 编译后通过 `go:embed` 直接内嵌进后端二进制 |
| **实时通信** | Server-Sent Events (`GET /api/events`) | 原地推送刮削进度、单曲状态、提交进度与日志流 |

---

## 二、SQLite 核心数据表

- `library_roots`：已挂载的受管音乐根目录（所有读写与上传路径严格限制在此范围内）
- `tracks` & `tracks_fts`：曲库主键索引表（前端所有交互一律传递 `track_id`，杜绝路径字符串拼接 Bug），包含 `filename_mismatch` 冲突标记与封面尺寸信息
- `staged_changes`：Git 式暂存区（保存拟写入字段、字段级勾选表、新封面 Blob 哈希、目标重命名/归档相对路径）
- `batch_jobs` & `job_items`：持久化刮削批次与单曲子任务表（含 `source_traces` 轨迹与多版本候选 `candidates_json`，刷新页面进度不丢）
- `commit_batches` & `undo_logs`：每次落盘的批次账本与修改前快照（原路径、新路径、原标签 JSON、原封面 SHA-256 Blob）
- `artists`：歌手头像缓存与导出路径记录
- `download_imports` & `download_import_items`：歌名解析批次、候选与用户选定结果（持久化，刷新不丢）
- `download_jobs` & `download_items`：下载队列、下载/校验/收件箱/归档进度、Provider 引用与本地曲目关联
- `provider_instances`：Provider 实例名称、启用状态与配置（敏感字段不回显）；Provider 包及多平台程序保存在数据目录 `providers/` 下
- `users` & `sessions`：管理员密码哈希（PBKDF2-SHA256）与持久化会话表

---

## 三、核心 REST & SSE 接口一览

除 `/api/health`、`/api/auth/status`、`/api/auth/setup`、`/api/auth/login` 外，其余 `/api/*` 均受 `HttpOnly` 会话 Cookie 保护。

### 认证与系统
- `GET /api/health` — 健康检查
- `GET /api/auth/status` / `POST /api/auth/setup` / `POST /api/auth/login` / `POST /api/auth/logout` / `POST /api/auth/change-password`
- `GET /api/events` — SSE 实时事件流（`job_update` / `item_update` / `commit_state` / `scan_update` / `commit_update` / `log`）
- `GET /api/logs?level=&q=&limit=` — 读取近期结构化系统日志
- `GET /api/settings` / `PUT /api/settings` / `GET /api/system/capabilities`

### 曲库、上传与浏览维度
- `GET /api/roots` / `POST /api/roots` / `DELETE /api/roots/{id}` / `POST /api/roots/scan`
- `GET /api/roots/{id}/dirs` — 获取指定根目录下的真实已有子目录列表（用于上传选择目标目录）
- `POST /api/upload` — 多文件音频上传（`multipart/form-data`，自动防覆盖并触发增量扫描）
- `GET /api/facets` — 获取目录树、专辑、歌手三维度聚合统计
- `GET /api/tracks?view=&dir_prefix=&album=&artist=&q=` — 多维筛选与检索曲目

### 媒体、暂存、归档与回滚
- `GET /api/tracks/{id}` / `GET /api/tracks/{id}/cover` / `POST /api/tracks/{id}/cover` / `GET /api/tracks/{id}/audio`
- `GET /api/cover-proxy?url=` — 受限音乐 CDN 白名单封面代理
- `PUT /api/tracks/{id}/stage` / `DELETE /api/tracks/{id}/stage` / `POST /api/tracks/batch-stage` / `POST /api/tracks/batch-unstage`
- `POST /api/organize/preview` / `POST /api/organize/stage` — 跨目录归档 Dry-Run 预览与暂存
- `POST /api/commit` / `GET /api/commits` / `POST /api/commits/{id}/undo` — 互斥锁保护的原子提交、历史明细与回滚

### 刮削、AI 与歌手头像
- `POST /api/jobs/scrape` / `GET /api/jobs/latest` / `POST /api/jobs/{id}/pause|resume|cancel|retry-failed`
- `POST /api/tracks/{id}/fetch-url` — 粘贴链接定向抓取逃生舱
- `POST /api/ai/test` / `POST /api/tracks/{id}/ai-analyze` — OpenAI 兼容 AI 测试与冲突研判
- `GET /api/artist?name=` / `GET /api/artist/avatar?name=` / `POST /api/artist/scrape?name=` / `POST /api/artist/avatar?name=` / `POST /api/artist/export?name=` / `POST /api/artists/batch-scrape`

### 歌名批量下载
- `GET /api/download/providers` — 已启用 Provider 实例的能力、音源、音质与当前下载工作目录
- `GET /api/download/provider-types` — 已安装 Provider 包列表（含当前平台）
- `POST /api/download/provider-types/upload` — 上传 Provider 包（ZIP，管理员安装后独立进程运行）
- `DELETE /api/download/provider-types/{pluginId}` — 卸载 Provider 包（存在实例时拒绝）
- `GET/POST /api/download/provider-instances`、`PUT/DELETE /api/download/provider-instances/{id}` — Provider 实例与配置管理
- `POST /api/download/provider-instances/{id}/test` — Provider 连接测试
- `POST /api/download/imports` / `GET /api/download/imports` / `GET /api/download/imports/{id}` — 创建和查看歌名解析批次
- `POST /api/download/imports/{id}/items/{itemId}/select` — 确认/更换候选曲目
- `POST /api/download/imports/{id}/items/{itemId}/retry` — 修改关键字并重新搜索单条
- `POST /api/download/jobs` / `GET /api/download/jobs` / `GET /api/download/jobs/{id}` — 创建和查看下载任务
- `POST /api/download/jobs/{id}/pause|resume|cancel|retry-failed` — 暂停、继续、取消与失败重试
- `POST /api/download/jobs/{id}/items/{itemId}/archive` — 将下载工作目录中的待归档文件按模板移入曲库（可覆盖冲突策略）
- 下载页位于独立路由 `/download`；下载中与待归档文件位于独立下载工作目录，不写入曲库根目录。当前仅支持歌名列表批量解析，不含外部歌单解析
