---
status: active
updated: 2026-12-29
summary: QuickStash 便携目录结构、SQLite 运行配置、按业务域隔离的极简表结构、直白 SQL 检索与轻指纹重建方案
---

# 存储与数据库架构

> 本文档为存储目录、SQLite 配置、按业务拆分的数据表结构、全文检索与重建机制的**单一事实来源**。选型对比与淘汰理由见 [ADR-0001：存储引擎与元数据架构选型](../04-decisions/0001-storage-and-metadata-architecture.md)。

## 1. 总体存储策略与便携目录结构

采用 **“便携主库（托管小文件） + 外部大媒体目录引用”** 的混合存储策略：
- 网站/网页、纯文件附件（PDF、截图等）、数据库索引全部收敛在独立的 `QuickStashData/` 便携目录中（默认位于可执行文件同级目录，可通过环境变量 `QUICKSTASH_DATA_DIR` 指定），内部统一记录**相对路径**，整个目录拷贝到新电脑或 U 盘即可使用。
- 外部体积较大的本地视频库、图库采用**引用模式（Linked）**：只记录相对库根目录的路径与元数据，**绝不复制原文件**，也不在原媒体目录写入隐藏数据库或修改原图 EXIF。

```text
QuickStashData/               # 可整体拷贝迁移的便携主目录
├── quickstash.db             # 核心单文件数据库（纯 Go SQLite，WAL 模式）
├── config.toml               # 轻量软件配置（TOML 格式：界面偏好、日志级别/保留天数、FFmpeg/外部播放器路径等）
├── files/                    # 托管附件目录（按 YYYY/MM/ 平铺，明文可直接打开，非黑盒）
├── icons/                    # 抓取的站点图标（随主库保留）
├── inbox/                    # 待整理收件箱目录（MVP 3 启用）
├── tools/                    # 可选旁路工具目录（如按需放入的精简版 ffmpeg/ffprobe）
└── cache/                    # 缩略图缓存（按 quick_hash 命名，有容量上限，备份可直接跳过）
    └── logs/                 # 按天切分的标准库 log/slog 运行日志（quickstash-YYYY-MM-DD.log，默认留 7 天）
```

## 2. SQLite 运行配置、迁移与低磁盘损耗红线

### 2.1 数据库引擎与运行配置
- **驱动**：纯 Go SQLite（`modernc.org/sqlite`），严格满足 `CGO_ENABLED=0`（WSL 无痛交叉编译 Windows `.exe`）。
- **连接初始化 PRAGMA**：
  - `PRAGMA journal_mode = WAL;`（顺序追加写日志，显著减少 SSD 随机写放大）
  - `PRAGMA synchronous = NORMAL;`（兼顾安全与低刷盘开销）
  - `PRAGMA busy_timeout = 5000;`（避免后台抓取与前台编辑并发写库偶发锁冲突）
  - `PRAGMA temp_store = MEMORY;` 与 `PRAGMA cache_size = -16000;`（约 16 MB 页缓存，加速短词检索与列表翻页）
- **无外键 + 表严格模式**：不启用 SQLite 外键约束，实体间的删除联动与一致性全部在 Go 仓储层事务中显式控制（逻辑透明且后续改表迁移更自由）；所有普通业务表统一开启 `STRICT` 模式，防止错误类型写入。
- **并发与写串行化**：Go 侧写连接限制为 `SetMaxOpenConns(1)`（或读写连接池分离），避免多线程竞争写入触发 `SQLITE_BUSY`；目录批量扫描入库统一包入单事务。
- **迁移与收口**：使用 SQLite 原生 `PRAGMA user_version` + 顺序编号的内置 SQL 脚本管理表结构升级（不引入重型 ORM）。应用正常退出时执行 `PRAGMA wal_checkpoint(TRUNCATE)` 收口 WAL；后续提供基于 `VACUUM INTO` 的在线单文件便携快照导出。

### 2.2 低磁盘损耗与高性能硬性红线
1. **浏览零写盘**：翻图、滑列表、搜索、预览视频等只读操作**绝不触发写库**。
2. **禁止后台常驻全盘扫描**：外部媒体目录仅由用户手动触发“增量扫描/快速重建”或在用户显式开启时按极低频检查。
3. **禁止大文件全量哈希**：判断文件是否变更优先比对 `file_size + mtime_unix`；需计算指纹时仅使用**轻指纹算法**。
4. **缩略图懒生成、一次复用**：仅在图片/视频滚入前端可视区域时按需生成缩略图并落入 `cache/`，超上限按 LRU 清理。
5. **原目录零侵入、不锁句柄**：外部媒体文件读完立即关闭系统文件句柄，避免阻塞 Windows 资源管理器移动或重命名文件夹。

