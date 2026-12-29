# QuickStash 文档索引

> 本文件是 `docs/` 的唯一入口。新增、重命名或废弃文档时，请同步更新下方索引。

## 目录结构

| 目录 | 定位 | 维护方式 |
| :--- | :--- | :--- |
| `01-product/` | 产品定位、需求与功能范围 | 按主题原地更新，只留最新定稿 |
| `02-design/` | UI / UX 规范、信息架构与交互流程 | 按主题原地更新，只留最新定稿 |
| `03-architecture/` | 技术栈、数据库、前后端通信等技术方案 | 按主题原地更新，只留最新定稿 |
| `04-decisions/` | 架构与设计决策记录（ADR） | 按编号递增（如 `0001-xxx.md`），记录“为什么这么选” |
| `99-notes/` | 临时脑暴与未定稿草稿 | 不作为正式依据，定稿提炼后及时清理 |

## 文档列表

### 01 产品与需求（`01-product/`）
- [产品概览](./01-product/overview.md) — 产品定位、核心场景、分阶段 MVP 范围与不做项

### 02 UI / UX 设计（`02-design/`）
- [信息架构与核心交互设计](./02-design/information-architecture.md) — 扁平书签与本地目录信息模型、分域独立标签与文件夹继承、浏览与重建交互
- [Bookmark（收藏）Tab UI / UX 交互设计](./02-design/bookmarks-ui-ux.md) — 扁平书签按域名动态分组卡片/列表浏览、统一右栏详情检查器、无弹窗交互与接口契约清单

### 03 技术架构（`03-architecture/`）
- [存储与数据库架构](./03-architecture/storage-and-database.md) — 便携目录结构、SQLite 配置、按业务域隔离的极简表结构、直白 SQL 检索与轻指纹重建
- [运行时通信与媒体服务架构](./03-architecture/runtime-and-media-bridge.md) — MyGo 四层通信、本地回环媒体服务与可选 FFmpeg 启动探测及功能分级
- [前端架构与技术选型](./03-architecture/frontend-architecture.md) — React 19 + Tailwind CSS v4 + Radix/shadcn + Zustand + TanStack Virtual 选型与状态边界

### 开发与重构执行规范（高优先级，单一事实来源）
- [根目录协作与构建规范](../AGENTS.md) — WSL → Windows 构建、自检、Git 人工 Review 工作流与文档维护规则
- [Go 开发、简化与重构规范](../internal/AGENTS.md) — Go 包分层、MyGo/JSON 契约、SQLite/句柄/并发红线、拆分阈值、注释策略与重构子 Agent 执行协议
- [前端开发规范](../src/AGENTS.md) — 前端目录分层、React 19 / TypeScript、Tailwind Token 与虚拟滚动约束

### 04 决策记录（`04-decisions/`）
- [ADR-0001：存储引擎与媒体元数据架构选型](./04-decisions/0001-storage-and-metadata-architecture.md) — 纯 Go SQLite 选型对比、书签直白 SQL 检索修订与元数据存放取舍
- [ADR-0002：前后端通信与可选 FFmpeg 架构选型](./04-decisions/0002-runtime-bridge-and-optional-ffmpeg.md) — 四层通信替代自定义协议/gRPC 及外部可选 FFmpeg 决策理由
- [ADR 模板](./04-decisions/_template.md) — 新建决策记录时复制使用

### 99 草稿与备忘（`99-notes/`，非正式依据）
- [草稿：后台统一异步任务与限流组件（`internal/task`）](./99-notes/async-task-runner.md) — 分组限流并发池、Key 去重、长任务进度节流与 MyGo 通知桥接思路
- [草稿：手机收集与多端同步方案备选](./99-notes/sync-and-mobile-inbox.md) — 手机到 PC 收集与多端手动同步合并备选思路

---

## 编写约定（简版）

1. **单一事实来源**：同一事实只在一篇文档中定义，其他文档使用相对路径链接引用，不复制粘贴。
2. **顶部元数据**：正式文档建议在顶部保留 Frontmatter，方便快速判断状态：
   ```yaml
   ---
   status: active    # draft | active | deprecated
   updated: YYYY-MM-DD
   summary: 一句话说明本文档内容
   ---
   ```
3. **只写结论**：正式文档保留“目标、最终方案、边界/不做项、待定问题”；备选方案对比和淘汰理由写进 `04-decisions/`。
4. **控制篇幅**：正式文档按主题命名并原地更新；单篇超过约 250~300 行时再按模块细分。
