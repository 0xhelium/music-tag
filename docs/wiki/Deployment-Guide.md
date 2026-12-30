# 部署指南

TagFlow 支持两种零外部依赖的运行形态：**本地单文件二进制**与 **NAS Docker 容器**。两者使用完全相同的代码与数据结构。

---

## 一、本地运行（Windows / macOS / Linux）

### 1. 从源码编译
需要 Go 1.25+、Node.js 20+、`pnpm`（无需 C/C++ 编译器）：

```bash
pnpm --dir frontend install
pnpm --dir frontend run build
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/tagflow ./cmd/tagflow
```

Windows 可执行文件建议输出为 `.\bin\tagflow.exe`。

### 2. 启动命令
```powershell
# 启动服务、自动打开浏览器并挂载音乐目录
.\bin\tagflow.exe -open -music "D:\Music"

# 指定数据目录与调试日志级别
.\bin\tagflow.exe -addr 127.0.0.1:8787 -data "D:\TagFlowData" -log-level debug

# 仅本机单人使用、希望跳过登录时
.\bin\tagflow.exe -addr 127.0.0.1:8787 -no-auth -open
```

---

## 二、NAS Docker Compose 部署

适用于群晖（Synology）、Unraid、TrueNAS、飞牛 fnOS、极空间及任意 `amd64` / `arm64` Linux 服务器。  
Docker Hub 镜像地址：[`csrocks/music-tag`](https://hub.docker.com/r/csrocks/music-tag)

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
      # 可选：首次启动自动创建管理员账号
      # - TAGFLOW_AUTH_USER=admin
      # - TAGFLOW_AUTH_PASS=StrongPass123
      # 可选：访问海外音源（MusicBrainz/Apple/Deezer）的代理
      # - HTTP_PROXY=http://192.168.1.2:7890
      # - HTTPS_PROXY=http://192.168.1.2:7890
    volumes:
      - ./data:/data
      - ./downloads:/downloads
      - /volume1/music:/music
```

启动或更新镜像：

```bash
docker compose pull && docker compose up -d
```

### 关于 `PUID` / `PGID`
- 容器入口脚本 `docker-entrypoint.sh` 会通过 `su-exec` 切换到你指定的 `PUID:PGID` 运行 `tagflow`。
- 请确保该 UID/GID 对宿主机 `/music` 目录具备**读写权限**，否则提交落盘时会报 `IO_PERMISSION` 提示。
- `./downloads` 是独立下载工作目录，下载中的文件、待归档文件和 Provider 包都不会放进 `/music`。该目录不能与任何曲库根目录重叠；宿主机也需为其创建并授予对应 UID/GID 读写权限。
- 在 NAS 上查看当前用户 UID/GID：SSH 执行 `id`。

---

## 三、登录安全与账号初始化

- **默认开启登录保护**：保护你的曲库文件与写盘接口不被局域网/公网未授权访问。
- **首次初始化**：
  - 若未配置 `TAGFLOW_AUTH_USER` / `TAGFLOW_AUTH_PASS`，首次打开网页会引导创建管理员账号（密码至少 6 位）；
  - 创建后立即封锁 `/api/auth/setup`（重复请求返回 `403`）。
- **会话与防爆破**：
  - 密码采用 PBKDF2-SHA256（210,000 次迭代 + 随机 16 字节盐）存储；
  - 会话 Token 经 SHA-256 哈希后存入 SQLite `sessions` 表，浏览器通过 `HttpOnly` + `SameSite=Lax` Cookie 携带；
  - 同一 IP 5 分钟内连续登录失败 10 次触发 `429` 限流；
  - 在右上角用户菜单修改密码时，会自动注销其他设备的旧会话。

---

## 四、反向代理与 SSE 注意事项

如果通过 Nginx / OpenResty / Caddy 反代 TagFlow，**务必关闭 SSE 缓冲**，否则批量刮削与落盘的实时进度条会延迟：

```nginx
location / {
    proxy_pass http://127.0.0.1:8787;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;

    # 允许上传大体积无损 FLAC 专辑
    client_max_body_size 512M;

    # SSE 实时事件流必配
    proxy_buffering off;
    proxy_cache off;
    proxy_read_timeout 3600s;
}
```
