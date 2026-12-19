# QuickStash 前端开发规范（`src/`）

本文件约束 `src/` 目录下的前端开发与 AI 协作行为，是对根目录 [AGENTS.md](../AGENTS.md) 的前端细化。

- **技术栈与架构定稿**：见 [前端架构与技术选型](../docs/03-architecture/frontend-architecture.md)（React 19 + TypeScript + Tailwind CSS v4 + Radix/shadcn 风格组件 + Lucide React + Zustand + `@tanstack/react-virtual`）。
- **交互与信息架构**：见 [信息架构与核心交互设计](../docs/02-design/information-architecture.md)。
- **前后端通信与媒体服务**：见 [运行时通信与媒体服务架构](../docs/03-architecture/runtime-and-media-bridge.md)。

> 单一事实来源原则：上述文档中的选型、协议和交互结论不在此重复复制；若发现冲突，以 `docs/` 中 `status: active` 的正式文档为准，并提示同步更新。

---

## 1. 目录分层与依赖方向

保持清晰的单向依赖，让后端视角也能按“数据入口 → 状态 → 页面 → 通用组件”快速读懂代码：

```text
src/
├── main.tsx          # 应用挂载入口（最小化，只做挂载与全局样式引入）
├── App.tsx           # 顶层桌面布局壳与全局快捷键/初始化协调
├── mygo.ts           # `bun run generate` 自动生成的 Go 绑定（严禁手改）
├── styles/           # Tailwind 入口与语义化浅/深色 CSS 变量 Token
├── services/         # 对 src/mygo.ts 与本地回环媒体 URL 的薄封装（统一错误处理与参数整理）
├── stores/           # Zustand 轻量 UI 状态（仅放跨模块界面状态）
├── components/       # 无业务逻辑的通用基础桌面 UI 组件（弹窗、右键菜单、标签胶囊、输入框等）
└── features/         # 按业务域拆分的模块（bookmarks / tags / media / settings）
```

### 依赖红线
- **禁止循环依赖**，遵循自上而下的方向：`App.tsx` → `features/` → `components/` / `stores/` / `services/` → `mygo.ts`。
- **`components/` 保持纯 UI**：不得导入 `features/`、`stores/` 或 `mygo.ts`；只通过 Props 接收数据和回调。
- **`features/` 之间弱耦合**：一个 feature 不要直接导入另一个 feature 的内部实现；需要共享的数据或动作，下沉到 `stores/`、`services/` 或 `components/`。
- **严禁手改 `src/mygo.ts`**：任何 Go 绑定或事件变更，必须在 Go 侧修改后运行 `bun run generate`。

---

## 2. 数据真相与状态管理

1. **单一数据真相在 Go + SQLite**：
   - 前端**禁止**使用 `localStorage` / `sessionStorage` / `IndexedDB` 持久化业务数据或长期配置（避免开发态与打包态 WebView origin 不一致导致状态割裂）。
   - 业务数据的增删改查走 `services/` 调用 Go；改动成功后以 Go 返回结果或重新拉取为准，不在前端自行拼装不可靠的长期缓存。
2. **状态就近存放（三选一）**：
   - **能算出来的值不存 State**：例如过滤后的列表、选中数量、派生文案，直接在渲染期间计算（昂贵计算再按需优化），**禁止**用 `useState` + `useEffect` 手动同步派生状态。
   - **仅单个组件内部使用的临时状态**：用 `useState`（如输入框草稿、hover/展开态、表单提交中状态）。
   - **跨栏/跨模块共享的界面状态**：放 `stores/` 的 Zustand store（如当前筛选标签、搜索词、选区、视图模式、灯箱/弹窗开关）。
3. **Zustand 使用约束**：
   - 读取 store 时必须使用**细粒度 selector**（例如 `useFilterStore((s) => s.selectedTagIds)`），禁止在顶层组件解构整个 store 导致无关重渲染。
   - Store 中只放界面交互状态与明确的操作方法（actions），不要塞入复杂 DOM 逻辑。
4. **不可变更新（Immutable）**：
   - 更新数组和对象状态时必须创建新引用（如展开运算符、`map`、`filter`），禁止原地 `push` / `splice` / 直接改字段。

---

## 3. React 19 与 TypeScript 编码规范

1. **类型安全（适配严格配置）**：
   - 严格遵守 `tsconfig.json` 的 `strict: true` 与 `noUncheckedIndexedAccess: true`。
   - 禁止使用 `any`（不确定外部数据时使用 `unknown` 并做窄化校验）；禁止用 `!` 非空断言或无依据的 `as` 强转掩盖类型错误。
   - 优先复用 `src/mygo.ts` 自动生成的后端类型，不重复手写同名 DTO。
