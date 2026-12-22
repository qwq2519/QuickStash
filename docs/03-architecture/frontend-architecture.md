---
status: active
updated: 2026-12-22
summary: QuickStash 前端技术栈、多主题扁平骨架、融合顶栏、状态边界与虚拟滚动工程约束
---

# 前端架构与技术选型

> 视觉基调与核心交互见 [信息架构与核心交互设计](../02-design/information-architecture.md)；前后端通信与本地媒体服务见 [运行时通信与媒体服务架构](./runtime-and-media-bridge.md)。

## 1. 核心技术栈（定稿）

面向纯客户端离线单页应用（CSR SPA，经 Vite 构建后由 MyGo 嵌入可执行文件），结合当前仓库 `Vite 8 + TypeScript 7 + Bun` 环境，确定以下轻量高效技术栈：

| 层级 | 选型 | 选型理由 |
| :--- | :--- | :--- |
| **UI 框架** | **React 19 + TypeScript** | 纯 `.tsx` 零额外模板编译器，适配 Vite 8 + TypeScript 7 最稳；桌面端复杂交互组件与虚拟滚动生态最成熟。 |
| **样式方案** | **Tailwind CSS v4** | 零运行时开销、按需生成、极易构建高信息密度的紧凑桌面布局与浅色/深色主题。 |
| **基础交互组件** | **无样式无障碍原语（Radix UI / Base UI）+ 按需拷贝式 shadcn 风格组件** | 仅按需引入弹窗、右键菜单、下拉多选、Tooltip、命令面板等交互能力，不引入厚重的中后台 UI 全家桶，便于塑造原生桌面小软件质感。 |
| **图标库** | **Lucide React**（轻量线性图标） | 线条克制统一、支持按需 Tree-Shaking，契合极简桌面工具风格。 |
| **虚拟滚动** | **`@tanstack/react-virtual`** | 轻量无多余依赖，支持 MVP 2 数万张本地图片/表情包的等高网格与动态高度瀑布流渲染。 |
| **前端状态管理** | **Zustand** | 极简轻量，仅管理界面交互状态（当前筛选标签、关键词、选中项、视图模式、弹窗/灯箱状态），避免重型状态模板代码。 |

## 2. 前后端职责与状态边界

- **单一数据真相在 Go + SQLite**：前端不维护长期业务持久化缓存，不依赖 `localStorage` / `IndexedDB` 存核心数据（避免 `mygo dev` 与打包后 origin 不同导致状态割裂）。
- **严格走自动生成的类型绑定**：所有业务读写通过 `src/mygo.ts` 调用后端 `mygo.Bind(...)` 方法；长任务进度订阅 `mygo.Channel[T]`；异步通知监听 `mygo.NewEvent[T]`。
- **媒体资源直连本地回环 HTTP**：前端启动初始化时从 Go 获取当前会话的 `mediaBaseURL`（含随机 Token），图片、缩略图、GIF 与视频预览直接通过 `<img src>` / `<video src>` 加载，充分利用 WebView 原生并发、缓存与 `Range` 拖动能力。

## 3. 建议的前端目录分层（MVP 1 起步）

```text
src/
├── main.tsx               # 应用入口
├── App.tsx                # 顶层桌面三栏/主布局壳
├── mygo.ts                # `bun run generate` 自动生成的 Go 绑定（勿手改）
├── styles/                # Tailwind 入口与语义化浅/深色主题变量
├── stores/                # Zustand 轻量 UI 状态（筛选条件、视图切换、选区、弹窗）
├── services/              # 对 src/mygo.ts 与本地媒体 URL 的薄封装
├── components/            # 通用基础桌面 UI 组件（弹窗、右键菜单、标签胶囊、输入框等）
└── features/              # 按业务域划分的页面与交互模块（sites/pages、tags、media、settings）
```

## 4. 视觉骨架、多主题与桌面体验工程红线

- **多主题与扁平细线骨架**：
  - 内置 3 套浅/深双色主题：**青竹素雅（`bamboo`，默认）**、**素黄宣纸（`paper`）**、**静谧蓝紫（`indigo`）**，明暗模式支持 `system`（默认）/ `light` / `dark`，均收敛至设置页切换并经 `SettingsService` 持久化到 `config.toml`（`[ui]` 区块的 `theme` 与 `palette`）。
  - 统一采用**扁平细线**（1px 细分隔线、低视觉噪音）与**小方角标签（`4px` 圆角）**；颜色 Token 在 `src/styles/tokens.css` 中同时预留半透明叠层变量，便于后续按需引入毛玻璃/Windows 11 `Vibrancy` 材质。
  - [bootstrap.go](../../bootstrap.go) 启动时根据 `config.toml` 的 `ui.palette` 与 `ui.theme` 同步设置窗口 `BackgroundColor`，避免启动白屏闪烁。
- **融合式顶栏（`TitleBarHidden`）**：
  - 窗口采用 `TitleBarStyle: mygo.TitleBarHidden` + `TitleBarHeight: 36`：最左侧 `48px` 导航轨通顶，顶部 `36px` 拖拽栏承载面包屑与标题，右侧通过 `--mygo-titlebar-right` 自动避让 Windows 原生窗口控制按钮。
- **虚拟化优先**：凡可能超过数百条的列表与图库网格（MVP 2 尤为关键），必须使用虚拟滚动并配合缩略图懒加载（`loading="lazy"` + 视口触发）。
- **键盘与焦点友好**：弹窗、搜索框、右键菜单与灯箱需保留完整焦点管理与 `Esc` 关闭等桌面常规快捷键习惯，为后续键盘优先（Launcher 化）迭代留好基础。
