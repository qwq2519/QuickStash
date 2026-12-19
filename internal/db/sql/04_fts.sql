-- MVP 1: External-content FTS5 virtual tables and triggers for automatic sync.
-- Note: SQLite virtual tables do not support the STRICT keyword.

CREATE VIRTUAL TABLE IF NOT EXISTS sites_fts USING fts5(
    title,
    description,
    domain,
    content='sites',
    content_rowid='id',
    tokenize='trigram'
);

CREATE TRIGGER IF NOT EXISTS trg_sites_fts_insert
AFTER INSERT ON sites BEGIN
    INSERT INTO sites_fts(rowid, title, description, domain)
    VALUES (new.id, new.title, new.description, new.domain);
END;

CREATE TRIGGER IF NOT EXISTS trg_sites_fts_delete
AFTER DELETE ON sites BEGIN
    INSERT INTO sites_fts(sites_fts, rowid, title, description, domain)
    VALUES ('delete', old.id, old.title, old.description, old.domain);
END;

CREATE TRIGGER IF NOT EXISTS trg_sites_fts_update
AFTER UPDATE OF title, description, domain ON sites BEGIN
    INSERT INTO sites_fts(sites_fts, rowid, title, description, domain)
    VALUES ('delete', old.id, old.title, old.description, old.domain);
    INSERT INTO sites_fts(rowid, title, description, domain)
    VALUES (new.id, new.title, new.description, new.domain);
END;

CREATE VIRTUAL TABLE IF NOT EXISTS pages_fts USING fts5(
    title,
    description,
    url,
    content='pages',
    content_rowid='id',
    tokenize='trigram'
);

CREATE TRIGGER IF NOT EXISTS trg_pages_fts_insert
AFTER INSERT ON pages BEGIN
    INSERT INTO pages_fts(rowid, title, description, url)
    VALUES (new.id, new.title, new.description, new.url);
END;

CREATE TRIGGER IF NOT EXISTS trg_pages_fts_delete
AFTER DELETE ON pages BEGIN
    INSERT INTO pages_fts(pages_fts, rowid, title, description, url)
    VALUES ('delete', old.id, old.title, old.description, old.url);
END;

CREATE TRIGGER IF NOT EXISTS trg_pages_fts_update
AFTER UPDATE OF title, description, url ON pages BEGIN
    INSERT INTO pages_fts(pages_fts, rowid, title, description, url)
    VALUES ('delete', old.id, old.title, old.description, old.url);
    INSERT INTO pages_fts(rowid, title, description, url)
    VALUES (new.id, new.title, new.description, new.url);
END;
