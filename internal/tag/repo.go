package tag

import (
	"context"
	"database/sql"
	"fmt"

	"quickstash/internal/db"
)

// indexSnapshot holds the complete SQLite state loaded into the in-memory tag index at startup.
type indexSnapshot struct {
	tags           []Tag
	bookmarkParent map[int64]int64
	bookmarkTagIDs map[int64][]int64
}

type repo struct {
	db *db.DB
}

func newRepo(database *db.DB) *repo {
	return &repo{db: database}
}

func requireSupportedEntity(et EntityType) error {
	if et != EntityBookmark {
		return fmt.Errorf("%w: %q", ErrInvalidEntityType, et)
	}
	return nil
}

// --- Snapshot ---

// loadSnapshot reads all tag dictionary entries, bookmark parent links, and tag join
// rows in one pass to hydrate or rebuild the in-memory index.
func (r *repo) loadSnapshot(ctx context.Context, q db.DBTX) (indexSnapshot, error) {
	tags, err := r.loadAllTags(ctx, q)
	if err != nil {
		return indexSnapshot{}, err
	}
	bookmarkParent, err := r.loadAllBookmarkParents(ctx, q)
	if err != nil {
		return indexSnapshot{}, err
	}
	bookmarkTagIDs, err := r.loadTagPairs(
		ctx, q,
		`SELECT bookmark_id, tag_id FROM bookmark_tags ORDER BY bookmark_id ASC, tag_id ASC;`,
		"bookmark tags",
	)
	if err != nil {
		return indexSnapshot{}, err
	}
	return indexSnapshot{
		tags:           tags,
		bookmarkParent: bookmarkParent,
		bookmarkTagIDs: bookmarkTagIDs,
	}, nil
}

func (r *repo) loadAllTags(ctx context.Context, q db.DBTX) ([]Tag, error) {
	tags, err := db.QueryAll(ctx, q, `SELECT id, name, created_at FROM tags ORDER BY name ASC;`, scanTag)
	if err != nil {
		return nil, fmt.Errorf("load all tags: %w", err)
	}
	return tags, nil
}

func (r *repo) loadAllBookmarkParents(ctx context.Context, q db.DBTX) (map[int64]int64, error) {
	pairs, err := db.QueryAll(ctx, q, `SELECT id, COALESCE(parent_id, 0) FROM bookmarks ORDER BY id ASC;`, scanIDPair)
	if err != nil {
		return nil, fmt.Errorf("load bookmark parent mappings: %w", err)
	}
	out := make(map[int64]int64, len(pairs))
	for _, p := range pairs {
		out[p.first] = p.second
	}
	return out, nil
}

func (r *repo) loadTagPairs(ctx context.Context, q db.DBTX, query, label string) (map[int64][]int64, error) {
	pairs, err := db.QueryAll(ctx, q, query, scanIDPair)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", label, err)
	}
	out := make(map[int64][]int64)
	for _, p := range pairs {
		out[p.first] = append(out[p.first], p.second)
	}
	return out, nil
}

// --- Tag CRUD ---