2. **组件写法与可读性（三段式结构）**：
   - 统一使用函数组件，文件以 `.tsx` 结尾（纯工具/服务/store 用 `.ts`）。
   - 单个组件内部尽量保持固定阅读顺序：**① Props/类型定义 → ② State / Store / Hooks → ③ 派生值与事件处理函数 → ④ JSX 渲染返回**。
   - 控制组件体积：当组件超过约 180~200 行、或同时混杂数据拉取/复杂交互/大段展示时，拆分为容器组件 + 纯展示子组件，或抽离自定义 Hook（`useXxx.ts`）。
   - 避免在 JSX 里堆砌多层嵌套三元表达式，复杂条件提前抽成具名变量或早返回（early return）。
3. **`useEffect` 克制原则**：
   - 仅用于与 React 外部系统同步：初始化拉取 Go 数据、订阅 `events.xxx.on(...)`、注册全局快捷键、与 DOM API（如焦点/滚动位置）交互。
   - **必须做好清理**：凡是在 `useEffect` 中注册的监听、订阅、定时器，必须在 cleanup 函数中注销；异步请求需处理竞态/卸载取消（如 `cancelled` 标志位或 `AbortController`），避免旧请求覆盖新状态。
   - 遵循 React Hooks 规则：只在组件或自定义 Hook 顶层调用，不放进 `if` / `for` 内；依赖数组保持诚实完整，不随意屏蔽 lint/依赖项。
4. **错误与空态处理**：
   - 调用 `services/` 的异步操作必须明确处理加载态（loading）、空态（empty）与失败提示（error），不能静默吞错。
5. **注释规范**：
   - 沿用根目录约束：代码注释与 JSDoc 统一使用**简洁英文**，重点解释“为什么”、非直观交互边界、WebView/桌面端坑点，不写翻译代码的流水账。
   - 对外导出的 `services/` 函数、`stores/`、自定义 Hook 和 `components/` 组件写简短英文文档注释说明用途。

---

## 4. 样式、无障碍与桌面原生化

1. **Tailwind CSS v4 + 语义化主题 Token**：
   - 颜色、表面层级、边框、文字色统一使用 `styles/` 中定义的语义化变量 Token，支持系统浅色/深色自动切换，与 `main.go` 窗口底色 `light-dark(...)` 保持一致，避免启动白屏闪烁。
   - 禁止在组件里随意硬编码孤立的十六进制颜色（`#xxxxxx`）破坏深色模式一致性。
   - 条件类名合并使用小型工具函数（如 `cn`），避免手拼易出错的字符串模板。
2. **基础交互组件与键盘友好**：
   - 弹窗、下拉菜单、右键菜单、Tooltip、命令面板等优先基于 Radix UI / Base UI 原语封装在 `src/components/`，保证焦点管理（Focus Trap）、键盘导航与 `Esc` 关闭。
   - 面向高信息密度桌面效率工具设计：保持紧凑间距、清晰层级，不照搬宽松的营销页或厚重中后台风格。
   - 图标统一从 `lucide-react` 按需引入。

---

## 5. 性能与本地媒体红线

1. **长列表与图库必须虚拟化**：
   - 可能超过数百条的列表、书签流、表情包/图片网格，必须使用 `@tanstack/react-virtual` 渲染可视区域，禁止直接 `.map()` 一次性挂载上千个 DOM 节点。
   - 列表项 `key` 必须使用稳定唯一业务 ID（如数据库主键），禁止使用数组下标 `index` 作为会增删/重排列表的 `key`。
2. **媒体直连本地回环 HTTP**：
   - 图片、缩略图、GIF、视频通过启动时获取的 `mediaBaseURL`（含会话 Token）直接绑定到 `<img src>` / `<video src>`，配合 `loading="lazy"` 等懒加载策略。
   - 禁止把图片/视频转成 Base64 字符串通过 MyGo RPC 传给前端。

---

## 6. 修改与交付前自检

1. **仅改前端且不涉 Go 绑定时**：
   - 至少运行 `bun run typecheck` 与 `bun run build:web`，确认零 TypeScript 报错、零 Vite 打包错误。
   - 纯界面样式与静态交互可用 `bun run dev:web` 在浏览器快速热更新调试。
2. **涉及 `src/mygo.ts` 绑定调用或最终交付前**：
   - 按根目录 [AGENTS.md](../AGENTS.md) 依次执行 `bun run check` 与 `bun run build:win`。
   - 明确向用户说明：哪些逻辑已通过静态类型检查与构建验证，哪些涉及真实 WebView / Go 通信 / Windows 窗口交互的项需要运行 `build/windows-amd64/QuickStash.exe` 验收。
