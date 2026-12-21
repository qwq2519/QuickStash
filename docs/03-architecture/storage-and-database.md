---
status: active
updated: 2026-12-20
summary: QuickStash 便携目录结构、SQLite 运行配置、按业务拆分的表结构、Go 内存标签运算与轻指纹重建方案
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

## 3. 按业务拆分的 SQLite 表结构（单一事实来源）

设计原则：
- **按业务域拆表**：网站（`sites`）、网页（`pages`）、纯文件附件（`attachments`）、外部媒体目录与文件（`library_roots` / `folders` / `media_files`）各司其职，字段直观无大量 `NULL` 冗余；
- **无外键 + `STRICT` 严格模式**：所有普通表末尾开启 `STRICT`（与 MySQL 类似拦截非法数据类型），不声明 `REFERENCES` 外键，所有删除联动由 Go 事务显式执行；
- **纯整型自增主键**：不预留 `uuid`，保持索引紧凑；未来若需多端合并，单独提供离线合并工具按域名、归一化 URL 或轻指纹匹配；
- **高频列平铺 + 多元元信息进 JSON**：媒体高频查询字段（宽高、时长、大小、指纹）保留独立列，图片/视频丰富的扩展元信息（如拍摄 EXIF、AI 绘图参数、主色调、视频编码详情、来源信息等）统一存入 `media_files.meta_json`；
- **重建与 Windows 兼容提前落位**：每个外部根目录强制建一条 `rel_path = ''` 根文件夹节点；文件夹带 `status` 且重建期不硬删；路径与文件名唯一约束使用 `COLLATE NOCASE` 兼容 Windows 大小写不敏感。

```sql
-- ==========================================
-- 一、网站、网页与纯文件附件（MVP 1）
-- ==========================================

-- 1. 网站（按归一化域名自动归属，不存在时自动新建）
CREATE TABLE sites (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    domain      TEXT NOT NULL UNIQUE COLLATE NOCASE,
    url         TEXT NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    favicon_key TEXT NOT NULL DEFAULT '', -- icons/ 下的图标文件名
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

-- 2. 网页（逻辑归属到对应 site_id，继承网站标签；删除联动由 Go 事务显式处理）
CREATE TABLE pages (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id        INTEGER NOT NULL,
    url            TEXT NOT NULL,          -- 入库前做安全无损规范化，不拆两列
    title          TEXT NOT NULL DEFAULT '',
    description    TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'active'
                   CHECK (status IN ('inbox', 'active', 'archived')),
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
) STRICT;

CREATE INDEX idx_pages_site_status ON pages(site_id, status);
CREATE INDEX idx_pages_url ON pages(url);

-- 3. 纯文件附件（仅挂载在网站或网页下，不带独立标签；删除宿主时可选连带删除，支持全局孤儿扫描）
CREATE TABLE attachments (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type    TEXT NOT NULL CHECK (owner_type IN ('site', 'page')),
    owner_id      INTEGER NOT NULL,
    rel_path      TEXT NOT NULL UNIQUE,    -- 相对 QuickStashData/ 路径，如 files/2026/12/xxx.pdf
    original_name TEXT NOT NULL,
    mime_type     TEXT NOT NULL DEFAULT '',
    file_size     INTEGER NOT NULL DEFAULT 0,
    note          TEXT NOT NULL DEFAULT '',
    sort_order    INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX idx_attachments_owner ON attachments(owner_type, owner_id);

-- ==========================================
-- 二、外部本地媒体/文件库与目录树（MVP 2）
-- ==========================================

-- 4. 外部引用媒体库根目录
CREATE TABLE library_roots (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL,
    root_path  TEXT NOT NULL UNIQUE COLLATE NOCASE,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

-- 5. 物理文件夹树（每个 root 强制包含一条 rel_path = '' 的根节点；扫描重建时先标 missing 不硬删）
CREATE TABLE folders (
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

CREATE INDEX idx_folders_parent ON folders(parent_id);

-- 6. 本地媒体与个人文件（图片 / GIF / 视频 / 文档，均归属某个 folders 节点）
CREATE TABLE media_files (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    root_id     INTEGER NOT NULL,
    folder_id   INTEGER NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('image', 'video', 'file')),
    file_name   TEXT NOT NULL COLLATE NOCASE, -- 仅存文件名，文件夹改名时不写条目
    title       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',     -- 表情包文案 / 媒体说明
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

CREATE INDEX idx_media_files_root ON media_files(root_id);
CREATE INDEX idx_media_files_kind_status ON media_files(kind, status);
CREATE INDEX idx_media_files_quick_hash ON media_files(file_size, quick_hash);

-- ==========================================
-- 三、统一标签与按业务拆分的关联表（无外键，由 Go 事务维护清理）
-- ==========================================

CREATE TABLE tags (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL UNIQUE, -- 区分大小写；平铺存储含 "::" 的多级标签名
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE site_tags (
    site_id INTEGER NOT NULL,
    tag_id  INTEGER NOT NULL,
    PRIMARY KEY (site_id, tag_id)
) STRICT;
CREATE INDEX idx_site_tags_tag ON site_tags(tag_id, site_id);

CREATE TABLE page_tags (
    page_id INTEGER NOT NULL,
    tag_id  INTEGER NOT NULL,
    PRIMARY KEY (page_id, tag_id)
) STRICT;
CREATE INDEX idx_page_tags_tag ON page_tags(tag_id, page_id);

CREATE TABLE folder_tags (
    folder_id INTEGER NOT NULL,
    tag_id    INTEGER NOT NULL,
    PRIMARY KEY (folder_id, tag_id)
) STRICT;
CREATE INDEX idx_folder_tags_tag ON folder_tags(tag_id, folder_id);

CREATE TABLE media_tags (
    media_id INTEGER NOT NULL,
    tag_id   INTEGER NOT NULL,
    PRIMARY KEY (media_id, tag_id)
) STRICT;
CREATE INDEX idx_media_tags_tag ON media_tags(tag_id, media_id);

-- ==========================================
-- 四、按业务域拆分的 FTS5 外部内容全文索引（虚拟表不支持 STRICT）
-- ==========================================

CREATE VIRTUAL TABLE sites_fts USING fts5(
    title, description, domain,
    content='sites', content_rowid='id', tokenize='trigram'
);

CREATE VIRTUAL TABLE pages_fts USING fts5(
    title, description, url,
    content='pages', content_rowid='id', tokenize='trigram'
);

CREATE VIRTUAL TABLE media_files_fts USING fts5(
    title, description, file_name,
    content='media_files', content_rowid='id', tokenize='trigram'
);
```

