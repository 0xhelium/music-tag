# 歌名批量下载与自动归档

TagFlow 的下载功能把一批歌名解析成具体曲目，先下载到**独立于曲库的下载工作目录**，校验、写标签后再按用户选择自动或手动归档到现有曲库。入口位于主工作台顶部的 **「下载」**，后续操作全部在独立页面 `/download` 中完成。

> 当前版本只支持歌名列表批量解析，不包含外部歌单链接解析。Provider 是独立进程，由管理员上传安装；请只下载你有权保存的内容，并遵守来源服务条款。

## 一、安装下载 Provider

TagFlow **不预装任何 Provider**。全新安装后下载页会引导你先打开右上角的 **「下载源管理」**：

1. 上传 Provider 包（ZIP）。包内包含 `manifest.json` 和当前平台可执行文件；可同时包含 Windows/Linux 的 amd64、arm64 版本。
2. 安装后点击「添加实例」，填写该 Provider 的配置（例如接口地址、代理、账号等）。
3. 保存并启用实例，`启用` 后才会出现在下载页的下载源选择框中。
4. 使用「测试连接」验证配置；停用、删除实例或卸载 Provider 包会停止对应宿主进程。

官方 `gdstudio` Provider 的源码、协议文档、打包脚本在 [`providers/gdstudio/`](../../providers/gdstudio/README.md)，需要按文档先构建 ZIP 包再上传。Provider 必须以 TagFlow 服务进程的账号权限运行，仅应安装可信来源的包。

## 二、从歌名到归档的流程

1. 在下载页粘贴歌名，例如 `天黑黑,我不难过,世界末日`。
2. 选择智能分隔（逗号、分号、换行）或仅按换行（歌名可以含逗号），确认拆分预览后点击「解析歌名」。
3. 系统为每个歌名调用当前 Provider 的搜索能力，给出候选：
   - 歌名高度匹配、无 Live/Remix/翻唱/伴奏等版本提示，且强候选都属于同一主歌手时，自动选中搜索排序最靠前的曲目。
   - 多个强候选来自不同歌手、仅有可疑版本或匹配不足时，进入「待选择」或「未找到」，不会擅自下载。
   - 待选择条目可以从候选中选定；未找到或解析失败的条目可以补充歌手等关键字后单独重新搜索。
4. 勾选已确认曲目，选择目标曲库根目录、音质、归档模板、冲突策略以及是否获取歌词、封面和自动归档。
5. 下载任务进入后台队列，由 Provider 自己执行上游限流，核心负责排队和进度更新；关闭页面或刷新不会中断后台任务。

解析与下载是两个独立阶段：解析结果会持久化，下载失败重试不会重新搜索。

## 三、下载工作目录与曲库隔离

下载页面会显示当前生效的「下载工作目录」。该目录：

- 在「设置 → 下载工作目录」中配置，留空时默认为 `<数据目录>/downloads`；
- 可由启动参数 `-downloads` 或环境变量 `TAGFLOW_DOWNLOAD_DIR` 提供初始值；
- 必须与所有曲库根目录互不重叠，否则拒绝创建新任务；
- Docker 部署建议单独挂载一个卷（例如 `/downloads`），并在设置或环境变量中指向它。

下载过程：

1. Provider 返回标准音频流，核心写入下载目录的 `.incoming` 临时子目录。
2. 校验文件头、TagLib 可读性、时长和体积后，写入标题、歌手、专辑、封面、歌词等标签，原子保存为下载目录中的普通音频文件。
3. 如果开启了「自动归档」，且标签至少有歌名和歌手：核心把文件按「所选曲库根目录 + 归档模板」移动到最终位置并建立曲库索引。
4. 如果关闭自动归档、元数据不足、目标冲突跳过或归档失败：文件停留在下载工作目录，任务条目保留「归档到曲库」操作，不占用曲库目录。

**下载中、待归类以及自动归档完成前的文件都不会进入音乐曲库目录**，Navidrome 不会扫描到下载缓存或待处理文件。只有真正归档时，文件才会出现在曲库中。

### 归档与撤销

