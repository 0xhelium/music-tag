# Navidrome / OpenSubsonic Provider (`tagflow-provider-v1`)

将自建 Navidrome（或任何兼容 OpenSubsonic / Subsonic 1.16.1 REST API 的音乐服务器）接入 TagFlow 下载工作台的 Provider 插件包。

## 支持能力
- **`test`**：通过 `/rest/ping.view` 验证地址与 Subsonic MD5 加盐令牌鉴权，返回服务端版本信息。
- **`search`**：通过 `/rest/search3.view` 搜索曲目，原生解析 OpenSubsonic 多艺人数组。
- **`download`**：支持 **原文件直下 (`raw`)**（优先 `/rest/download.view`，若账号未开下载权限自动回退 `/rest/stream.view?format=raw`）以及 **MP3 320K / 192K / 128K** 转码下载。
- **`lyrics`**：优先通过 OpenSubsonic `/rest/getLyricsBySongId.view` 拉取同步 LRC 歌词（含多语言翻译），自动回退 `/rest/getLyrics.view`。
- **`artwork`**：通过 `/rest/getCoverArt.view` 获取原始高清封面图。

## 构建安装 ZIP 包

在仓库根目录或本目录运行：

```powershell
pwsh -File .\providers\navidrome\build.ps1
```

构建产物位于 `dist/providers/navidrome-provider-1.0.0.zip`，内含 `windows/amd64`、`windows/arm64`、`linux/amd64`、`linux/arm64` 四个平台静态可执行文件与 SHA-256 校验清单。

## 在 TagFlow 中安装与配置

1. 打开 TagFlow → **下载 → 下载源管理** → 上传 `navidrome-provider-1.0.0.zip`。
2. 新建一个 `Navidrome / OpenSubsonic 曲库` 实例，填写：
   - **Navidrome 服务器地址**：例如 `https://music.example.com`（末尾不要加 `/rest`）
   - **用户名**：Navidrome 登录用户名
   - **密码**：Navidrome 登录密码（支持 `env:环境变量名`；密码不会写入日志或下载流令牌）
3. 启用实例并点击 **「测试连接」**，验证通过后即可在下载页选择该实例批量搜索与同步曲目。