func (r *repo) getTagByID(ctx context.Context, q db.DBTX, id int64) (Tag, error) {
	t, found, err := db.QueryOne(ctx, q, `SELECT id, name, created_at FROM tags WHERE id = ?;`, scanTag, id)
	if err != nil {
		return Tag{}, fmt.Errorf("get tag id=%d: %w", id, err)
	}
	if !found {
		return Tag{}, fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return t, nil
}

func (r *repo) createTag(ctx context.Context, exec db.DBTX, name string, now int64) (Tag, error) {
	res, err := exec.ExecContext(ctx, `INSERT INTO tags (name, created_at) VALUES (?, ?);`, name, now)
	if err != nil {
		if db.IsUniqueErr(err) {
			return Tag{}, fmt.Errorf("%w: %q", ErrAlreadyExists, name)
		}
		return Tag{}, fmt.Errorf("insert tag %q: %w", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Tag{}, fmt.Errorf("read inserted tag id for %q: %w", name, err)
	}
	return Tag{ID: id, Name: name, CreatedAt: now}, nil
}

// ensureTagsTx batch-inserts any missing tags and reads back all requested tags
// in name-ascending order using two flat queries instead of per-tag inserts.
func (r *repo) ensureTagsTx(ctx context.Context, tx *sql.Tx, names []string, now int64) ([]Tag, error) {
	if len(names) == 0 {
		return []Tag{}, nil
	}

	args := make([]any, 0, len(names)*2)
	for _, name := range names {
		args = append(args, name, now)
	}
	insertStmt := fmt.Sprintf(
		`INSERT OR IGNORE INTO tags (name, created_at) VALUES %s;`,
		db.PairPlaceholders(len(names)),
	)
	if _, err := tx.ExecContext(ctx, insertStmt, args...); err != nil {
		return nil, fmt.Errorf("batch insert tags: %w", err)
	}
	return r.getTagsByNames(ctx, tx, names)
}

func (r *repo) getTagsByNames(ctx context.Context, q db.DBTX, names []string) ([]Tag, error) {
	if len(names) == 0 {
		return []Tag{}, nil
	}

	stmt := fmt.Sprintf(
		`SELECT id, name, created_at FROM tags WHERE name IN (%s) ORDER BY name ASC;`,
		db.Placeholders(len(names)),
	)
	tags, err := db.QueryAll(ctx, q, stmt, scanTag, db.ToAnyArgs(names)...)
	if err != nil {
		return nil, fmt.Errorf("query tags by names: %w", err)
	}
	return tags, nil
}

func (r *repo) renameTag(ctx context.Context, exec db.DBTX, id int64, newName string) (Tag, error) {
	res, err := exec.ExecContext(ctx, `UPDATE tags SET name = ? WHERE id = ?;`, newName, id)
	if err != nil {
		if db.IsUniqueErr(err) {
			return Tag{}, fmt.Errorf("%w: %q already exists, use merge instead", ErrAlreadyExists, newName)
		}
		return Tag{}, fmt.Errorf("rename tag id=%d to %q: %w", id, newName, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Tag{}, fmt.Errorf("check renamed tag rows: %w", err)
	}
	if affected == 0 {
		return Tag{}, fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return r.getTagByID(ctx, exec, id)
}

func (r *repo) mergeTagsTx(ctx context.Context, tx *sql.Tx, sourceID, targetID int64) (Tag, error) {
	if _, err := r.getTagByID(ctx, tx, sourceID); err != nil {
		return Tag{}, err
	}
	target, err := r.getTagByID(ctx, tx, targetID)
	if err != nil {
		return Tag{}, err
	}

	// Rebind with INSERT OR IGNORE to deduplicate entities that already carry both
	// tags, then delete source rows and the source tag itself.
	// TODO(media-library): rebind/clear additional entity join tables when MVP 2 adds folder/media tags.
	if _, err := tx.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO bookmark_tags (bookmark_id, tag_id) SELECT bookmark_id, ? FROM bookmark_tags WHERE tag_id = ?;`,
		targetID,
		sourceID,
	); err != nil {
		return Tag{}, fmt.Errorf("rebind bookmark_tags from %d to %d: %w", sourceID, targetID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tags WHERE tag_id = ?;`, sourceID); err != nil {
		return Tag{}, fmt.Errorf("clear bookmark_tags for tag %d: %w", sourceID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE id = ?;`, sourceID); err != nil {
		return Tag{}, fmt.Errorf("delete merged source tag %d: %w", sourceID, err)
	}
	return target, nil
}

func (r *repo) deleteTagTx(ctx context.Context, tx *sql.Tx, id int64) error {
	// Schema runs with foreign_keys = OFF; clean up join rows explicitly.
	// TODO(media-library): also delete from folder/media join tables once introduced.
	if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tags WHERE tag_id = ?;`, id); err != nil {
		return fmt.Errorf("delete bookmark_tags for tag %d: %w", id, err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE id = ?;`, id)
	if err != nil {
		return fmt.Errorf("delete tag %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted tag rows: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return nil
}

func (r *repo) pruneUnusedTags(ctx context.Context, exec db.DBTX) (int64, error) {
	// TODO(media-library): include NOT EXISTS checks for folder/media join tables once introduced.
	const stmt = `
		DELETE FROM tags
		WHERE NOT EXISTS (SELECT 1 FROM bookmark_tags WHERE bookmark_tags.tag_id = tags.id);`

	res, err := exec.ExecContext(ctx, stmt)
	if err != nil {
		return 0, fmt.Errorf("prune unused tags: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read pruned tag count: %w", err)
	}
	return affected, nil
}

// --- Entity Tag Bindings ---

// setEntityTagsTx verifies owner existence, creates missing tags on demand, replaces
// direct bindings, and returns the resolved tags plus the parentID (0 for site roots)
// so callers can sync the in-memory index after commit.
func (r *repo) setEntityTagsTx(
	ctx context.Context,
	tx *sql.Tx,
	entityType EntityType,
	entityID int64,
	names []string,
	now int64,
) ([]Tag, int64, error) {
	if err := requireSupportedEntity(entityType); err != nil {
		return nil, 0, err
	}

	// Without SQLite foreign keys, verify the owner exists before writing join rows.
	// TODO(media-library): branch by entityType when MVP 2 adds folder/media tag tables.
	parentID, found, err := db.QueryOne(ctx, tx, `SELECT COALESCE(parent_id, 0) FROM bookmarks WHERE id = ?;`, db.ScanScalar[int64], entityID)
	if err != nil {
		return nil, 0, fmt.Errorf("check %s id=%d existence: %w", entityType, entityID, err)
	}
	if !found {
		return nil, 0, fmt.Errorf("%w: %s id=%d", ErrEntityNotFound, entityType, entityID)
	}

	tags, err := r.ensureTagsTx(ctx, tx, names, now)
	if err != nil {
		return nil, 0, err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tags WHERE bookmark_id = ?;`, entityID); err != nil {
		return nil, 0, fmt.Errorf("clear bookmark_tags for bookmark_id=%d: %w", entityID, err)
	}

	if len(tags) > 0 {
		args := make([]any, 0, len(tags)*2)
		for _, t := range tags {
			args = append(args, entityID, t.ID)
		}
		stmt := fmt.Sprintf(
			`INSERT INTO bookmark_tags (bookmark_id, tag_id) VALUES %s;`,
			db.PairPlaceholders(len(tags)),
		)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return nil, 0, fmt.Errorf("batch bind tags to %s %d: %w", entityType, entityID, err)
		}
	}
	return tags, parentID, nil
}

func (r *repo) deleteEntityTags(ctx context.Context, exec db.DBTX, entityType EntityType, entityID int64) error {
	if err := requireSupportedEntity(entityType); err != nil {
		return err
	}
	if _, err := exec.ExecContext(ctx, `DELETE FROM bookmark_tags WHERE bookmark_id = ?;`, entityID); err != nil {
		return fmt.Errorf("delete bookmark_tags for bookmark_id=%d: %w", entityID, err)
	}
	return nil
}

// --- Row Scanners ---

type idPair struct {
	first  int64
	second int64
}

func scanTag(s db.RowScanner) (Tag, error) {
	var t Tag
	err := s.Scan(&t.ID, &t.Name, &t.CreatedAt)
	return t, err
}

func scanIDPair(s db.RowScanner) (idPair, error) {
	var p idPair
	err := s.Scan(&p.first, &p.second)
	return p, err
}
