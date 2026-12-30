# GD Studio Provider（`gdstudio`）

这是 TagFlow 的首个独立下载 Provider。它通过 GD Studio 音乐接口提供网易云音乐、JOOX、哔哩哔哩三个音源的搜索、音频流、歌词和封面能力。

> 通用的 Provider 协议、清单字段、进程约定、错误模型和打包限制请见 [`docs/wiki/Provider-Integration.md`](../../docs/wiki/Provider-Integration.md)。本文档主要说明 `gdstudio` 这个具体实现如何使用和构建。

本目录是一个**独立 Go 模块**，不依赖 TagFlow 的 `internal/` 代码，也不会被编译进 TagFlow 主程序。其他项目可以按照这里的协议说明和 `manifest.template.json` 自行实现客户端，或直接复用/改造本 Provider。

## 1. 目录结构

```text
providers/gdstudio/
├── go.mod                 # 独立模块 tagflow-provider-gdstudio
├── main.go                # 本机回环 HTTP 服务、令牌认证、音频流代理
├── protocol.go            # 协议数据结构与错误响应
├── upstream.go            # GD Studio 上游请求、响应解析、错误映射
├── limiter.go             # 5 次/10 秒、10 次/60 秒共享限流器
├── upstream_test.go
├── manifest.template.json # Provider 包清单模板
└── build.ps1              # 交叉编译并生成可上传的 Provider 包
```

## 2. 构建与打包

前置条件：Go 1.22+、PowerShell 7（Windows/Linux 均可运行 `pwsh`）。无需 CGO。

在仓库根目录执行：

```powershell
pwsh ./providers/gdstudio/build.ps1 -Version 1.0.0
```

脚本会：

1. 交叉编译 `windows/amd64`、`windows/arm64`、`linux/amd64`、`linux/arm64` 四个程序；
2. 计算每个程序的 SHA-256，写入生成的 `manifest.json`；
3. 把 `manifest.json` 和 `bin/` 打成 ZIP，输出到 `dist/providers/gdstudio-provider-<版本>.zip`。

在 TagFlow 的下载页面打开 **「下载源管理」**，上传这个 ZIP，安装后创建并启用一个实例即可使用。Docker 部署直接使用包内的 Linux 对应架构程序，不需要单独的 Docker 构建。

也可以手工打包，包内必须是以下结构（`manifest.json` 位于 ZIP 根目录）：

```text
manifest.json
bin/
  gdstudio-windows-amd64.exe
  gdstudio-windows-arm64.exe
  gdstudio-linux-amd64
  gdstudio-linux-arm64
```

## 3. 运行约定（宿主与 Provider 的生命周期）

TagFlow 宿主按实例配置启动程序，程序不接收命令行参数。宿主通过环境变量传入：

| 环境变量 | 说明 |
| :--- | :--- |
| `TAGFLOW_PROVIDER_TOKEN` | 本次进程会话的随机令牌，所有请求必须带 `Authorization: Bearer <token>` |
| `TAGFLOW_PROVIDER_CONFIG` | Provider 实例的配置 JSON，键名与清单 `config_fields` 对应 |
| `TAGFLOW_PROVIDER_WORKDIR` | 当前实例独立的工作目录，也是进程的当前目录 |

Provider 必须：

1. 仅监听 `127.0.0.1` 的随机端口；
2. 就绪后在标准输出打印**唯一一行** JSON，然后继续运行：

   ```json
   {"ready":true,"port":41234,"protocol":"tagflow-provider-v1"}
   ```

3. 标准输出不要再写日志，日志写标准错误（宿主不会把标准输出当日志解析）；
4. 收到 `/v1/shutdown` 后尽快退出；宿主也会在超时后终止进程；
5. 在 `config_fields` 中标记了 `env_allowed` 的字段，如果值是 `env:ENV_NAME`，宿主会在启动前解析为对应环境变量的值再传入（不会把密钥写到命令行参数）。

一个实例对应一个长期存活的 Provider 进程，因此限流状态可以在多次请求之间保持。进程异常退出后，宿主会在下一次调用时重新启动。

## 4. 协议 `tagflow-provider-v1`

除音频流和封面是二进制响应外，其余接口都使用 UTF-8 JSON。

### 4.1 错误格式

非 2xx 响应统一为：

```json
{
  "error": {
    "kind": "rate_limited",
    "code": "RATE_LIMITED",
    "message": "音乐接口访问频率超限",
    "retry_after_ms": 15000
  }
}
```

`kind` 取值：`rate_limited`、`temporary`、`circuit_open`、`not_found`、`unsupported`、`invalid_response`、`upstream_rejected`。宿主据此显示失败原因；Provider 自己负责上游重试与限流，宿主不会替它重复调用上游。

### 4.2 搜索

`POST /v1/search`

```json
{
  "source": "netease",
  "keyword": "天黑黑",
  "limit": 10,
  "page": 1
}
```

响应：

```json
{
  "candidates": [
    {
      "source": "netease",
      "remote_id": "287749",
      "title": "天黑黑",
      "artists": ["孙燕姿"],
      "album": "孙燕姿 同名专辑",
      "pic_id": "109951166191897217",
      "lyric_id": "287749"
    }
  ]
}
```

