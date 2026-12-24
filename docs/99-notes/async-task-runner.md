---
status: draft
updated: 2026-12-24
summary: 后台统一异步任务与限流组件（internal/task）的演进式设计草稿，涵盖静默短任务与带进度条长任务
---

# 草稿：后台统一异步任务与限流组件（`internal/task`）

> 本文档为未定稿技术草稿，用于沉淀后续统一后台异步任务调度器的设计思路。当前 MVP 1 阶段暂不实现该组件，相关异步入口先采用同步实现并保留 `TODO(async-task)` 标记，待后续接入时统一替换。

## 1. 背景与目标

QuickStash 后续会存在两类典型后台耗时工作：
1. **静默短任务（Fire-and-forget）**：新建/刷新网站（Site）图标抓取、未来批量补抓缺失图标、后台缩略图懒生成。
2. **可观测长任务（带进度条、可取消）**：MVP 2 外部图库增量扫描、轻指纹重建、孤儿附件全局扫描与清理、批量导入。

目标是用一个**零第三方依赖、脱离 MyGo GUI 的纯 Go 基础设施包 `internal/task`** 统一承接并发限流、Key 去重、进度节流与优雅退出，通过回调钩子在 `bootstrap.go` 桥接到 MyGo 通知能力（`mygo.NewEvent` / `mygo.Channel`）。

## 2. 分层与生命周期约束

- **依赖方向**：`internal/task` 属于基础设施层，**严禁导入 `github.com/egoist/mygo`**，确保领域包与单元测试完全脱离桌面窗口运行。
- **关闭顺序红线**：在 `bootstrap.go` 的 `Close()` 逆序关闭链路中，必须先取消任务根 `ctx` 并 `Wait()` 等待在途短任务安全退出，**再执行 `db.Close()`**，避免关闭窗口瞬间后台协程继续写入已关闭的 SQLite 连接。
- **故障隔离**：单个后台任务报错或意外 `panic` 仅记录结构化 `slog` 并标记任务失败，绝不拖垮主进程。

## 3. 分阶段演进设计

### V1：轻量并发池与去重（面向静默短任务）
- **按池/分组限流**：按资源类型独立配置并发上限，避免互相干扰：
  - 网络抓图池（如 `maxConcurrency = 2`）：防止连续建站打爆外网或触发目标站限流；
  - 磁盘扫描池（如 `maxConcurrency = 1`）：防止机械硬盘或 SSD 多线程随机读竞争。
- **按 Key 去重（防重排队）**：提交任务支持可选 `key`（如 `"favicon:site:42"`），同 key 任务正在排队或运行时直接合并跳过。
- **完成通知**：业务任务写库成功后，通过注入的回调触发 `mygo.NewEvent` 向前端广播状态变更（例如 `bookmark:faviconUpdated`）。

### V2：可观测长任务与进度推送（面向图库扫描与批量清理）
- **任务快照与取消**：为长任务分配 `taskID`、独立 `cancelFunc` 与快照结构：
  ```go
  type Snapshot struct {
      ID      string `json:"id"`
      Kind    string `json:"kind"`    // e.g. "media.scan", "attachment.prune"
      Status  string `json:"status"`  // queued | running | done | failed | canceled
      Current int    `json:"current"`
      Total   int    `json:"total"`
      Message string `json:"message,omitempty"`
      Error   string `json:"error,omitempty"`
  }
  ```
- **进度节流（Throttle）**：内部计数实时更新，但向外推送事件按时间间隔（如每 `150ms`）或状态跃迁节流，防止扫描上万文件时高频 IPC 卡死 WebView。
- **与 MyGo 通道的搭配**：
  - **`mygo.NewEvent`**：适合跨 Tab 常驻后台进度条（切换页面不中断任务，前端随时可查状态与点取消）及静默结果通知；
  - **`mygo.Channel`**：留给与单个弹窗/视图绑定生命周期、关闭即自动取消 `ctx` 的流式接口。

## 4. 当前已预留的接入点（`TODO(async-task)`）

- `internal/bookmark/service.go`：
  - 新建 Site 后的图标抓取（当前暂同步执行，后续直接提交到 `task` 网络抓图池，不阻塞 `CreateBookmark` 返回）；
  - `RefreshSiteFavicon(siteID)`（当前暂同步执行并通过 `OnFaviconUpdated` 推送结果，后续改为入队立即返回，前端事件契约 `bookmark:faviconUpdated` 保持零改动）。
