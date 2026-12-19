---
status: active
updated: 2026-12-19
summary: 后端与 WebView 四层通信机制、本地回环媒体服务、可选 FFmpeg 启动探测与功能分级规范
---

# 运行时通信与媒体服务架构

> 方案选型对比与淘汰理由（含 `mygo.Protocol`、gRPC 及内嵌 FFmpeg 权衡）见 [ADR-0002：前后端通信与可选 FFmpeg 架构选型](../04-decisions/0002-runtime-bridge-and-optional-ffmpeg.md)。

## 1. 后端与 WebView 分层通信架构

结合 `github.com/egoist/mygo`（当前锁定 `v0.11.1`）原生能力，后端与 WebView 之间按数据形态采用 **四层分离通道**：

| 数据形态 | 采用机制 | 典型场景 | 关键约束 |
| :--- | :--- | :--- | :--- |
| **结构化业务读写** | `mygo.Bind(...)` 强类型 RPC | 站点/网页 CRUD、标签筛选、搜索查询、配置读写 | 修改绑定方法后通过 `bun run generate` 同步 `src/mygo.ts`；不用于传输大文件或 Base64 图片。 |
| **长任务进度与流式输出** | `mygo.Channel[T]` | 外部媒体目录增量扫描、轻指纹重建进度、孤儿附件扫描、批量导入 | 内置 1 MiB 内存反压；前端中断遍历自动取消后端 `context`。 |
| **低频后台异步通知** | `mygo.NewEvent[T]` | 后台异步抓取网页标题/favicon 完成通知、FFmpeg 可用状态变更 | 单向推送，不阻塞主查询链路。 |
| **本地图片、缩略图与视频流** | 本地回环 HTTP 服务（`127.0.0.1:0`） | 图库虚拟滚动缩略图、全屏看图、GIF 播放、HTML5 视频 QuickLook 预览 | 见下方第 2 节规范；不走 `mygo.Protocol` 也不走 gRPC。 |

## 2. 本地回环媒体服务规范

后端启动时在纯 Go 侧启动一个轻量 HTTP 服务（`net.Listen("tcp", "127.0.0.1:0")` 自动分配空闲端口），通过 `mygo.Bind` 把当前会话的基础地址下发给前端：

- **访问隔离**：每次应用启动生成高熵随机 Token 拼入 URL 路径前缀（如 `http://127.0.0.1:<port>/<session_token>/...`），拒绝未携带合法 Token 或跨源非法路径访问，防止本机其他进程探测或读取本地文件。
- **零拷贝流式与 Range 支持**：媒体与视频文件统一经由 `http.ServeContent` 输出，原生支持 `206 Partial Content` 分片拖动进度条与浏览器并发拉图；缩略图目录（`cache/`）附加长期 `Cache-Control` 缓存头，最大化复用 WebView 缓存。
- **即用即关文件句柄**：每次 HTTP 请求读取完媒体字节后立即关闭系统文件句柄，严格遵守“不锁 Windows 外部文件夹”红线。
- **不可信 HTML 安全边界**：切勿通过受信任的 `mygo.Protocol` 直接渲染用户收藏的第三方 HTML 文件（否则该页面会获得调用全部 `mygo.Bind` 后端接口的权限）。用户收藏的 HTML 文件默认交由系统浏览器打开，或后续仅在 `PageOptions.Untrusted: true` 沙箱页面中预览。

## 3. 可选外部 FFmpeg 启动探测与功能分级

为保持 `QuickStash` 主程序轻量便携且零 CGO 依赖，**不将 FFmpeg 二进制硬编码内嵌进主可执行文件**，而是采用“**启动探测 + 按能力开关功能**”模式。

### 3.1 启动扫描与热检测顺序
应用启动时按以下优先级自动探测 `ffmpeg`（以及同目录可选的 `ffprobe`），同时在设置页提供“重新检测”按钮（用户放入后无需重启即可生效）：
1. `config.toml` 中用户显式指定的自定义路径；
2. 应用可执行文件所在运行目录及旁路工具目录（如 `./ffmpeg(.exe)`、`./tools/ffmpeg(.exe)`）；
3. 便携数据目录工具路径（`QuickStashData/tools/ffmpeg(.exe)`）；
4. 系统环境变量 `PATH`。

> 探测成功后执行一次轻量版本校验（`ffmpeg -version`）缓存能力状态，日常运行零常驻后台进程；仅在视口滚入新视频或显式提取元数据时按需短时调用并立即退出。

### 3.2 功能分级降级矩阵

| 能力模块 | 未检测到 FFmpeg（默认轻量模式） | 检测到 FFmpeg（完整媒体模式） |
| :--- | :--- | :--- |
| 网站/网页/纯文件附件、多标签与全文检索 | 完全可用 | 完全可用 |
| 静态图片（JPG/PNG/GIF/WebP）缩略图与内置看图 | 完全可用（纯 Go 处理） | 完全可用 |
| 视频 QuickLook 预览（MP4/WebM 等原生编码）与外部播放器调用 | 完全可用 | 完全可用 |
| 视频自动抽帧生成封面缩略图（含 MKV/TS/FLV 等全格式） | 关闭（列表显示视频占位图标，设置页提示可选安装） | **自动启用**（懒生成并缓存到 `cache/`） |
| 视频时长/分辨率/编码元数据深度提取 | 降级跳过（不影响入库与检索） | **自动启用**（优先 `ffprobe`，仅存在 `ffmpeg` 时做兜底解析） |

### 3.3 推荐跨平台精简静态版 FFmpeg 下载源
程序设置页与用户文档可提供以下官方认可的社区静态构建下载入口（解压后将 `ffmpeg` / `ffprobe` 放入程序运行目录或 `tools/` 即可）：

- **官方下载总入口**：`https://ffmpeg.org/download.html`
- **Windows（推荐精简版）**：
  - `gyan.dev` Essentials 构建（轻量够用，含常用解码器）：`https://www.gyan.dev/ffmpeg/builds/`（下载 `ffmpeg-release-essentials.zip` / `.7z`，或使用 `winget install "FFmpeg (Essentials Build)"`）
  - `BtbN/FFmpeg-Builds` GitHub Releases（同时提供 Windows/Linux 的 LGPL 静态包）：`https://github.com/BtbN/FFmpeg-Builds/releases`
- **Linux（x86_64 / ARM64 静态包）**：
  - `BtbN/FFmpeg-Builds`：`https://github.com/BtbN/FFmpeg-Builds/releases`
  - `johnvansickle.com` 静态发布：`https://johnvansickle.com/ffmpeg/`
- **macOS（Apple Silicon ARM64 / Intel 静态包）**：
  - Martin Riedl 静态构建（原生支持 Apple Silicon ARM64）：`https://ffmpeg.martin-riedl.de/`
  - `evermeet.cx`（Intel / Rosetta 2）：`https://evermeet.cx/ffmpeg/`

## 4. 系统剪贴板与原生桌面能力
- **表情包 / 图片一键复制**：优先复用 `mygo.Clipboard.Write(...)` 配合 `transfer.FileList`（系统文件列表格式，兼容微信/QQ/Discord 粘贴动图 GIF）与 `transfer.PNG`，具体各聊天软件粘贴兼容性在 Windows 实机验收阶段确认。
- **前端技术栈与状态边界**：见 [前端架构与技术选型](./frontend-architecture.md)。