## 3. 按业务域拆分的 SQLite 表结构（单一事实来源）

设计原则：
- **业务域解耦、极简扁平**：
  - **书签域（MVP 1）**：书签（`bookmarks`）完全扁平（无 `Site/Page` 自引用层级，前端按 `domain` 动态分组），域名图标独立存入极简缓存表 `domain_icons`，纯文件附件（`attachments`）挂在书签下，书签专用标签字典与关联表（`bookmark_tags` / `bookmark_tag_map`）与未来图库标签完全隔离、互不串台；
  - **本地媒体/文件库域（MVP 2）**：`library_roots` / `folders` / `media_files` 与独立的 `media_tags` / `folder_tag_map` / `media_tag_map` 各司其职，底层目录树天然兼容图片、视频与个人文件；
- **简单直白优先、避免过度封装**：MVP 1 书签量级下**不建 FTS5 虚表与触发器、不维护 Go 内存标签镜像**，查询全部走清晰直观的平面 SQL（单表 `LIKE` + 索引覆盖子查询），全量返回不分页，SQLite 始终是唯一状态真相；
- **无外键 + `STRICT` 严格模式**：暂不启用 SQLite 外键，实体间删除联动与一致性在 Go 仓储层事务中显式控制；所有普通表统一开启 `STRICT` 模式拦截非法数据类型；
- **纯整型自增主键 + 规范化入库**：不预留 `uuid`，保持索引紧凑；标签名写入前由 Go 统一转小写判重，消除大小写手误导致的重复标签；
- **高频列平铺 + 多元元信息进 JSON（MVP 2）**：媒体高频查询字段（宽高、时长、大小、指纹）保留独立列，丰富扩展元信息（EXIF、AI 绘图参数、主色调、编解码详情等）统一存入 `media_files.meta_json`；
- **重建与 Windows 兼容提前落位**：每个外部根目录强制建一条 `rel_path = ''` 根文件夹节点；文件夹带 `status` 且重建期不硬删；路径与文件名唯一约束使用 `COLLATE NOCASE` 兼容 Windows 大小写不敏感。

