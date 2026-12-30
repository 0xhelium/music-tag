# TagFlow Wiki

欢迎来到 **TagFlow** 文档中心！TagFlow 是一个采用 **Go（零 CGO）+ React/TypeScript** 构建的现代化曲库清洗与音乐打标签工作台，兼顾 Windows/macOS/Linux 本地单文件使用与 NAS Docker 自托管。

## 文档导航

1. **[部署指南](Deployment-Guide)**
   - Windows / macOS / Linux 本地单文件运行
   - NAS Docker Compose 部署与 `PUID/PGID` 权限说明
   - 反向代理（Nginx / Caddy / Cloudflare Tunnel）与 SSE / HTTPS 配置
   - 登录认证、首次初始化、环境变量预置与 `-no-auth` 说明
2. **[刮削引擎、AI 研判与声学指纹](Scraping-and-AI)**
   - 华语优先多源字段级融合逻辑
   - 置信度分流（自动暂存 / 冲突待审 / 排障卡片）
   - 粘贴专辑或单曲链接「逃生舱」支持格式
   - 文件名与内嵌标签冲突检测 & 双线索交叉验证
   - DeepSeek / 通义千问 / 本地 Ollama AI 研判配置
   - 可选 `fpcalc` + AcoustID 声学指纹配置
3. **[目录整理归档与回滚安全机制](Organize-and-Safety)**
   - 按歌手 / 专辑整理归档模板变量与路径安全清洗
   - 迁移后目录树预览 & 逐首 Diff 对照
   - 零拷贝 `os.Rename` 快路径 vs 原子临时文件写入
   - 提交历史明细查看、二次确认回滚与并发互斥保护
4. **[歌手封面与播放器联动](Artist-Artwork-and-Players)**
   - 歌手头像多源刮取、本地上传与批量补全
   - 自动识别歌手目录并导出 `artist.jpg` / `folder.jpg`
   - Navidrome / Subsonic 自动增量扫描联动
5. **[歌名批量下载与自动归档](Music-Downloads)**
   - 歌名列表拆分与候选确认、后台限流队列
   - 独立下载挂载目录、手动/自动归档与撤销
   - 上传可执行 Provider 包、独立进程协议与实例配置
6. **[Provider 技术接入规范](Provider-Integration)**
   - Provider 包清单、独立进程生命周期与运行环境
   - `tagflow-provider-v1` 搜索、音频流、歌词、封面接口
   - 配置字段、错误模型、打包限制与验收清单
7. **[系统架构与 API 参考](API-and-Architecture)**
   - 目录结构与纯 Go 零 CGO 技术选型
   - SQLite WAL + FTS5 核心数据表
   - REST API 与 SSE 事件协议一览
8. **[常见问题与排查](FAQ-and-Troubleshooting)**
   - 网页实时系统日志与 `tagflow.log` 日志轮转
   - 常见错误码（`RATE_LIMIT` / `IO_PERMISSION` / `AMBIGUOUS`）处理
   - 忘记管理员密码如何重置
