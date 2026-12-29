-- MVP 1: Managed pure-file attachments mounted under bookmarks.
-- Attachments carry no independent tags; rel_path is relative to QuickStashData/.
-- Deleting a bookmark or attachment removes its managed disk copy after transaction commit.

CREATE TABLE IF NOT EXISTS attachments (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    bookmark_id   INTEGER NOT NULL,
    rel_path      TEXT NOT NULL UNIQUE,
    original_name TEXT NOT NULL,
    file_size     INTEGER NOT NULL DEFAULT 0,
    description   TEXT NOT NULL DEFAULT '',
    sort_order    INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX IF NOT EXISTS idx_attachments_bookmark
    ON attachments(bookmark_id);
