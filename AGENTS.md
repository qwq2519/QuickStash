# QuickStash 开发与构建指令（WSL → Windows）

本项目为 **MyGo + Vite/TypeScript（WebView）** 应用，基于 `purego`（无需 CGO），在 **WSL 中开发与交叉编译**，在 **Windows 中运行验证**。

## 常用 CLI 速查

| 命令 | 用途 |
| :--- | :--- |
| `bun run dev:web` | 前端界面热更新（Windows 浏览器打开 `http://localhost:5173`，涉及 Go 后端调用需进 `.exe` 验证） |
| `bun run generate` | 同步 Go 绑定到 `src/mygo.ts`（修改 `mygo.Bind(...)` 或 `mygo.NewEvent(...)` 后必跑） |
| `bun run check` | 本地全量自检（`typecheck` + `mygo vet .` + `CGO_ENABLED=0 go vet ./...` + `CGO_ENABLED=0 staticcheck ./...` + `CGO_ENABLED=0 go test ./...`） |
| `bun run build:win` | 编译 Windows 调试版 `.exe`（前后端全量，保留 WebView 开发者工具，跳过安装包） |
| `bun run build:win:go` | 仅改 Go 代码时快速重编 Windows 调试版 `.exe`（跳过 Vite 构建） |
| `bun run build:win:release` | 编译 Windows 正式版 `.exe`（无调试工具，输出到 `build/windows-amd64/QuickStash.exe`） |

### 在 Windows 启动与关闭
```bash
# 关闭已运行的旧进程（防止重编时被 Windows 锁文件）
taskkill.exe /F /IM QuickStash.exe 2>/dev/null || true

# 直接拉起调试窗口
./build/windows-amd64/QuickStash.exe
```

---

## AI 协作规则

1. **不要用 `mygo dev` 验证 Windows 窗口**：WSL 下 `mygo dev` 只会构建 Linux 版本，Windows 验证统一走 `bun run build:win`（仅改 Go 代码可用 `bun run build:win:go`）。
2. **变更 Go 绑定必生成**：修改 `mygo.Bind(...)` 相关方法或 `mygo.NewEvent(...)` 后，先运行 `bun run generate` 再运行自检。
3. **交付前必做自检**：改动代码后在 WSL 中依次通过 `bun run check` 与 `bun run build:win`。
4. **窗口验证边界**：若当前终端沙箱无法调用 Windows 进程，编译产出 `build/windows-amd64/QuickStash.exe` 后交由用户在 Windows 侧运行验收；涉及路径、自启、自定义协议或发版终验时，提示用户复制到 Windows 本地盘（如 `C:\Temp\QuickStash\`）验证。
5. **Git 人工 Review 工作流与 Commit 规范**：
   - **默认留在未暂存区，不主动提交**：AI 完成代码/文档修改与自检后，**不主动执行 `git add` 或 `git commit`**，把变更保留在工作区（未暂存区）交由用户人工 Review；用户已手动 `git add` 进暂存区的文件作为“已审核检查点”，AI 不得擅自 `reset` 或清空。
   - **每次变更必附 Review 摘要**：每次改动交付时，必须清晰输出：**本次大概做了什么（整体概述）**、**涉及哪些模块**、以及**每个改动文件大概改了什么**，便于用户逐项核对与 `git add`。
   - **显式指令才提交，按独立粒度拆分**：只有用户明确要求提交时，AI 才执行 `git commit`（若暂存区已有用户筛好的文件，默认优先只提交暂存区内容，除非用户要求全部提交或拆分为多个 commit）。较大的任务仍按逻辑独立的粒度拆分（一个 commit 只完成一个功能点、一次 Bug 修复或一次局部重构），尽量保证每个 commit 独立通过自检。
   - 提交信息统一使用**英文**，采用“简短标题 + 简明正文”，正文用几句话说清：
     - **Problem / Background**：遇到了什么问题或为什么要改
     - **Solution / Changes**：修复了什么、大概实现方案与核心改动点
   - 推荐格式：
     ```text
     <type>: <concise summary of what changed>

     Problem: <what issue occurred or why this change is needed>
     Solution: <high-level approach and key changes>
     ```
     （常用 `type`：`feat` / `fix` / `refactor` / `docs` / `chore`）
6. **适量且有价值的代码注释**：
   - **统一使用英文**：代码注释与文档注释使用简洁清晰的英文。
   - **优先解释“为什么”而非“做什么”**：代码本身已说明执行步骤，注释重点写设计意图、权衡取舍、非直观逻辑、边界条件及平台/框架坑点（如 Windows、WebView、MyGo 生命周期约束）。
   - **对外接口必写简要说明**：暴露给前端的 Go 绑定方法、结构体、事件，以及关键模块入口，保持简短清晰的文档注释。
   - **积极留下有价值的 `TODO` 注释**：对于已确认但暂缓实现的演进点（如异步化改造、限流队列、扩展钩子、后续优化），积极使用带主题标签的 `TODO(<topic>): ...` 注释标明当前临时做法与后续接入点，便于后续迭代快速定位。
   - **避免冗余与过期注释**：不写把代码直译的流水账注释；改动逻辑时同步更新或删除失效注释。
7. **项目文档维护规范（`docs/`）**：
   - **需求变更同步更新文档**：开发过程中若调整了产品需求、表结构、接口约定、目录结构或技术方案，只要与 `docs/` 中现有描述不一致，**必须在本次改动中一并原地更新对应文档**（并同步刷新顶部 `updated` 日期），禁止只改代码不改文档导致文档过期。
   - **先查索引再写**：新增或修改技术/设计文档前，先阅读 `docs/README.md`，优先在已有主题文档上**原地更新**，避免新建 `v2`/`final` 等重复文件。
   - **区分定稿、决策与草稿**：`docs/01-product/`、`02-design/`、`03-architecture/` 只保留最新定稿结论；选型理由与方案权衡记入 `docs/04-decisions/`（参考 `_template.md`）；未定稿的发散讨论放 `docs/99-notes/`，定稿后及时提炼并清理。
   - **单一事实来源**：同一事实（如表结构、接口定义、产品范围）只在一处写完整定义，其他文档使用相对路径链接引用，不复制粘贴。
   - **同步更新索引与状态**：正式文档顶部保留 `status` / `updated` / `summary` Frontmatter；新增、重命名或废弃文档时同步更新 `docs/README.md`。
8. **前端开发规范（`src/`）**：改动 `src/` 下前端代码前，先阅读 [src/AGENTS.md](./src/AGENTS.md)，遵守目录分层、React/TypeScript、样式与虚拟滚动等前端约束。
9. **Go 后端开发与代码优化规范（`internal/` 及根包 Go 代码）**：改动 Go 代码（含根目录 `main.go`、`bootstrap.go` 与 `internal/`）或执行 Go 代码简化、拆分、重构前，先阅读 [internal/AGENTS.md](./internal/AGENTS.md)，遵守包分层、MyGo 契约、SQLite/句柄/并发红线与重构子 Agent 执行协议。
