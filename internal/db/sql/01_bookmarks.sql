-- MVP 1: Flat bookmarks table and shared per-domain favicon cache.
-- Sites are not stored as separate parent rows; the frontend groups bookmarks dynamically by domain.
-- Foreign keys are intentionally omitted and handled explicitly in Go transactions.

CREATE TABLE IF NOT EXISTS bookmarks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    url         TEXT NOT NULL,
    domain      TEXT NOT NULL COLLATE NOCASE,
    title       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_bookmarks_domain ON bookmarks(domain);
CREATE INDEX IF NOT EXISTS idx_bookmarks_url    ON bookmarks(url);

CREATE TABLE IF NOT EXISTS domain_icons (
    domain   TEXT PRIMARY KEY COLLATE NOCASE,
    icon_key TEXT NOT NULL
) STRICT;
