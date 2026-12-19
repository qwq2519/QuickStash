---
status: active
updated: 2026-12-19
summary: QuickStash 便携目录结构、低磁盘损耗红线、SQLite 表结构、FTS5 检索与轻指纹重建方案
---

# 存储与数据库架构

> 本文档为存储目录、数据表结构、全文检索与重建机制的**单一事实来源**。选型对比与淘汰理由见 [ADR-0001：存储引擎与元数据架构选型](../04-decisions/0001-storage-and-metadata-architecture.md)。

## 1. 总体存储策略与便携目录结构

采用 **“便携主库（托管小文件） + 外部大媒体目录引用”** 的混合存储策略：
- 网站/网页、附件（PDF、截图、零散收集图）、数据库索引全部收敛在独立的 `QuickStashData/` 便携目录中，内部统一记录**相对路径**，整个目录拷贝到新电脑或 U 盘即可使用。
- 外部体积较大的本地视频库、图库采用**引用模式（Linked）**：只记录相对库根目录的路径与元数据，**绝不复制原文件**，也不在原媒体目录写入隐藏数据库或修改原图 EXIF。

```text
QuickStashData/               # 可整体拷贝迁移的便携主目录
├── quickstash.db             # 核心单文件数据库（纯 Go SQLite，WAL 模式）
├── config.toml               # 轻量软件配置（TOML 格式：界面偏好、外部播放器路径等）
├── files/                    # 托管文件目录（按 YYYY/MM/ 平铺，明文可直接打开，非黑盒）
├── icons/                    # 抓取的站点图标（与 cache 同级，随主库保留）
├── inbox/                    # 待整理收件箱目录（MVP 3 启用）
└── cache/                    # 缩略图缓存（独立目录，暂仅存放按 quick_hash 命名的缩略图，有容量上限，备份可直接跳过）
```

## 2. 技术栈与低磁盘损耗红线

### 2.1 存储与检索技术栈
- **数据库引擎**：纯 Go SQLite（`modernc.org/sqlite`），严格满足 `CGO_ENABLED=0`（WSL 无痛交叉编译 Windows `.exe`）。
- **SQLite 运行参数**：
  - `PRAGMA journal_mode = WAL;`（顺序追加写日志，显著减少 SSD 随机写放大）
  - `PRAGMA synchronous = NORMAL;`（兼顾安全与低刷盘开销）
  - `PRAGMA foreign_keys = ON;`
  - 定期或应用退出前执行轻量化 `PRAGMA wal_checkpoint(PASSIVE)`，保持拷贝前数据收口。
- **全文检索**：SQLite 内置 **FTS5**（`trigram` 分词器）+ 短词降级策略。

### 2.2 低磁盘损耗与高性能硬性红线
1. **浏览零写盘**：翻图、滑列表、搜索、预览视频等只读操作**绝不触发写库**（不记录“每次浏览次数 +1”这类高频写盘统计）。
2. **禁止后台常驻全盘扫描**：外部媒体目录仅由用户手动触发“增量扫描/快速重建”或在用户显式开启时按极低频检查，绝不常驻轮询硬盘。
3. **禁止大文件全量哈希**：判断文件是否变更优先比对 `file_size + mtime_unix`；需计算指纹时仅使用**轻指纹算法**（读取极少量字节）。
4. **缩略图懒生成、一次复用**：仅在图片/视频滚入前端可视区域（配合虚拟列表）时按需生成缩略图并落入 `cache/`，后续永久复用；缓存超上限时按 LRU 清理。
5. **原目录零侵入、不锁句柄**：日常仅读取外部媒体文件并在读取完立即关闭文件句柄，避免 Windows 下因句柄占用导致资源管理器无法移动或重命名文件夹。

## 3. 核心 SQLite 表结构（单一事实来源）

