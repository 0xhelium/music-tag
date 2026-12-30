# TagFlow Provider 技术接入规范

**协议标识：`tagflow-provider-v1`**  
**适用对象：** 为 TagFlow 开发第三方或自建下载源 Provider 的开发者、其他宿主程序的集成方。  
**不限于：** 本规范与 `gdstudio` 无关。`gdstudio` 只是按本规范实现的一个参考 Provider。

## 1. 角色与边界

TagFlow 核心与 Provider 的职责是分开的：

| TagFlow 核心负责 | Provider 负责 |
| :--- | :--- |
| 任务队列、进度、暂停、取消、失败重试 | 上游账号、Cookie、签名、鉴权、分页 |
| 歌名匹配、候选排序、用户确认 | 搜索接口调用和结果规范化 |
| 任务调度、并发控制、超时和有限的整条重试 | 按自身上游限额在进程内自行限流和重试 |
| 下载目录、临时文件、体积限制 | 打开音频流或返回一次性流句柄 |
| 标题/歌手/专辑标签写入、封面/歌词合并 | 返回标准化歌词和封面图片 |
| 曲库校验、目录模板、冲突处理、归档、撤销 | 不直接写入 TagFlow 曲库、不操作 TagFlow 数据库 |

核心只理解本规范中的标准数据结构和 HTTP 协议，不理解任何具体音乐平台的参数、响应格式或音质数字。

## 2. 接入步骤总览

1. 用任意语言实现一个仅监听 `127.0.0.1` 的 HTTP 服务，实现第 5 节的协议。
2. 实现 `manifest.json`，声明能力、音源、音质、配置项和可执行文件。
3. 把可执行文件和各平台产物按约定目录结构打包为 ZIP。
4. 在 TagFlow 的 **下载 → 下载源管理** 上传 ZIP，安装 Provider 包。
5. 创建一个 Provider 实例，填写配置并启用。
6. 点击「测试连接」，然后在下载页选择该实例。

一个 Provider 包可以包含多个平台的程序；同一 Provider 也可以创建多个实例，例如连接两个不同账号或不同服务器。

## 3. Provider 包格式

Provider 包是 ZIP 文件，`manifest.json` 必须位于 ZIP 根目录。

```text
manifest.json
bin/
  provider-windows-amd64.exe
  provider-windows-arm64.exe
  provider-linux-amd64
  provider-linux-arm64
```

文件名和目录名由 Provider 自行决定，但必须在清单中准确声明相对路径。

### 3.1 `manifest.json`

示例：

```json
{
  "manifest_version": 1,
  "id": "example-source",
  "name": "示例音乐源",
  "version": "1.0.0",
  "protocol": "tagflow-provider-v1",
  "description": "说明这个 Provider 提供什么能力",
  "capabilities": ["search", "download", "lyrics", "artwork", "test"],
  "sources": [
    { "key": "netease", "name": "网易云音乐" }
  ],
  "qualities": [
    { "id": "320", "label": "高品质 320K", "bitrate_kbps": 320 }
  ],
  "default_quality": "320",
  "rate_rules": [
    { "window_seconds": 10, "limit": 5 }
  ],
  "config_fields": [
    {
      "key": "api_base_url",
      "label": "接口地址",
      "type": "url",
      "required": true,
      "env_allowed": true,
      "default": "https://example.com/api",
      "help": "接口域名变化时可以在这里调整"
    }
  ],
  "executables": {
    "linux/amd64": {
      "path": "bin/provider-linux-amd64",
      "sha256": "64位十六进制哈希"
    },
    "windows/amd64": {
      "path": "bin/provider-windows-amd64.exe",
      "sha256": "64位十六进制哈希",
      "args": []
    }
  }
}
```

字段约束：

