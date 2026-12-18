# QuickStash 开发与构建指令（WSL → Windows）

本项目为 **MyGo + Vite/TypeScript（WebView）** 应用，基于 `purego`（无需 CGO），在 **WSL 中开发与交叉编译**，在 **Windows 中运行验证**。

## 常用 CLI 速查

### 1. 前端界面热更新（纯 UI 调试）
```bash
bun run dev:web
```
在 Windows 浏览器打开 `http://localhost:5173`（涉及 Go 后端调用的功能需进 `.exe` 验证）。

### 2. 同步 Go → TypeScript 绑定
```bash
bun run generate
```
修改暴露给前端的 Go 方法、结构体或事件后必须执行，更新 `src/mygo.ts`。

### 3. 编译 Windows `.exe`（开发调试版）
```bash
# 前后端全量编译（保留 WebView 开发者工具，跳过 NSIS 安装包）
bunx mygo build -platform windows/amd64 -debug -skip-installer

# 仅修改 Go 代码时跳过 Vite 构建（更快）
bunx mygo build -platform windows/amd64 -debug -skip-installer -skip-build-command
```

### 4. 在 Windows 启动与关闭
```bash
# 关闭已运行的旧进程（防止重编时被 Windows 锁文件）
taskkill.exe /F /IM QuickStash.exe 2>/dev/null || true

# 直接拉起调试窗口
./build/windows-amd64/QuickStash.exe
```

### 5. 本地代码自检
```bash
bun run typecheck
bunx mygo vet .
CGO_ENABLED=0 go test ./...
```

### 6. 编译正式版 `.exe`（无调试工具）
```bash
bunx mygo build -platform windows/amd64 -skip-installer
```
输出目录：`build/windows-amd64/QuickStash.exe`。

---

## AI 协作规则

1. **不要用 `mygo dev` 验证 Windows 窗口**：WSL 下 `mygo dev` 只会构建 Linux 版本，Windows 验证统一走 `bunx mygo build -platform windows/amd64 -debug -skip-installer`。
2. **变更 Go 绑定必生成**：修改 `mygo.Bind(...)` 相关方法或 `mygo.NewEvent(...)` 后，先运行 `bun run generate` 再运行类型检查。
3. **交付前必做自检**：改动代码后在 WSL 中依次通过 `bun run typecheck`、`bunx mygo vet .`、`CGO_ENABLED=0 go test ./...` 及 Windows 目标编译。
4. **窗口验证边界**：若当前终端沙箱无法调用 Windows 进程，编译产出 `build/windows-amd64/QuickStash.exe` 后交由用户在 Windows 侧运行验收；涉及路径、自启、自定义协议或发版终验时，提示用户复制到 Windows 本地盘（如 `C:\Temp\QuickStash\`）验证。
5. **按独立粒度拆分 Git Commit**：
   - 将较大的代码任务拆分为多个逻辑独立的 commit（一个 commit 只完成一个功能点、一次 Bug 修复或一次局部重构），尽量保证每个 commit 都能独立通过自检，避免把无关改动混在一起。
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
   - **避免冗余与过期注释**：不写把代码直译的流水账注释；改动逻辑时同步更新或删除失效注释。
