-- MVP 1: External-content FTS5 virtual table and triggers for unified bookmark search.
-- Note: SQLite virtual tables do not support the STRICT keyword.

CREATE VIRTUAL TABLE IF NOT EXISTS bookmarks_fts USING fts5(
    title,
    description,
    domain,
    url,
    content='bookmarks',
    content_rowid='id',
    tokenize='trigram'
);

CREATE TRIGGER IF NOT EXISTS trg_bookmarks_fts_insert
AFTER INSERT ON bookmarks BEGIN
    INSERT INTO bookmarks_fts(rowid, title, description, domain, url)
    VALUES (new.id, new.title, new.description, new.domain, new.url);
END;

CREATE TRIGGER IF NOT EXISTS trg_bookmarks_fts_delete
AFTER DELETE ON bookmarks BEGIN
    INSERT INTO bookmarks_fts(bookmarks_fts, rowid, title, description, domain, url)
    VALUES ('delete', old.id, old.title, old.description, old.domain, old.url);
END;

CREATE TRIGGER IF NOT EXISTS trg_bookmarks_fts_update
AFTER UPDATE OF title, description, domain, url ON bookmarks BEGIN
    INSERT INTO bookmarks_fts(bookmarks_fts, rowid, title, description, domain, url)
    VALUES ('delete', old.id, old.title, old.description, old.domain, old.url);
    INSERT INTO bookmarks_fts(rowid, title, description, domain, url)
    VALUES (new.id, new.title, new.description, new.domain, new.url);
END;
