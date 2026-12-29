-- MVP 1: Bookmark-domain isolated tag dictionary and join table.
-- Tag names are lowercased by Go before write and store flat "::"-delimited multi-level names
-- for frontend tree rendering.

CREATE TABLE IF NOT EXISTS bookmark_tags (
    id   INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE
) STRICT;

CREATE TABLE IF NOT EXISTS bookmark_tag_map (
    bookmark_id INTEGER NOT NULL,
    tag_id      INTEGER NOT NULL,
    PRIMARY KEY (bookmark_id, tag_id)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_bookmark_tag_map_tag
    ON bookmark_tag_map(tag_id, bookmark_id);
