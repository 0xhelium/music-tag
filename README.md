# TagFlow · 现代化曲库清洗与音乐打标签工作台

<p align="center">
  <strong>纯 Go 零 CGO 单文件二进制 · 内嵌 TagLib WASM + SQLite FTS5 + React 19 / TypeScript 工作台</strong><br/>
  本地桌面双击即用 &nbsp;·&nbsp; NAS Docker 自托管 &nbsp;·&nbsp; 华语优先多源融合 &nbsp;·&nbsp; 原地进度 &nbsp;·&nbsp; 原子落盘 &nbsp;·&nbsp; 一键回滚
</p>

---

## 为什么做 TagFlow？

传统的自托管音乐打标签工具常有几个让人崩溃的痛点：点完刮削后界面黑盒无反馈、出错只能翻堆栈日志、批处理直接改盘弄乱目录无法撤销、界面塞满播放器功能反而难用。

**TagFlow** 专注做好一件事——**把杂乱音频安全、高效地洗成标准曲库**（听歌交给 Navidrome / Jellyfin / Plex / Emby）：

- **原地实时进度（SSE）+ 结构化排障**：无需切页面找进度，表格行内状态、顶部常驻任务胶囊、可展开实时流三处同步；失败项清晰列出每个音源的查询轨迹（Source Trace）、中文原因与一键换备用源重试。
- **Git 式安全落盘**：所有刮削、手动编辑、批量修改、目录归档都先进入 **ChangeSet（暂存区）**，支持逐字段勾选 Diff、30 秒波形试听核对；确认后再原子落盘并记录 **Undo Log**，在「提交历史」里看清每首歌明细后二次确认回滚。
- **华语优先多源字段级融合 + URL 逃生舱**：内置 **网易云音乐**（华语主力 + 原文/翻译双语 LRC 歌词）、**Apple Music**（1200×1200 高清封面）、**MusicBrainz**（原版专辑/年份）、**QQ音乐**、**LRCLIB**；冷门歌/OST 直接贴专辑或单曲链接定向抓取。
- **文件名/标签冲突检测 + AI 研判 + 可选声学指纹**：自动捞出文件名与内嵌标签不一致的曲目，刮削时启用双线索交叉验证；支持接入 OpenAI 兼容 AI（**DeepSeek / 通义千问 / 本地 Ollama**）仲裁脏名与冲突，以及可选 `fpcalc` + AcoustID 声学指纹听歌识曲。
- **按歌手 / 专辑整理归档（含迁移后目录树预览 + 零拷贝移动）**：支持在弹窗内实时预览**迁移后的虚拟文件夹树**与逐首路径 Diff；纯目录整理/重命名自动走同盘零拷贝 `os.Rename`，百首无损秒级完成，并同步迁移同名 `.lrc`、清理空目录且支持完整回滚。
- **歌名批量下载、Provider 插件与自动归档**：独立「下载」页面支持粘贴歌名列表，逐首搜索匹配并回显候选；下载中及待归档文件只写入独立下载挂载目录，不污染曲库。下载源为可上传的可执行 Provider 包，经回环协议在独立进程运行，不预装任何 Provider；官方 `gdstudio` 包位于 `providers/gdstudio/`。开启自动归档后校验、写入标签并原子移入曲库，默认不覆盖已有文件并复用同一提交锁与回滚历史。
- **四维度曲库浏览 & 歌手封面管理**：支持按 **智能视图（含缺封面 / 低画质封面 / 缺歌词 / 名标冲突）**、**可折叠目录树**、**专辑**、**歌手** 四维度浏览；内置歌手头像刮取（网易云 + Deezer）、本地上传与一键导出 `artist.jpg` / `folder.jpg` 适配 Navidrome / Jellyfin。
- **双端与移动端友好**：内置登录认证（PBKDF2-SHA256 + `HttpOnly` 会话 + 防爆破限流）、拖拽上传音乐到指定已有目录、浅色 / 深色 / 跟随系统主题、手机端自适应三栏切换、结构化日志轮转与网页实时系统日志台。

