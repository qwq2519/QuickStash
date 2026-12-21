-- MVP 1: Unified tag dictionary and bookmark tag join table.
-- Tag names use SQLite's default BINARY collation (case-sensitive, e.g. "goland" and "Goland"
-- can coexist) and store flat "::"-delimited multi-level names for frontend tree display.

CREATE TABLE IF NOT EXISTS tags (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS bookmark_tags (
    bookmark_id INTEGER NOT NULL,
    tag_id      INTEGER NOT NULL,
    PRIMARY KEY (bookmark_id, tag_id)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_bookmark_tags_tag
    ON bookmark_tags(tag_id, bookmark_id);