| 字段 | 必填 | 说明 |
| :--- | :--- | :--- |
| `manifest_version` | 是 | 当前只能为 `1` |
| `protocol` | 是 | 必须为 `tagflow-provider-v1` |
| `id` | 是 | 2–64 位小写字母、数字、`-`、`_`，以字母或数字开头 |
| `name` / `version` | 是 | 展示名称和版本号；版本号用于安装目录 |
| `capabilities` | 是 | 必须含 `search`、`download`；可选 `lyrics`、`artwork`、`test` |
| `sources` | 是 | 至少一个逻辑音源，每项包含 `key`、`name`；key 用于请求中的 `source` |
| `qualities` | 是 | 至少一个音质选项，含 `id`、`label`，可选 `bitrate_kbps`、`lossless` |
| `default_quality` | 是 | 必须是 `qualities` 中的某个 `id` |
| `rate_rules` | 否 | 展示和说明用途的上游限流约束；**目前宿主不强制执行，Provider 必须自行执行限流** |
| `config_fields` | 否 | 用通用表单渲染的实例配置定义，见 3.2 |
| `executables` | 是 | 以 `GOOS/GOARCH` 为 key，至少包含当前服务器平台；每项必须有正确的 SHA-256 |

宿主当前按 `GOOS/GOARCH` 选择可执行文件，目标平台以 TagFlow 实际发布矩阵为准，例如 `windows/amd64`、`windows/arm64`、`linux/amd64`、`linux/arm64`。

### 3.2 配置字段 `config_fields`

每项字段：

| 字段 | 说明 |
| :--- | :--- |
| `key` | 配置键，最终作为 JSON 键传给 Provider |
| `label` | 管理界面显示的名称 |
| `type` | `text`、`url`、`password`、`number`、`boolean`、`select` |
| `required` | 是否必填 |
| `secret` | 敏感字段；TagFlow API 不回显其值，更新时空值表示保持原值 |
| `env_allowed` | 是否允许用 `env:环境变量名` 引用环境变量 |
| `default` | 默认值 |
| `placeholder` / `help` | 输入提示和说明 |
| `options` | `select` 类型的选项，每项为 `{ "value": "...", "label": "..." }` |

`env_allowed=true` 的字段，实例值写成 `env:MY_PASSWORD` 时，宿主在启动子进程前从自身环境变量中读取 `MY_PASSWORD` 并替换；引用不存在的环境变量会导致进程启动失败。所有配置键和值最终通过 `TAGFLOW_PROVIDER_CONFIG` 以 JSON 传入 Provider。

### 3.3 打包和安装限制

当前 TagFlow 宿主实施以下限制：

- ZIP 上传大小上限 256 MiB；解压后总大小上限 768 MiB；文件数上限 2000；`manifest.json` 上限 1 MiB；
- 不允许符号链接、隐藏文件（文件名以 `.` 开头）、重复文件、绝对路径、`..` 路径穿越或带盘符/冒号的路径；
- 声明的可执行文件必须在 ZIP 中存在、位于包内，并且 SHA-256 匹配；
- 当前服务器平台必须有对应可执行文件；
- 同一个 Provider `id` 只保留一份已安装版本；重新上传会替换旧版本，并停止旧版本的运行中会话；
- Provider 包安装到 TagFlow 数据目录的 `providers/` 下，不会放入曲库目录。

安装后宿主不会自动运行它；只有创建并启用实例、且确实需要搜索/取流等操作时才会启动子进程。

## 4. 进程生命周期与运行环境

宿主以一个独立的长期子进程运行 Provider 实例，通过环境变量传递会话信息：

| 环境变量 | 说明 |
| :--- | :--- |
| `TAGFLOW_PROVIDER_TOKEN` | 本次进程会话的随机令牌。Provider 必须校验每个请求的 `Authorization: Bearer <token>` |
| `TAGFLOW_PROVIDER_CONFIG` | 当前实例配置 JSON，结构对应 `config_fields` 的键 |
| `TAGFLOW_PROVIDER_WORKDIR` | 当前实例的工作目录；也是子进程的当前目录 |

进程启动约定：

1. 只监听 `127.0.0.1` 的随机端口，不要把服务暴露到 `0.0.0.0`。
2. 启动就绪后，在标准输出打印**恰好一行** JSON，并继续运行：

   ```json
   {"ready":true,"port":41234,"protocol":"tagflow-provider-v1"}
   ```