```sql
-- ==========================================
-- 一、书签域：扁平书签、域名图标、托管附件与独立标签（MVP 1）
-- ==========================================

-- 1. 书签主表（扁平单表，无 Site/Page 层级；前端按 domain 动态分组，全量返回不分页）
CREATE TABLE IF NOT EXISTS bookmarks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    url         TEXT NOT NULL,               -- 入库前做安全无损规范化
    domain      TEXT NOT NULL COLLATE NOCASE,-- 归一化域名（小写、合并 www.、保留非默认端口）
    title       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL             -- 收藏时间（Unix 秒），默认按此倒序
) STRICT;

CREATE INDEX IF NOT EXISTS idx_bookmarks_domain ON bookmarks(domain);
CREATE INDEX IF NOT EXISTS idx_bookmarks_url    ON bookmarks(url);

-- 2. 域名图标缓存表（同域名多条书签共享 1 个图标，文件位于 QuickStashData/icons/）
CREATE TABLE IF NOT EXISTS domain_icons (
    domain   TEXT PRIMARY KEY COLLATE NOCASE,
    icon_key TEXT NOT NULL                   -- icons/ 下的图标文件名
) STRICT;

-- 3. 托管纯文件附件（挂载在书签下，不带独立标签；删除宿主或附件时同步删除托管磁盘副本）
CREATE TABLE IF NOT EXISTS attachments (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    bookmark_id   INTEGER NOT NULL,
    rel_path      TEXT NOT NULL UNIQUE,      -- 相对 QuickStashData/ 路径，如 files/2026/12/xxx.pdf
    original_name TEXT NOT NULL,
    file_size     INTEGER NOT NULL DEFAULT 0,
    description   TEXT NOT NULL DEFAULT '',
    sort_order    INTEGER NOT NULL DEFAULT 0 -- 预留后续自由拖拽排序
) STRICT;

CREATE INDEX IF NOT EXISTS idx_attachments_bookmark ON attachments(bookmark_id);

-- 4. 书签独立标签字典（入库前统一转小写；平铺存储含 "::" 的多级标签名供前端渲染树）
CREATE TABLE IF NOT EXISTS bookmark_tags (
    id   INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE
) STRICT;

-- 5. 书签-标签关联表
CREATE TABLE IF NOT EXISTS bookmark_tag_map (
    bookmark_id INTEGER NOT NULL,
    tag_id      INTEGER NOT NULL,
    PRIMARY KEY (bookmark_id, tag_id)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_bookmark_tag_map_tag
    ON bookmark_tag_map(tag_id, bookmark_id);

-- ==========================================
-- 二、外部本地媒体/文件库、目录树与独立标签（MVP 2 规划）
-- ==========================================

-- 6. 外部引用媒体库根目录
CREATE TABLE IF NOT EXISTS library_roots (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL,
    root_path  TEXT NOT NULL UNIQUE COLLATE NOCASE,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

-- 7. 物理文件夹树（每个 root 强制包含一条 rel_path = '' 的根节点；扫描重建时先标 missing 不硬删）
CREATE TABLE IF NOT EXISTS folders (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    root_id     INTEGER NOT NULL,
    parent_id   INTEGER,                      -- 根节点为 NULL
    name        TEXT NOT NULL,
    rel_path    TEXT NOT NULL COLLATE NOCASE, -- 相对 root_path，统一用 '/' 分隔，根节点为 ''
    description TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'active'
                CHECK (status IN ('active', 'missing')),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    UNIQUE (root_id, rel_path)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_folders_parent ON folders(parent_id);

-- 8. 本地媒体与个人文件（图片 / GIF / 视频 / 文档，均归属某个 folders 节点）
CREATE TABLE IF NOT EXISTS media_files (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    root_id     INTEGER NOT NULL,
    folder_id   INTEGER NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('image', 'video', 'file')),
    file_name   TEXT NOT NULL COLLATE NOCASE, -- 仅存文件名，文件夹改名时不写条目
    title       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',     -- 表情包文案 / 媒体或文件说明
    mime_type   TEXT NOT NULL DEFAULT '',
    file_size   INTEGER NOT NULL DEFAULT 0,
    mtime_unix  INTEGER NOT NULL DEFAULT 0,   -- 增量扫描首层跳过依据
    quick_hash  TEXT NOT NULL DEFAULT '',     -- 轻指纹（<=128KB 全量，>128KB 三点 96KB + file_size）
    phash       INTEGER,                      -- 可选 64 位感知哈希（后续相似图去重启用）
    width       INTEGER,
    height      INTEGER,
    duration_ms INTEGER,
    meta_json   TEXT NOT NULL DEFAULT '{}',   -- 多元扩展元信息 JSON（如 EXIF、AI 生成参数、主色调、编解码详情等）
    status      TEXT NOT NULL DEFAULT 'active'
                CHECK (status IN ('inbox', 'active', 'missing', 'archived')),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    UNIQUE (folder_id, file_name)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_media_files_root ON media_files(root_id);
CREATE INDEX IF NOT EXISTS idx_media_files_kind_status ON media_files(kind, status);
CREATE INDEX IF NOT EXISTS idx_media_files_quick_hash ON media_files(file_size, quick_hash);

-- 9. 媒体/文件库独立标签字典与关联表（与书签标签彻底隔离，统一转小写）
CREATE TABLE IF NOT EXISTS media_tags (
    id   INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE
) STRICT;

CREATE TABLE IF NOT EXISTS folder_tag_map (
    folder_id INTEGER NOT NULL,
    tag_id    INTEGER NOT NULL,
    PRIMARY KEY (folder_id, tag_id)
) STRICT;
CREATE INDEX IF NOT EXISTS idx_folder_tag_map_tag ON folder_tag_map(tag_id, folder_id);

CREATE TABLE IF NOT EXISTS media_tag_map (
    media_id INTEGER NOT NULL,
    tag_id   INTEGER NOT NULL,
    PRIMARY KEY (media_id, tag_id)
) STRICT;
CREATE INDEX IF NOT EXISTS idx_media_tag_map_tag ON media_tag_map(tag_id, media_id);
```

> 说明：
> - 书签或单条附件删除时，事务内先查出 `rel_path`、删除数据库行，提交后同步删除 `QuickStashData/files/` 下对应托管副本；维护页提供极简磁盘孤儿扫描（对比数据库有效 `rel_path` 与磁盘文件差集，列出清单由用户确认后清理）。
> - MVP 2 若媒体条目达到数万级且 `LIKE` 检索出现延迟，可按需为 `media_files` 补充 `media_files_fts`（FTS5 外部内容虚表），MVP 1 不提前引入。

## 4. 查询、检索与更新策略