```sql
-- 1. 库根目录（包含 1 条内部托管根 + N 条外部引用媒体库根）
CREATE TABLE library_roots (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL,
    root_path   TEXT NOT NULL UNIQUE,   -- 托管根记录相对路径 '.'，外部根记录磁盘绝对路径
    kind        TEXT NOT NULL CHECK (kind IN ('managed', 'linked')),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- 2. 物理文件夹树（用于本地媒体/文件目录关联、文件夹描述与重命名）
CREATE TABLE folders (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    root_id     INTEGER NOT NULL REFERENCES library_roots(id) ON DELETE CASCADE,
    parent_id   INTEGER REFERENCES folders(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    rel_path    TEXT NOT NULL,          -- 相对 library_roots.root_path，统一使用 '/' 分隔
    description TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    UNIQUE (root_id, rel_path)
);

-- 3. 统一收藏条目（网站 / 网页 / 图片 / 视频 / 文件）
CREATE TABLE items (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    kind            TEXT NOT NULL CHECK (kind IN ('site', 'page', 'image', 'video', 'file')),
    parent_item_id  INTEGER REFERENCES items(id) ON DELETE SET NULL, -- page 归属到 site
    storage_mode    TEXT NOT NULL CHECK (storage_mode IN ('virtual', 'managed', 'linked')),
    root_id         INTEGER REFERENCES library_roots(id) ON DELETE CASCADE,
    folder_id       INTEGER REFERENCES folders(id) ON DELETE SET NULL,
    file_name       TEXT,               -- 仅记录文件名，避免文件夹改名时重写全量条目路径
    url             TEXT,               -- 网站或网页 URL
    domain          TEXT,               -- 归一化域名（用于站点聚合）
    title           TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '', -- 备注 / 表情包文案 / 媒体描述
    favicon_key     TEXT,               -- icons/ 下的站点图标文件名
    mime_type       TEXT,
    file_size       INTEGER,
    mtime_unix      INTEGER,            -- 文件修改时间（秒），增量扫描首层快速跳过依据
    quick_hash      TEXT,               -- 轻指纹（<=128KB 全量，>128KB 头/中/尾各 32KB + file_size，SHA-256 hex）
    phash           INTEGER,            -- 可选 64 位感知哈希（dHash/pHash，后续相似图去重时启用，生成缩略图时顺手计算）
    width           INTEGER,
    height          INTEGER,
    duration_ms     INTEGER,            -- 视频时长或动图时长
    status          TEXT NOT NULL DEFAULT 'active'
                    CHECK (status IN ('inbox', 'active', 'missing', 'archived')),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);

CREATE INDEX idx_items_kind_status ON items(kind, status);
CREATE INDEX idx_items_parent ON items(parent_item_id);
CREATE INDEX idx_items_folder ON items(folder_id);
CREATE INDEX idx_items_domain ON items(domain);
CREATE INDEX idx_items_quick_hash ON items(file_size, quick_hash);
CREATE UNIQUE INDEX idx_items_folder_file
    ON items(folder_id, file_name) WHERE folder_id IS NOT NULL AND file_name IS NOT NULL;

-- 4. 附件关系（将图片/视频/PDF 等条目挂载到网站或网页下）
CREATE TABLE attachments (
    host_item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    target_item_id  INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    note            TEXT NOT NULL DEFAULT '',
    sort_order      INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    PRIMARY KEY (host_item_id, target_item_id)
);

CREATE INDEX idx_attachments_target ON attachments(target_item_id);

-- 5. 标签与多对多关联
CREATE TABLE tags (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL UNIQUE COLLATE NOCASE,
    color       TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
);

CREATE TABLE item_tags (
    item_id     INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    tag_id      INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (item_id, tag_id)
);
CREATE INDEX idx_item_tags_tag ON item_tags(tag_id, item_id);

CREATE TABLE folder_tags (
    folder_id   INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    tag_id      INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (folder_id, tag_id)
);
CREATE INDEX idx_folder_tags_tag ON folder_tags(tag_id, folder_id);

-- 6. 中英文全文检索索引（SQLite FTS5 trigram）
CREATE VIRTUAL TABLE items_fts USING fts5(
    title,
    description,
    url,
    file_name,
    content='items',
    content_rowid='id',
    tokenize='trigram'
);
```

> 说明：`items_fts` 通过 SQLite Trigger 或仓储层同一事务同步更新，确保主表与全文索引严格一致。文件夹描述若需全文命中，可同步建立同结构的小型 `folders_fts` 表。

## 4. 查询与检索实现策略

