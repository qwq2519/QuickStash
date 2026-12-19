---
status: draft
updated: 2026-12-19
summary: 后端向 WebView 传数与本地媒体服务、视频缩略图/FFmpeg 方案及剪贴板能力的待调研备选草稿
---

# 草稿：运行时通信、本地媒体服务与 FFmpeg 备选方案

> 本文档属于 `99-notes/` 未定稿技术调研草稿，待方案讨论定稿后提炼写入 `03-architecture/` 与 `04-decisions/`。

## 1. 后端数据与本地媒体传递给 WebView 的方案

结合当前依赖的 `github.com/egoist/mygo@v0.11.1` 源码文档，MyGo 原生提供四类通道，建议按数据形态分层使用：

| 数据形态 | 候选通道 | 说明与实查结论（基于 `mygo v0.11.1`） |
| :--- | :--- | :--- |
| **常规结构化业务数据**（CRUD、搜索、标签筛选） | `mygo.Bind(...)` 强类型 RPC | 自动生成 `src/mygo.ts`，开发体验最好，适合 JSON 结构化调用。 |
| **长任务进度 / 批量流式结果**（目录扫描、重建、批量导入） | `mygo.Channel[T]` | MyGo 内置流式通道，带 1 MiB 内存反压，前端取消遍历会自动取消 Go `context`。 |
| **后台异步推送**（favicon/标题抓取完成、系统状态变更） | `mygo.NewEvent[T]` | 适合低频异步通知，不阻塞请求链路。 |
| **高频本地图片、缩略图与视频流** | 备选 A：`mygo.Protocol.Handle(...)` 自定义协议<br>备选 B：本地回环 HTTP（`127.0.0.1:0` + 随机 Token） | **关键限制（实查 `mygo/docs/frontend.md`）**：<br>1. 在 Windows WebView2 下，`mygo.Protocol` 自定义协议响应是**串行逐个读取**的，且单次响应超过 1 MB 后在读完前会阻塞其他自定义协议请求；视频 `Range` 也会被切分为 4 MB 片段。<br>2. 在 Linux WebKitGTK 下，自定义协议不支持 `<video>` / `<audio>` 播放。<br>3. MyGo 官方文档明确推荐：音视频及高并发本地媒体走 **`127.0.0.1:0` 本地回环 HTTP 服务**（配合每次启动随机 Token 防本机其他程序访问），可获得原生并发加载、原生 `Range` 视频拖动（`http.ServeContent`）与 HTTP 缓存能力，且读完即关文件句柄。 |

> **安全注意**：切勿把用户收藏的外部 HTML 文件直接挂在受信任的 `mygo.Protocol` 下给主窗口渲染，否则该 HTML 将获得调用全部 `mygo.Bind` 后端接口的权限；如需内置预览用户 HTML，应使用 `PageOptions.Untrusted: true` 或交由系统默认浏览器打开。

## 2. 视频封面、元数据提取与缩略图方案（无 CGO 约束下）

纯 Go 标准库可处理常见静态图（JPEG/PNG/GIF）及部分 WebP 解码，但无法直接解码 MP4/MKV 视频帧，也不擅长 HEIC/AVIF 等格式。备选路线如下：

| 方案 | 实现方式 | 优点 | 缺点 / 代价 |
| :--- | :--- | :--- | :--- |
| **方案 1：Windows 原生 Shell 缩略图与属性接口** | 通过 `purego` / `syscall` 调用 Windows `IShellItemImageFactory`（提取资源管理器同款缩略图）与 `IPropertyStore`（读取时长/宽高） | **零额外体积**；只要 Windows 资源管理器能出缩略图的格式（MP4/MKV/PDF/WebP/HEIC 等）都能覆盖；复用系统硬件/软件解码器 | 仅限 Windows；需编写少量 Win32 COM 绑定代码，冷门编码依赖系统已装解码器 |
| **方案 2：WebView 前端抽帧兜底** | 隐藏 `<video>` 加载本地媒体 URL，截取帧画到 `<canvas>` 后回传保存 | 跨平台、实现极简单、零额外二进制 | 仅支持浏览器原生能播的编码（MP4/WebM 等，不支持 MKV/部分 HEVC）；批量抽帧占用前端内存 |
| **方案 3：可选外挂系统 FFmpeg** | 默认不内置；若用户本机 PATH 有 `ffmpeg`/`ffprobe` 或在设置中指定路径则调用 | 格式通吃、抽帧时间点与画质完全可控、可精准取元数据 | 首次使用需要用户自行安装或配置路径，非完全开箱即用 |
| **方案 4：应用内嵌精简版 FFmpeg 二进制** | 在发布包/工具目录随附一份仅保留必要解封装/解码器的精简静态 `ffmpeg.exe`（或启动时按需释放，按 `exec.Command` 调用） | **开箱即用、格式通吃、行为 100% 一致**；完全不影响 Go `CGO_ENABLED=0` 交叉编译；还可顺手支持更复杂的视频转码或元数据读取 | 1. **体积膨胀**：全量 `ffmpeg.exe` 约 70~130 MB，即便深度裁剪精简版通常也在 **15~30 MB**，且需留意单文件便携体量；<br>2. **开源协议（LGPL / GPL）**：若静态链接带 x264/x265 等 GPL 组件需开源合规，商用/分发通常需严格筛选 LGPL 编译版；<br>3. **进程调度与杀毒误报**：高频批量抽帧时反复起子进程开销高于原生接口，且外部捆绑 exe 偶尔需处理 Windows Defender 信任提示 |

## 3. 其他运行时待定备忘

- **Windows 表情包/动图一键复制**：已核查 `mygo v0.11.1` 的 `transfer` 包原生支持 `transfer.FileList`（系统文件列表格式）与 `transfer.PNG`，通过 `mygo.Clipboard.Write(...)` 有望直接解决 GIF 动图复制到微信/QQ/Discord 的问题，待实机 Windows 验证。
- **前端技术选型**：UI 框架、虚拟滚动方案、状态管理待后续单独讨论定稿。