### 4.1 书签域直白 SQL 检索（MVP 1，无 FTS5、无内存镜像）
在个人书签规模（通常数百至数千条）下，直接依赖 SQLite 16 MB 页缓存与紧凑索引即可在 1~5 ms 内完成全量筛选，**不引入 Go 内存缓存同步或 FTS5 双写路径**：
- **中英文关键词检索**：按空格拆词，每个词生成一条 `(title LIKE ? ESCAPE '\' OR description LIKE ? ESCAPE '\' OR url LIKE ? ESCAPE '\')` 条件（自动支持 1~2 字中文短词与任意子串，无短词降级割裂）。
- **多标签 `AND` / `OR` / `NOT` 筛选**（全部命中 `bookmark_tag_map` 联合主键与反向覆盖索引）：
  - **交集（AND）**：`id IN (SELECT bookmark_id FROM bookmark_tag_map WHERE tag_id IN (...) GROUP BY bookmark_id HAVING COUNT(*) = N)`
  - **并集（OR）**：`id IN (SELECT bookmark_id FROM bookmark_tag_map WHERE tag_id IN (...))`
  - **排除（NOT）**：`NOT EXISTS (SELECT 1 FROM bookmark_tag_map m WHERE m.bookmark_id = bookmarks.id AND m.tag_id IN (...))`
- **全量返回与批量组装**：检索结果不分页（保障前端按 `domain` 完整分组），随后通过扁平批量 SQL 一次性补齐每条书签的标签、附件数与域名图标，零 N+1 查询。
- **标签统计与联想**：标签列表 + 引用计数通过 `LEFT JOIN bookmark_tag_map ... GROUP BY t.id` 单条 SQL 返回；输入联想直接查 `bookmark_tags` 后在 Go 侧按前缀/层级段优先排序。

### 4.2 全量 Update + 后端比对按需写盘
业务模块更新接口对前端保持**全量提交**（减少零散局部更新接口），后端在事务内先查询当前记录与已有标签比对：
- 基础字段（如 `url`/`domain`/`title`/`description`）未变化时跳过 `UPDATE`（零无效写盘）；任意字段变化时执行一条**固定全列 `UPDATE` SQL**（避免动态拼列复杂度）；
- 标签集合未变化时跳过 `bookmark_tag_map` 的删插操作。

### 4.3 本地媒体库文件夹继承与检索（MVP 2 规划）
MVP 2 存在多层嵌套物理文件夹的标签向下继承与潜在万级图片规模，届时在媒体库域内按需引入专用的轻量内存目录树/标签继承计算（或递归 CTE）以及可选的 `media_files_fts`，与书签域保持隔离。

## 5. 轻指纹算法与快速重建 / 认领机制

### 5.1 轻指纹算法（Quick Hash）
仅基于**文件内容 + 精确文件大小**计算（绝不包含文件名与路径），默认使用 `crypto/sha256` 十六进制串（后续有高速校验需求可换纯 Go `BLAKE3`）：
- **小文件（`<= 128 KB`）**：完整文件内容 + `file_size` 计算哈希；
- **中大文件（`> 128 KB`）**：`Seek` 读取**文件头 32 KB + 正中间 32 KB + 文件尾 32 KB**（共 96 KB），拼接 `file_size` 计算哈希；
- **相似图去重预留**：后续生成缩略图时顺手计算 64 位感知哈希（`dHash`/`pHash`）写入 `media_files.phash`。

### 5.2 三类变更的维护成本与处理流程

| 变更场景 | 处理机制 | 磁盘与时间成本 |
| :--- | :--- | :--- |
| **整个媒体库换盘符 / 根目录搬家** | 仅修改 `library_roots.root_path` 1 行 | `< 1 ms`，零文件读取 |
| **应用内重命名文件夹** | 系统改名后，仅更新该 `folders` 记录及其少量后代 `rel_path`（`media_files` 仅存 `folder_id + file_name`，不写条目） | `< 2 ms`，零条目写盘 |
| **外部资源管理器移动/改名/增删（重建细则留待 MVP 2 实现时细化）** | 1. 仅 `stat` 检查 `file_size + mtime_unix`，未变文件直接跳过；原地编辑内容的个人文件按路径直接命中更新指纹，不丢 Tag 与描述；<br>2. 消失的文件夹与文件先标记 `status = 'missing'`（不硬删、不置空 `folder_id`）；<br>3. 对新路径计算轻指纹，按 `(file_size, quick_hash)` 将候选 `missing` 记录重新绑定（多份相同文件时优先按同名与同级目录匹配；同时外部改名且改内容的文件不做模糊猜测，旧记录留 `missing`）；<br>4. 目录整体改名/移动时，按目录内多数文件指纹自动恢复文件夹描述与 `folder_tags`。 | 1 万未变文件 `stat` 约 0.1~0.3 秒；千级变动认领在 1 秒内完成 |

> 兜底扩展：日常全部元数据仅存 `quickstash.db`；若未来需单独导出某图集文件夹给他人，可按需提供手动菜单导出纯文本 JSON 清单（不含缩略图）。
