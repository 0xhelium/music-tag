# 常见问题与排查

## 一、如何查看详细运行日志？

TagFlow 提供 3 种方式查看日志：
1. **网页端实时日志台**：点击顶部栏终端图标（移动端在「操作 → 系统日志」），可按 `INFO / WARN / ERROR` 级别和关键词过滤，并一键复制。
2. **磁盘轮转日志文件**：位于 `<dataDir>/logs/tagflow.log`（超过 10MB 自动轮转为 `tagflow.log.1`）。
3. **控制台 / Docker 日志**：`docker logs -f tagflow`。需要排查详细 GET 请求或调试细节时，可设置 `TAGFLOW_LOG_LEVEL=debug` 或启动加 `-log-level debug`。

---

## 二、常见报错与解决办法

### 1. `IO_PERMISSION`（文件或目录无写权限）
- **Windows**：检查音频文件是否被勾选了「只读」属性，或正在被其他播放器占用锁定。
- **NAS Docker**：确认 `docker-compose.yml` 中的 `PUID` / `PGID` 与宿主机音乐目录的所有者一致，且卷挂载没有加 `:ro`。

### 2. `RATE_LIMIT` / `TIMEOUT`（音源限流或超时）
- 网易云 / QQ 音乐高频请求偶发风控，可点击排障卡片中的 **「切换备用源重试 (Apple / MB / QQ)」** 或直接贴入专辑链接走逃生舱。
- 海外源（MusicBrainz / Deezer / LRCLIB / Apple Music）如网络不稳定，可在右上角 **「设置」→「HTTP 代理」** 填入代理地址（如 `http://192.168.1.2:7890`）。

### 3. 忘记管理员登录密码怎么办？
如果你忘记了密码且无法登录网页，可以直接清空 SQLite 里的 `users` 和 `sessions` 表后重启，网页会重新进入首次初始化界面（**不会影响任何曲库索引和历史数据**）：

```bash
# 停止容器或程序后执行（以 /data/tagflow.db 为例）
sqlite3 /data/tagflow.db "DELETE FROM sessions; DELETE FROM users;"
```

或者临时以 `-no-auth` / `TAGFLOW_DISABLE_AUTH=1` 启动排查。

### 4. 上传音乐失败或报 413 Request Entity Too Large
TagFlow 自身后端支持大体积流式上传；如果报 `413`，通常是前置 Nginx / 反向代理默认限制了请求体大小，请在反代配置中调大 `client_max_body_size 512M;`。

### 5. 整理归档后想撤销怎么办？
点击顶部 **「提交历史」**，展开对应批次核对原文件名与原标签快照后，点击 **「撤销此批次 → 确认回滚」**，即可原样移回原路径并自动清理归档时创建的新空目录。
