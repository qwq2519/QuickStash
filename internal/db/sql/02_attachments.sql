-- MVP 1: Managed pure-file attachments mounted under a site or page.
-- Attachments do not carry independent tags; rel_path is relative to QuickStashData/.

CREATE TABLE IF NOT EXISTS attachments (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type    TEXT NOT NULL CHECK (owner_type IN ('site', 'page')),
    owner_id      INTEGER NOT NULL,
    rel_path      TEXT NOT NULL UNIQUE,
    original_name TEXT NOT NULL,
    mime_type     TEXT NOT NULL DEFAULT '',
    file_size     INTEGER NOT NULL DEFAULT 0,
    note          TEXT NOT NULL DEFAULT '',
    sort_order    INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_attachments_owner
    ON attachments(owner_type, owner_id);