3. 标准输出除就绪行外不要打印日志；日志写标准错误。宿主只读取标准输出的首行作为就绪信息。
4. 如果 15 秒内没有收到就绪行、端口无效或协议不匹配，宿主会终止进程并报告启动失败。
5. 运行期间处理请求；收到 `POST /v1/shutdown` 后尽快退出。宿主也会在超时后强制终止。

一个实例同一时间只对应一个 Provider 进程；进程退出后，下一次请求会触发重新启动。修改实例配置、停用实例、更新或卸载包会停止现有进程。

## 5. HTTP 协议

除错误响应外，所有 JSON 请求使用 `Content-Type: application/json`，响应使用 UTF-8 JSON。所有接口都必须校验 Bearer 令牌，校验失败返回 401 和标准错误 JSON。

### 5.1 错误格式

非 2xx 响应统一为：

```json
{
  "error": {
    "kind": "rate_limited",
    "code": "RATE_LIMITED",
    "message": "上游访问频率超限",
    "retry_after_ms": 15000
  }
}
```

`kind` 取值：`rate_limited`、`temporary`、`circuit_open`、`not_found`、`unsupported`、`invalid_response`、`upstream_rejected`。`code` 用于排障，`message` 展示给用户。`retry_after_ms` 可选。

Provider 需要把自己上游的 429、503、521 等错误转换成上述类型，并在进程内完成合适的上游重试/等待。核心不会代替 Provider 重试上游请求。

### 5.2 搜索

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

候选字段：

| 字段 | 必填 | 说明 |
| :--- | :--- | :--- |
| `source` | 是 | 该 Provider 清单中声明的逻辑音源 key |
| `remote_id` | 是 | Provider 内部稳定的曲目引用，后续解析时必须原样传回 |
| `title` | 是 | 曲名 |
| `artists` | 建议 | 歌手数组 |
| `album` | 否 | 专辑名 |
| `pic_id` / `lyric_id` | 否 | 封面、歌词引用，由 Provider 后续自行解释 |
| `provider_id` | 否 | 宿主会以实例 ID 覆盖，Provider 不必填写 |

`remote_id` 或 `title` 为空的候选会被宿主丢弃。搜索结果的排序、匹配分数、Live/Remix 等版本判断和用户确认由 TagFlow 核心负责，Provider 只需按自己的相关性返回候选。

### 5.3 解析下载计划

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

`stream_token` 是 Provider 自己生成的不透明短时令牌，不应包含上游 URL、密码、Cookie 或认证查询参数。宿主会用它在下一步请求音频流。

### 5.4 获取音频流

`GET /v1/streams/{stream_token}`

成功时返回 2xx 和原始音频字节流，`Content-Type` 可为 `audio/*` 或 `application/octet-stream`。令牌应一次性使用或很短时间内有效；Provider 在进程内用上游凭据获取音频后，把字节流返回宿主。

宿主在请求前不会再次向上游解析音频地址。Provider 需要处理上游音频链接过期、重定向、临时失败：可以返回标准错误，由宿主对“解析 + 打开流”整体做有限次重试。

如果响应头发送后流中途断开，Provider 无法再发送 JSON 错误；宿主会视为下载失败并按有限的整条重试策略处理。

### 5.5 歌词

`POST /v1/lyrics`（仅当 `capabilities` 含 `lyrics` 时调用）

```json
{ "source": "netease", "lyric_id": "287749" }
```

响应：

```json
{
  "text": "[00:00.00]原文歌词",
  "translation": "[00:00.00]翻译歌词"
}
```

没有歌词时可返回 `kind=not_found`。`translation` 为空时宿主只使用原文。

### 5.6 封面

`POST /v1/artwork`（仅当 `capabilities` 含 `artwork` 时调用）

```json
{ "source": "netease", "pic_id": "109951166191897217" }
```

