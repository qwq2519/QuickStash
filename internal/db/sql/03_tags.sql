-- MVP 1: Unified tag dictionary and per-domain tag join tables.
-- Tag names use SQLite's default BINARY collation (case-sensitive, e.g. "goland" and "Goland"
-- can coexist) and store flat "::"-delimited multi-level names for frontend tree display.

CREATE TABLE IF NOT EXISTS tags (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS site_tags (
    site_id INTEGER NOT NULL,
    tag_id  INTEGER NOT NULL,
    PRIMARY KEY (site_id, tag_id)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_site_tags_tag
    ON site_tags(tag_id, site_id);

CREATE TABLE IF NOT EXISTS page_tags (
    page_id INTEGER NOT NULL,
    tag_id  INTEGER NOT NULL,
    PRIMARY KEY (page_id, tag_id)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_page_tags_tag
    ON page_tags(tag_id, page_id);