---

## 快速开始

### 方式一：NAS Docker Compose 部署（推荐，支持 `amd64` + `arm64`）

Docker Hub 镜像：[`csrocks/music-tag`](https://hub.docker.com/r/csrocks/music-tag)

直接创建 `docker-compose.yml`（将 `/path/to/your/music` 改为你的 NAS 音乐目录）：

```yaml
services:
  tagflow:
    image: csrocks/music-tag:latest
    container_name: tagflow
    restart: unless-stopped
    ports:
      - "8787:8787"
    environment:
      - PUID=1000
      - PGID=1000
      - TZ=Asia/Shanghai
      - TAGFLOW_ADDR=:8787
      - TAGFLOW_DATA_DIR=/data
      - TAGFLOW_MUSIC_DIRS=/music
      - TAGFLOW_DOWNLOAD_DIR=/downloads
      - TAGFLOW_LOG_LEVEL=info
      # 可选：首次启动预置管理员账号（留空则在网页首次访问时创建）
      # - TAGFLOW_AUTH_USER=admin
      # - TAGFLOW_AUTH_PASS=your-strong-password
    volumes:
      - ./data:/data
      - ./downloads:/downloads
      - /path/to/your/music:/music
```

启动服务：

```bash
docker compose up -d
```

> 如需自行修改源码本地构建镜像，将 `image:` 替换为 `build: .` 后执行 `docker compose up -d --build` 即可。

浏览器访问 `http://<NAS-IP>:8787` 即可初始化管理员账号并开始使用。

---

### 方式二：本地源码构建单文件运行（Windows / macOS / Linux）

前置依赖：Go 1.25+、Node.js 20+、`pnpm`（**零 CGO，无需 GCC/MSVC**）。

```bash
# 1. 构建前端并内嵌到 internal/webui/dist
pnpm --dir frontend install
pnpm --dir frontend run build

# 2. 编译纯 Go 单可执行文件
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/tagflow ./cmd/tagflow
```

Windows PowerShell 示例：

```powershell
pnpm --dir frontend install
pnpm --dir frontend run build
go build -trimpath -ldflags="-s -w" -o .\bin\tagflow.exe .\cmd\tagflow

# 启动并自动打开浏览器
.\bin\tagflow.exe -open -music "D:\Music"
```

> 首次体验若暂未指向真实曲库，可在界面点击 **「加载示例音频体验」**，一键生成 4 首可试听测试音频体验完整刮削、Diff、归档与回滚流程。

---

## 启动参数与环境变量

| CLI 参数 | 环境变量 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `-addr` | `TAGFLOW_ADDR` | `:8787` | HTTP 监听地址 |
| `-data` | `TAGFLOW_DATA_DIR` | `./data` 或 `.tagflow-data` | SQLite 索引、Undo 快照、封面缓存与日志目录 |
| `-music` | `TAGFLOW_MUSIC_DIRS` | 空 | 启动时自动注册并扫描的音乐目录（环境变量多目录用系统路径分隔符分隔） |
| `-downloads` | `TAGFLOW_DOWNLOAD_DIR` | `<数据目录>/downloads` | 独立下载工作目录；下载中、待归档文件只写入这里，不能与曲库根目录重叠 |
| `-open` | `TAGFLOW_OPEN_BROWSER` | `false` (`1` 开启) | 启动后自动打开本机浏览器 |
| `-no-auth` | `TAGFLOW_DISABLE_AUTH` | `false` (`1` 关闭) | 关闭登录验证（仅限受信任的纯本机单人使用） |
| — | `TAGFLOW_AUTH_USER` / `TAGFLOW_AUTH_PASS` | 空 | 首次启动预置管理员用户名与密码（密码 ≥ 6 位） |
| `-log-level` | `TAGFLOW_LOG_LEVEL` | `info` | 日志级别：`debug` / `info` / `warn` / `error` |
| `-workers` | — | `3` | 批量刮削并发 Worker 数 |

---

## 常用快捷键

| 快捷键 | 功能 |
| :--- | :--- |
| `J` / `↓` | 下一首曲目 |
| `K` / `↑` | 上一首曲目 |
| `Space` | 播放 / 暂停当前曲目波形试听 |
| `/` | 聚焦顶部搜索框（支持 `artist:周杰伦`、`album:...`、`missing:lyrics`、`missing:cover`、`status:failed`） |

---

## 支持的音频格式

基于 `go.senan.xyz/taglib`（TagLib WebAssembly 纯 Go 运行时），原生支持读写标签与内嵌封面：

`FLAC` · `MP3 (ID3v2.3/v2.4)` · `M4A / MP4` · `OGG` · `OPUS` · `WAV` · `AIFF` · `WV` · `APE` · `WMA`

---

## 详细文档（Wiki）

完整文档已同步收录在 [GitHub Wiki](https://github.com/0xhelium/music-tag/wiki) 与仓库 [`docs/wiki/`](./docs/wiki/) 目录：

- [Wiki 首页](./docs/wiki/Home.md)
- [部署指南（本地 / NAS Docker / 反向代理 / 登录安全）](./docs/wiki/Deployment-Guide.md)
- [刮削引擎、冲突检测、AI 研判与声学指纹](./docs/wiki/Scraping-and-AI.md)
- [目录整理归档、零拷贝移动与回滚安全机制](./docs/wiki/Organize-and-Safety.md)
- [歌手封面管理与 Navidrome / Jellyfin 联动](./docs/wiki/Artist-Artwork-and-Players.md)
- [系统架构、数据模型与 API 参考](./docs/wiki/API-and-Architecture.md)
- [歌名批量下载与自动归档](./docs/wiki/Music-Downloads.md)
- [gdstudio 独立 Provider 与接入协议](./providers/gdstudio/README.md)
- [Provider 技术接入规范（通用协议与打包）](./docs/wiki/Provider-Integration.md)
- [常见问题与日志排查](./docs/wiki/FAQ-and-Troubleshooting.md)

---

## 架构概览

```text
cmd/tagflow/          CLI 入口、启动器与信号优雅退出
internal/
├── api/              REST API、SSE 推送、鉴权中间件、上传、归档预览、AI 与歌手接口
├── download/         下载内核、Provider 宿主/协议/安装包管理、名称匹配、归档与撤销
├── config/           运行配置与环境变量解析
├── jobs/             持久化批量刮削任务调度器（并发/暂停/超时熔断/SSE 广播）
├── logger/           结构化 slog 日志（stdout + 10MB 轮转文件 + 内存环形缓冲）
├── model/            领域模型定义
├── scanner/          增量文件扫描与文件名/标签冲突检测
├── scraper/          多源融合引擎（网易云/Apple/MB/QQ/LRCLIB/Deezer/AI/AcoustID）
├── store/            纯 Go SQLite (WAL + FTS5) 曲库、暂存、任务、回滚与认证存储
├── tagger/           TagLib WASM 原子标签写入、零拷贝归档移动与空目录清理
└── webui/            go:embed 内嵌 React 生产构建产物
frontend/             React 19 + TypeScript + Vite + Tailwind CSS v4 + TanStack Virtual
providers/gdstudio/   独立 gdstudio Provider 模块、协议说明与打包脚本（不编译进主程序）
```

---

## 开发与测试

```bash
# 运行后端全量单元测试与端到端集成测试
go test -v ./...
go vet ./...

# 前端开发模式（自动代理 /api 到 127.0.0.1:8787）
go run ./cmd/tagflow -addr 127.0.0.1:8787
pnpm --dir frontend dev

# 独立 gdstudio Provider 测试与打包
cd providers/gdstudio
go test ./...
pwsh ./build.ps1 -Version 1.0.0
```

## License

MIT