成功时返回 2xx 和图片原始字节，`Content-Type` 为 `image/jpeg`、`image/png` 等。宿主会再次校验图片尺寸/格式。封面不超过 12 MiB，超限会被拒绝。

### 5.7 连接测试

`POST /v1/test`（仅当 `capabilities` 含 `test` 时调用）

请求体为 `{}`。成功响应：

```json
{ "ok": true, "message": "连接成功" }
```

建议只做必要的轻量检查；任何实际网络请求都可能消耗上游配额，应在文档和实现中说明。若 Provider 未声明 `test`，宿主不会调用此接口。

### 5.8 关闭

`POST /v1/shutdown`，成功响应 `{"ok":true}` 后尽快退出。宿主在请求失败或超时后会直接终止进程。

## 6. 宿主对 Provider 结果的后续处理

- 宿主最多接受 512 MiB 的音频流；实际音频格式以文件头字节和 TagLib 可读性为准，Provider 的 `format_hint` 仅作提示。
- 宿主负责在独立下载目录中写入临时文件、写入标题/歌手/专辑/封面/歌词标签，并在自动归档开启且元数据完整时将其移动到所选曲库根目录。
- 自动归档和手动归档使用同一把全局写盘锁，不覆盖已有文件；撤销时文件从曲库移回下载目录，并删除曲库索引。
- 宿主当前不强制执行 `rate_rules`；Provider 必须自行遵守上游限流。宿主会按实例保存一个长期进程，因此进程内的限流状态可跨请求保持。

## 7. 版本、兼容与安全

- 协议以 `protocol` 字符串区分版本。修改请求/响应字段的语义、必填性或错误处理方式属于破坏性变更，必须使用新的协议标识；仅新增可选字段视为兼容变更。
- Provider 必须忽略不认识的额外请求字段；宿主当前会忽略响应中的未知字段。所有新增能力都通过 `capabilities` 声明，宿主只调用已声明能力对应的接口。
- 当前 Provider 以管理员信任的插件模型运行：子进程与 TagFlow 使用相同的操作系统账号权限。宿主目前提供独立进程、超时、安装包和可执行文件哈希校验、工作目录隔离和关闭时终止，但**没有容器或操作系统级强沙箱，也没有 CPU/内存 cgroup 硬限额**。只应安装可信的管理员来源包；如果将来向不可信用户开放上传，必须先实现强隔离。
- 上游账号、Cookie、Token、密码应只存在于 Provider 进程及其实例配置中；不得写入搜索候选、音频流令牌、日志或错误信息。
- 下载和待归档文件不应由 Provider 写入曲库；Provider 只返回字节流和标准数据。

## 8. 最小接入检查清单

- [ ] 实现仅绑定 `127.0.0.1` 的 HTTP 服务并校验 Bearer 令牌。
- [ ] 启动后向标准输出打印且只打印一行就绪 JSON。
- [ ] 实现 `/v1/search`、`/v1/resolve`、`/v1/streams/{token}`。
- [ ] 按需实现 `/v1/lyrics`、`/v1/artwork`、`/v1/test`、`/v1/shutdown`。
- [ ] 错误响应为 `{"error":{"kind","code","message"}}` 结构。
- [ ] 清单内容符合约束，目标平台可执行文件的 SHA-256 正确。
- [ ] 把 Provider 配置通过 `TAGFLOW_PROVIDER_CONFIG` 读取，并支持清单中声明的字段类型。
- [ ] 用 `env:` 引用的配置项在对应字段声明 `env_allowed=true`。
- [ ] Provider 自己实现上游限流、重试和音频链接过期处理。
- [ ] 不把上游凭据写入 URL、流令牌或日志。
- [ ] 安装后能在下载页创建并启用实例，搜索、下载、归档完整跑通。

## 9. 参考实现

按本规范实现的官方 `gdstudio` Provider 位于 [`providers/gdstudio/`](../../providers/gdstudio/README.md)。它展示了用 Go 标准库实现搜索、音频流代理、歌词、封面、连接测试、进程内限流和可执行包构建的一种方式。接入方可以完全使用其他语言实现同样的协议。