- 最终位置由「目标曲库根目录 + 归档模板 + 曲目标签」计算。例如根目录 `D:\Music`、模板 `{album_artist}/{album}/{title}`、歌手「孙燕姿」、专辑「我要的幸福」、歌名「天黑黑」，最终文件为 `D:\Music\孙燕姿\我要的幸福\天黑黑.flac`。不存在的模板子目录会自动创建，已有目录直接复用。
- 任何情况下都不覆盖已有文件：冲突策略「自动编号」会生成 `歌名 (2).mp3`；「跳过」时文件留在下载目录并标记冲突，之后可点击「自动编号并归档」。
- 归档与人工「提交变更」共用同一把全局写盘锁，并写入提交历史和 Undo Log。
- 撤销下载归档会把文件从曲库移回下载工作目录，并移除该曲目的曲库索引，不会在曲库中留下指向外部的索引记录。文件回到下载目录后，任务条目恢复为「待归档」，可再次归档。
- 服务重启后，未完成的任务和恢复的下载目录条目会继续处理。

## 四、限流、任务与 Provider 能力

上游限流由 Provider 进程自己执行，核心不会替它绕过。官方 `gdstudio` Provider 当前使用：

- 10 秒内不超过 5 次请求；
- 60 秒内不超过 10 次请求。

429/503/521 的重试、退避、音频流刷新都在 Provider 内完成；Provider 只需向核心返回标准错误类型和等待时间。不同 Provider 的限额、音源、音质由各自实例的清单声明。

任务支持暂停（当前曲目处理完成后停止）、继续、取消和仅重试失败项。取消只停止未开始或正在处理的条目，已归档或已留在下载目录的文件不会自动删除。下载任务如果失败但有已完成的下载文件，重试会优先复用下载目录中的文件而不是重新下载。

## 五、标签与格式

音质选项与能力由 Provider 声明。官方 `gdstudio` 提供 128、192、320、740（16bit 无损）、999（24bit 无损）；实际返回音质可能低于请求音质，任务条目会记录实际值。

标题、歌手、专辑来自 Provider 搜索结果；歌词和封面按任务勾选获取，歌词可选合并中文翻译并按设置转为简体。年份、音轨号、碟号、流派不一定由上游搜索提供，模板中对应变量可能为空，现有归档规则会自动省略空片段。`{artist}`、`{album_artist}`、`{title}`、`{album}` 是下载场景下最可靠的变量。

音频格式通过文件头识别，并必须能被现有 TagLib 读取和写入；无法识别的文件以「音频格式不支持」失败，不写入下载目录或曲库。`bilibili` 返回的封装形式需要实测。

## 六、扩展新的下载接口

Provider 是独立进程，通过回环 HTTP 协议 `tagflow-provider-v1` 与核心宿主通信，通用协议、清单和宿主生命周期约定见 [Provider 技术接入规范](Provider-Integration)；官方 `gdstudio` 是实现示例，其源码和打包方式见 [`providers/gdstudio/README.md`](../../providers/gdstudio/README.md)。核心只保留 Provider 宿主、安装包管理、下载队列、名称匹配、校验、归档和回滚，不包含任何上游接口参数、响应解析或凭据。

接入一个接口格式完全不同的 Provider 时：新建独立程序实现协议 → 按平台打包并写入清单和可执行文件哈希 → 在下载源管理页上传安装 → 创建实例并配置。核心无需发版。

## 七、主要 API

所有接口都经过现有的登录会话中间件保护：

- 下载源管理：
  - `GET /api/download/providers` — 已启用实例的能力声明和当前下载工作目录；
  - `GET /api/download/provider-types` — 已安装 Provider 包；
  - `POST /api/download/provider-types/upload` — 上传 Provider 包（ZIP）；
  - `DELETE /api/download/provider-types/{pluginId}` — 卸载 Provider 包；
  - `GET/POST /api/download/provider-instances`、`PUT/DELETE /api/download/provider-instances/{id}` — 管理实例与配置；
  - `POST /api/download/provider-instances/{id}/test` — 测试连接。
- 歌名解析与下载：
  - `POST /api/download/imports` — 提交歌名列表，后台逐首搜索；
  - `GET /api/download/imports` / `GET /api/download/imports/{id}` — 列出/查看解析批次；
  - `POST /api/download/imports/{id}/items/{itemId}/select` — 选定候选；
  - `POST /api/download/imports/{id}/items/{itemId}/retry` — 用新关键字重新搜索单个条目；
  - `POST /api/download/jobs`、`GET /api/download/jobs`、`GET /api/download/jobs/{id}` — 创建和查看下载任务；
  - `POST /api/download/jobs/{id}/pause|resume|cancel|retry-failed` — 任务控制；
  - `POST /api/download/jobs/{id}/items/{itemId}/archive` — 将下载目录中的待归档文件移入曲库（可传 `conflict_policy`）。

页面通过轮询读取任务详情；服务端同时通过现有 `/api/events` 广播 `download_import_update`、`download_job_update`、`scan_update` 和 `commit_update` 事件。
