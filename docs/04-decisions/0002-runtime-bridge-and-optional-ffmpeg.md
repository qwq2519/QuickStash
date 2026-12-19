---
status: accepted
date: 2026-12-19
summary: 确定采用 MyGo 原生绑定 + 本地回环 HTTP 服务承载媒体流（拒绝自定义协议全量承接与 gRPC 替代），并采用启动探测外部可选 FFmpeg 替代内嵌二进制
---

# ADR-0002：前后端通信与可选 FFmpeg 架构选型

## 背景
QuickStash 基于 `MyGo + WebView` 构建，既需要低延迟传输结构化业务数据、长任务扫描进度，又需要在虚拟滚动图库中并发加载数十张缩略图并支持 HTML5 视频拖动预览；同时在 `CGO_ENABLED=0` 约束下，纯 Go 无法原生解码复杂视频格式以提取封面和时长。

## 备选方案

### 一、后端数据与本地媒体传递给 WebView 的方案
1. **分层组合：`mygo.Bind` + `mygo.Channel` + `mygo.NewEvent` + 本地回环 HTTP（`127.0.0.1:0` + 随机 Token）（本决策采用）**
   - 优点：结构化接口复用 MyGo 自动生成的 TypeScript 强类型绑定，零额外协议层维护成本；本地图片/缩略图/视频直接走浏览器原生 HTTP 并发连接、原生缓存与 `Range` 分片拖动，JS 堆零大字节拷贝。
   - 缺点：需要维护一个极简的本地 HTTP Server 与随机会话 Token 校验（约几十行 Go 代码）。
2. **全部本地图片与视频走 `mygo.Protocol.Handle(...)` 自定义协议**
   - 淘汰理由（经核查 `mygo@v0.11.1` 源码文档 `docs/frontend.md`）：Windows WebView2 对自定义协议响应是**串行逐个读取**的，且大响应超过 1 MB 会阻塞其他自定义协议响应，无法满足图库一屏几十张图高并发加载；同时 Linux WebKitGTK 下自定义协议不支持 `<video>` 播放。
3. **用 gRPC / gRPC-Web 替代本地 HTTP（及业务 RPC）**
   - 淘汰理由：
     - **WebView 原生不支持标准 gRPC**：必须引入 gRPC-Web / Connect-RPC 适配层、`.proto` 代码生成链及额外依赖体积；
     - **破坏浏览器零拷贝媒体管线**：`<img src>` 与 `<video src>` 无法直接消费 gRPC 流，前端必须把二进制块读入 JS `Uint8Array` 再转 `Blob` + `ObjectURL`（并手动释放防泄漏），大视频拖动还需自研 MSE 分片灌流，在虚拟滚动图库中内存占用与 GC 抖动远高于本地 HTTP；
     - **与 MyGo 能力重复**：桌面单机场景下，`mygo.Bind` + `mygo.Channel` 已提供进程内强类型 RPC 与流式推送，无需引入跨网络微服务协议栈。
4. **通过 RPC 返回 Base64 图片字符串**
   - 淘汰理由：体积膨胀约 33%，JSON 编解码与内存拷贝开销大，无法利用浏览器原生图片缓存，虚拟滚动场景容易卡顿。

### 二、视频封面提取与冷门格式解码方案
1. **启动扫描运行目录 / PATH 的可选外部 FFmpeg + 按能力开关功能（本决策采用）**
   - 优点：跨平台一致（Windows / Linux / macOS 均统一调用）；主程序保持极小体积且零 CGO 依赖；无 FFmpeg 时软件所有非视频抽帧功能完全正常，用户按需下载精简静态版放入运行目录即可自动激活完整视频能力；避免单 exe 捆绑带来的体积暴涨、杀毒误报及许可证打包顾虑。
   - 缺点：首次使用视频抽帧功能需要用户手动下载并放入 `ffmpeg`（或已安装至系统 PATH）。
2. **将 FFmpeg 静态二进制硬内嵌进 `QuickStash.exe`**
   - 淘汰理由：全量静态版约 70~130 MB、精简版约 15~30 MB，显著违背轻巧便携主程序目标；每次构建和启动释放成本高，且涉及静态分发 GPL/LGPL 许可证合规负担。
3. **仅依赖 Windows 原生 Shell 缩略图接口（`IShellItemImageFactory` / `IPropertyStore`）**
   - 淘汰理由：仅限 Windows 平台，不利于跨平台统一维护；需要编写和维护 Win32 COM 底层绑定，且对冷门视频编码仍受制于系统已装解码器。
4. **仅依赖 WebView 前端 `<video>` + `<canvas>` 抽帧**
   - 淘汰理由：仅覆盖浏览器原生支持的编码（不支持 MKV、部分 HEVC 等），批量抽帧消耗浏览器进程内存。

## 最终决定
1. 后端与 WebView 采用 **`mygo.Bind`（业务 CRUD）+ `mygo.Channel`（长任务流式进度）+ `mygo.NewEvent`（异步通知）+ `127.0.0.1:0` 本地回环 HTTP（媒体/缩略图/视频 Range）** 四层方案。
2. 视频抽帧与深度元数据提取采用 **启动扫描运行目录/配置/`PATH` 的可选外部 FFmpeg 能力开关机制**，提供跨平台精简静态版下载指引，缺省优雅降级。

## 已知代价与影响
- 若未来 QuickStash 演进为跨设备 C/S 服务端架构（如独立守护进程供多端远程直连），可届时再评估引入 Connect-RPC / gRPC 作为网络 API 层，与当前桌面本地架构不冲突。
- 相关正式文档：[运行时通信与媒体服务架构](../03-architecture/runtime-and-media-bridge.md)