### 4.1 中英文混合全文搜索
- **查询词长度 >= 3 个字符**（如 `表情包`、`那咋办`、`typescript`、`v2ex节点`）：直接走 `items_fts MATCH ?` 的 `trigram` 倒排索引，无需外部中文分词词典，中英文及混合子串均可在毫秒级命中。
- **查询词长度 1~2 个字符**（如 `猫`、`UI`、`梗图`）：`trigram` 索引不覆盖 3 字符以下查询，查询层自动降级为 `LIKE '%词%'`（匹配 `title` / `description` / `file_name` / `url`）。个人库数万条短文本在页缓存内扫描耗时约 5~15ms。

### 4.2 标签交集 / 并集 / 排除与向下继承
- **有效标签计算**：
  - 网页的有效标签 = `item_tags(page.id)` ∪ `item_tags(page.parent_item_id)`；
  - 媒体/文件的有效标签 = `item_tags(item.id)` ∪ 所属 `folders` 祖先链上的全部 `folder_tags`（利用 `WITH RECURSIVE` CTE 查询小型 `folders` 表，无需在修改文件夹标签时批量回写内部条目）。
- **集合运算**：
  - 交集（AND）：对目标 `tag_id` 列表按 `item_id` 分组校验 `COUNT(DISTINCT tag_id) = N`；
  - 并集（OR）：`tag_id IN (...)`；
  - 排除（NOT）：`NOT EXISTS (...)`。

## 5. 轻指纹算法与快速重建 / 认领机制

### 5.1 轻指纹算法（Quick Hash）
为避免读取大视频全量字节同时规避文件头雷同问题，轻指纹仅基于**文件内容 + 精确文件大小**计算（**绝不包含文件名与路径**），底层默认使用 Go 标准库 `crypto/sha256` 输出十六进制串（后续有全文件高速校验需求时可替换为纯 Go `BLAKE3`）：
- **小文件（`<= 128 KB`）**：直接对完整文件内容 + `file_size` 计算哈希（覆盖绝大多数表情包与小文档，100% 精准、单文件约 0.05ms）。
- **中大文件（`> 128 KB`）**：仅 `Seek` 读取**文件头 32 KB + 正中间 32 KB + 文件尾 32 KB**（总计仅 96 KB 磁盘读取），拼接 `file_size` 后计算哈希，穿透文件头直接命中像素/视频帧数据。
- 对 1,000 个变动的大文件计算轻指纹仅需读取约 96 MB，在普通 SSD 上耗时约 0.1~0.2 秒。

> **后续扩展（相似图与文件去重）**：`quick_hash` 负责**完全相同文件查重**与**改名/搬家精确认领**；后续整理文件与去重阶段，将在生成缩略图时顺手为图片计算 64 位感知哈希（`dHash`/`pHash`）写入 `items.phash`，以零额外读盘成本支持“被二次压缩/缩放的相似图去重”。

### 5.2 三类变更的维护成本与处理流程

| 变更场景 | 处理机制 | 磁盘与时间成本 |
| :--- | :--- | :--- |
| **整个媒体库换盘符 / 根目录搬家** | 仅修改 `library_roots.root_path` 1 行记录 | `< 1 ms`，零文件读取 |
| **应用内重命名文件夹** | 调用系统改名后，仅更新该 `folders` 记录及其少量后代 `rel_path`（`items` 表仅存 `folder_id + file_name`，无需改动任何条目） | `< 2 ms`，零条目写盘 |
| **外部资源管理器移动/改名/增删文件（快速重建/增量扫描）** | 1. 遍历目录仅 `stat` 检查 `file_size + mtime_unix`，未变文件直接跳过（不读内容）；<br>2. 仅对消失路径标记候选 `missing`，对新出现路径计算轻指纹（`<=128KB` 全量 / `>128KB` 96KB 三点采样）；<br>3. 按 `(file_size, quick_hash)` 自动将候选 `missing` 的老记录重新绑定到新 `folder_id + file_name`，无损保留原有 Tag、描述与附件关系；<br>4. 若整个目录在外部改名/移动，通过目录内多数文件指纹匹配自动恢复该文件夹描述与文件夹级 Tag。 | 1 万个未变文件仅 `stat` 约 0.1~0.3 秒；千级变动文件认领在 1 秒内完成 |

> 兜底扩展：日常全部元数据仅存 `quickstash.db`；若未来有“单独导出某一个图集文件夹给他人”的需求，可按需提供手动菜单“导出文件夹纯文本 JSON 清单（不含缩略图）”，平时保持外部目录零侵入。