> 说明：FTS5 虚表通过 SQLite Trigger 与对应业务表在同一事务内自动同步维护，保持 `1:1` 外部内容映射零冲突，并保留 `rebuild` 作为兜底修复手段；孤儿附件全局扫描通过比对 `attachments` 有效宿主与 `QuickStashData/files/` 磁盘文件差集完成清理。

## 4. 查询、检索与 Go 内存标签运算策略

### 4.1 中英文混合全文搜索
- **基础方案（FTS5 `trigram` + 短词降级）**：
  - 查询词按空格拆分：`>= 3` 字符走对应业务域的 `*_fts MATCH ?`（转义 `-`、`:`、`*`、`"` 等 FTS5 特殊符号），`1~2` 字符自动降级为 `LIKE '%词%'`；
  - 单视图检索（如仅查网页或仅查图库）直接命中单张业务表；跨类型全局检索由 Go 并行或顺序查询 `sites`、`pages`、`media_files` 后在内存合并排序。
- **后续优化备选（轻量 CJK Bigram 预分词 + FTS5 `unicode61`）**：
  - 若未来数据达数万条且中文 2 字高频词降级 `LIKE` 出现延迟，可在写入 FTS5 前用纯 Go 对连续中文按 2 字滑窗切分并切换至 `unicode61`，无需更换底层引擎。

### 4.2 标签交集 / 并集 / 排除与向下继承（Go 全量内存标签索引）
采用 **Go 全量内存标签索引 + SQLite 平面查询**，不使用复杂的 `WITH RECURSIVE` 递归 SQL、闭包表或动态标签 `JOIN` 拼接，也不落盘额外索引缓存文件（SQLite 始终是唯一事实来源）：
- **启动全量加载（毫秒级，四位数数据常驻 < 2 MB）**：启动时直接从 SQLite 加载 `tags`、`sites`（仅 ID）、`site_tags`、`pages`（仅 `id -> site_id` 归属）与 `page_tags`（MVP 2 同步扩展 `folders` 目录树、`folder_tags` 与 `media_tags`）至内存索引（受 `sync.RWMutex` 保护，所有写操作仅在数据库提交成功后增量同步或重载）。
- **查询执行流程**：
  1. 针对前端传入的 `AND`（必含）、`OR`（任含）、`NOT`（排除）标签条件，直接在 Go 内存中对网站与网页平级求值（网页自动合并**自身标签 ∪ 所属网站继承标签**），亚毫秒级产出各自精确命中的 `siteIDs` 与 `pageIDs`；
  2. 叠加关键词搜索时，SQLite 仅执行纯文本 FTS5 查询（零标签 `JOIN`），在 Go 中分别对站点与网页取交集并回表加载展示详情，最后在返回前端前按 `site_id` 聚合组装；
  3. 标签列表与引用计数、输入联想补全、实体自身/继承标签读取全部由内存零 SQL 完成；修改网站或文件夹标签时仅写 1 条关联记录并刷新内存，**零批量写盘**。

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
| **外部资源管理器移动/改名/增删（重建细则留待 MVP 2 实现时细化）** | 1. 仅 `stat` 检查 `file_size + mtime_unix`，未变文件直接跳过；<br>2. 消失的文件夹与文件先标记 `status = 'missing'`（不硬删、不置空 `folder_id`）；<br>3. 对新路径计算轻指纹，按 `(file_size, quick_hash)` 将候选 `missing` 记录重新绑定（多份相同文件时优先按同名与同级目录匹配）；<br>4. 目录整体改名/移动时，按目录内多数文件指纹自动恢复文件夹描述与 `folder_tags`。 | 1 万未变文件 `stat` 约 0.1~0.3 秒；千级变动认领在 1 秒内完成 |

> 兜底扩展：日常全部元数据仅存 `quickstash.db`；若未来需单独导出某图集文件夹给他人，可按需提供手动菜单导出纯文本 JSON 清单（不含缩略图）。