`remote_id` 的含义由 Provider 自己解释，必须是该 Provider 内稳定的曲目引用。`provider_id` 由宿主按实例 ID 填写。

### 4.3 解析音频流

`POST /v1/resolve`

```json
{
  "source": "netease",
  "remote_id": "287749",
  "quality_id": "320"
}
```

响应：

```json
{
  "stream_token": "c4f8...",
  "audio": {
    "bitrate_kbps": 320,
    "format_hint": "mp3",
    "size_bytes": 9449056
  }
}
```

`stream_token` 是 Provider 内部的一次性短时令牌，**不能包含上游 URL、密码、Cookie 或认证参数**。下载时宿主调用：

```text
GET /v1/streams/{stream_token}
```

Provider 在自己的进程内使用上游凭据获取音频，并把原始字节流返回宿主。Token 使用一次后应删除。宿主负责校验大小、格式、TagLib 可读性和写入下载目录。

### 4.4 歌词

`POST /v1/lyrics`

```json
{ "source": "netease", "lyric_id": "287749" }
```

响应：

```json
{ "text": "[00:00.00]歌词原文", "translation": "[00:00.00]translation" }
```

没有歌词时返回 `kind=not_found`。`translation` 可为空，宿主会根据用户设置决定是否合并。

### 4.5 封面

`POST /v1/artwork`

```json
{ "source": "netease", "pic_id": "109951166191897217" }
```

成功时返回 2xx 和图片原始字节（`image/jpeg` 或 `image/png` 等）。宿主会重新验证图片格式和尺寸，写入音频标签失败时作为警告处理。

### 4.6 测试连接

`POST /v1/test`，请求体 `{}`。成功响应 `{"ok":true,"message":"..."}`。本 Provider 通过一次轻量搜索验证接口和配置，因此测试会消耗上游的一次搜索配额。

### 4.7 关闭

`POST /v1/shutdown`，成功响应 `{"ok":true}`，随后退出。

## 5. Provider 包清单

完整字段参考 [`manifest.template.json`](manifest.template.json)。关键约束：

- `manifest_version` 必须为 `1`；
- `protocol` 必须为 `tagflow-provider-v1`；
- `id` 是小写字母、数字、`-`、`_`，长度 2–64；
- `capabilities` 至少包含 `search` 和 `download`，可选 `lyrics`、`artwork`、`test`；
- `sources`、`qualities` 至少各一项；`default_quality` 必须在音质列表中；
- `executables` 的 key 为 `GOOS/GOARCH`，每个可执行文件都要提供 SHA-256；
- 当前服务器平台必须有对应可执行文件，否则安装时拒绝。

`config_fields` 支持的字段类型：`text`、`url`、`password`、`number`、`boolean`、`select`。`secret=true` 的字段不会通过 TagFlow API 回显；`env_allowed=true` 允许界面里填写 `env:VAR_NAME` 引用环境变量。更新配置时，密钥字段留空表示保持原值。

## 6. 限流与上游适配

本 Provider 使用的 GD Studio 接口当前限额为：10 秒内 5 次、60 秒内 10 次（搜索、取链接、歌词、封面共享）。`limiter.go` 在 Provider 进程内统一执行这两个滑动窗口，429/503/521 的重试和退避也在本模块内完成；宿主无法替 Provider 绕过原有限额。

上游地址和可选 HTTP 代理通过实例配置提供，默认值见清单。源码在 `upstream.go`：

- `types=search` → 候选列表；
- `types=url` → 音频地址、实际码率、大小提示（然后取流返回宿主）；
- `types=lyric` → 原文和翻译歌词；
- `types=pic` → 封面地址（然后取图返回宿主）。

更换上游接口时，只需修改本 Provider 的 `upstream.go` 或新建另一个 Provider 模块，不需要修改 TagFlow 核心。

## 7. 给其他项目接入

只要其他项目实现本文件的进程约定和 HTTP 协议，就可以使用相同的 Provider 包；不需要是 Go 项目：

1. 用目标语言启动一个仅绑定 `127.0.0.1` 的 HTTP 服务；
2. 从环境变量读取令牌和 JSON 配置；
3. 实现搜索、解析下载计划、一次性音频流、歌词、封面和健康/测试端点；
4. 在标准输出打印就绪 JSON；
5. 按当前操作系统/架构交叉编译，把哈希写入清单；
6. 打包为 ZIP，在支持该协议的宿主中安装并创建实例。

协议版本变更时必须增加新的 `protocol` 标识；不要复用 `tagflow-provider-v1` 改变已有字段语义。对需要登录或 Cookie 的音乐服务，所有凭据和认证逻辑应留在 Provider 进程内，音频流令牌只作为宿主和 Provider 之间的短期句柄。

## 8. 运行测试

```bash
cd providers/gdstudio
go test ./...
```

测试覆盖上游响应到协议模型的转换、歌词/封面取流以及共享限流窗口。涉及真实第三方 API 的请求请遵守其条款与频率限制。
