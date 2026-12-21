-- MVP 1: Unified self-referencing bookmarks table (sites and pages share one ID space).
-- parent_id IS NULL represents a domain-level site root; a non-NULL parent_id points to
-- the owning site row. Foreign keys are intentionally omitted and handled in Go transactions.

CREATE TABLE IF NOT EXISTS bookmarks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    parent_id   INTEGER,
    domain      TEXT NOT NULL COLLATE NOCASE,
    url         TEXT NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    favicon_key TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'active'
                CHECK (status IN ('inbox', 'active', 'archived')),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

-- Enforce case-insensitive domain uniqueness only on site roots while allowing
-- arbitrary child pages under the same domain.
CREATE UNIQUE INDEX IF NOT EXISTS idx_bookmarks_site_domain
    ON bookmarks(domain) WHERE parent_id IS NULL;

CREATE INDEX IF NOT EXISTS idx_bookmarks_parent_status
    ON bookmarks(parent_id, status);

CREATE INDEX IF NOT EXISTS idx_bookmarks_url
    ON bookmarks(url);
