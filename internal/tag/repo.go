package tag

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"quickstash/internal/db"
)

// dbtx abstracts *sql.DB and *sql.Tx so single-statement helpers work without
// opening a transaction while remaining composable inside multi-step transactions.
type dbtx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// indexSnapshot holds the complete SQLite state loaded into the in-memory tag index at startup.
type indexSnapshot struct {
	tags       []Tag
	siteIDs    []int64
	siteTagIDs map[int64][]int64
	pageSite   map[int64]int64
	pageTagIDs map[int64][]int64
}

type repo struct {
	db *db.DB
}

func newRepo(database *db.DB) *repo {
	return &repo{db: database}
}

func validateEntityRef(et EntityType, entityID int64) (joinTable, entityCol string, err error) {
	switch et {
	case EntitySite:
		joinTable, entityCol = "site_tags", "site_id"
	case EntityPage:
		joinTable, entityCol = "page_tags", "page_id"
	default:
		return "", "", fmt.Errorf("%w: %q", ErrInvalidEntityType, et)
	}
	if entityID <= 0 {
		return "", "", fmt.Errorf("%w: %d", ErrInvalidEntityID, entityID)
	}
	return joinTable, entityCol, nil
}

// loadSnapshot reads all tag dictionary entries, entity IDs, page->site ownership,
// and tag join rows in one pass to hydrate or rebuild the in-memory index.
func (r *repo) loadSnapshot(ctx context.Context, q dbtx) (indexSnapshot, error) {
	tags, err := r.loadAllTags(ctx, q)
	if err != nil {
		return indexSnapshot{}, err
	}
	siteIDs, err := r.loadAllSiteIDs(ctx, q)
	if err != nil {
		return indexSnapshot{}, err
	}
	siteTagIDs, err := r.loadTagPairs(ctx, q, `SELECT site_id, tag_id FROM site_tags ORDER BY site_id ASC, tag_id ASC;`, "site tags")
	if err != nil {
		return indexSnapshot{}, err
	}
	pageSite, err := r.loadAllPageSites(ctx, q)
	if err != nil {
		return indexSnapshot{}, err
	}
	pageTagIDs, err := r.loadTagPairs(ctx, q, `SELECT page_id, tag_id FROM page_tags ORDER BY page_id ASC, tag_id ASC;`, "page tags")
	if err != nil {
		return indexSnapshot{}, err
	}
	return indexSnapshot{
		tags:       tags,
		siteIDs:    siteIDs,
		siteTagIDs: siteTagIDs,
		pageSite:   pageSite,
		pageTagIDs: pageTagIDs,
	}, nil
}

func (r *repo) loadAllTags(ctx context.Context, q dbtx) ([]Tag, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, created_at FROM tags ORDER BY name ASC;`)
	if err != nil {
		return nil, fmt.Errorf("load all tags: %w", err)
	}
	defer rows.Close()
	return scanTags(rows, "load all tags")
}

func (r *repo) loadAllSiteIDs(ctx context.Context, q dbtx) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM sites ORDER BY id ASC;`)
	if err != nil {
		return nil, fmt.Errorf("load site ids: %w", err)
	}
	defer rows.Close()

	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan site id: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate site ids: %w", err)
	}
	return out, nil
}

func (r *repo) loadAllPageSites(ctx context.Context, q dbtx) (map[int64]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, site_id FROM pages ORDER BY id ASC;`)
	if err != nil {
		return nil, fmt.Errorf("load page site mappings: %w", err)
	}
	defer rows.Close()

	out := make(map[int64]int64)
	for rows.Next() {
		var pageID, siteID int64
		if err := rows.Scan(&pageID, &siteID); err != nil {
			return nil, fmt.Errorf("scan page site mapping: %w", err)
		}
		out[pageID] = siteID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate page site mappings: %w", err)
	}
	return out, nil
}

func (r *repo) loadTagPairs(ctx context.Context, q dbtx, query, label string) (map[int64][]int64, error) {
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", label, err)
	}
	defer rows.Close()

	out := make(map[int64][]int64)
	for rows.Next() {
		var entityID, tagID int64
		if err := rows.Scan(&entityID, &tagID); err != nil {
			return nil, fmt.Errorf("scan %s: %w", label, err)
		}
		out[entityID] = append(out[entityID], tagID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", label, err)
	}
	return out, nil
}

func (r *repo) getTagByID(ctx context.Context, q dbtx, id int64) (Tag, error) {
	var t Tag
	err := q.QueryRowContext(ctx, `SELECT id, name, created_at FROM tags WHERE id = ?;`, id).
		Scan(&t.ID, &t.Name, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Tag{}, fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	if err != nil {
		return Tag{}, fmt.Errorf("get tag id=%d: %w", id, err)
	}
	return t, nil
}

func (r *repo) createTag(ctx context.Context, exec dbtx, name string, now int64) (Tag, error) {
	res, err := exec.ExecContext(ctx, `INSERT INTO tags (name, created_at) VALUES (?, ?);`, name, now)
	if err != nil {
		if isUniqueConstraintErr(err) {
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
		pairPlaceholders(len(names)),
	)
	if _, err := tx.ExecContext(ctx, insertStmt, args...); err != nil {
		return nil, fmt.Errorf("batch insert tags: %w", err)
	}
	return r.getTagsByNames(ctx, tx, names)
}

func (r *repo) getTagsByNames(ctx context.Context, q dbtx, names []string) ([]Tag, error) {
	if len(names) == 0 {
		return []Tag{}, nil
	}

	args := make([]any, len(names))
	for i, n := range names {
		args[i] = n
	}
	stmt := fmt.Sprintf(
		`SELECT id, name, created_at FROM tags WHERE name IN (%s) ORDER BY name ASC;`,
		placeholders(len(names)),
	)
	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, fmt.Errorf("query tags by names: %w", err)
	}
	defer rows.Close()
	return scanTags(rows, "tags by names")
}

func (r *repo) renameTag(ctx context.Context, exec dbtx, id int64, newName string) (Tag, error) {
	res, err := exec.ExecContext(ctx, `UPDATE tags SET name = ? WHERE id = ?;`, newName, id)
	if err != nil {
		if isUniqueConstraintErr(err) {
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
	if sourceID == targetID {
		return Tag{}, ErrSameTag
	}
	if _, err := r.getTagByID(ctx, tx, sourceID); err != nil {
		return Tag{}, err
	}
	target, err := r.getTagByID(ctx, tx, targetID)
	if err != nil {
		return Tag{}, err
	}

	// Rebind each join table with INSERT OR IGNORE to deduplicate entities that
	// already carry both tags, then delete source rows and the source tag itself.
	for _, spec := range []struct{ table, col string }{
		{"site_tags", "site_id"},
		{"page_tags", "page_id"},
	} {
		rebind := fmt.Sprintf(
			`INSERT OR IGNORE INTO %s (%s, tag_id) SELECT %s, ? FROM %s WHERE tag_id = ?;`,
			spec.table, spec.col, spec.col, spec.table,
		)
		if _, err := tx.ExecContext(ctx, rebind, targetID, sourceID); err != nil {
			return Tag{}, fmt.Errorf("rebind %s from %d to %d: %w", spec.table, sourceID, targetID, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE tag_id = ?;`, spec.table), sourceID); err != nil {
			return Tag{}, fmt.Errorf("clear %s for tag %d: %w", spec.table, sourceID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE id = ?;`, sourceID); err != nil {
		return Tag{}, fmt.Errorf("delete merged source tag %d: %w", sourceID, err)
	}
	return target, nil
}

func (r *repo) deleteTagTx(ctx context.Context, tx *sql.Tx, id int64) error {
	// Schema runs with foreign_keys = OFF; clean up all join tables explicitly.
	for _, table := range []string{"site_tags", "page_tags"} {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE tag_id = ?;`, table), id); err != nil {
			return fmt.Errorf("delete %s for tag %d: %w", table, id, err)
		}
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

func (r *repo) pruneUnusedTags(ctx context.Context, exec dbtx) (int64, error) {
	const stmt = `
		DELETE FROM tags
		WHERE NOT EXISTS (SELECT 1 FROM site_tags WHERE site_tags.tag_id = tags.id)
		  AND NOT EXISTS (SELECT 1 FROM page_tags WHERE page_tags.tag_id = tags.id);`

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

// setEntityTagsTx verifies owner existence, creates missing tags on demand, replaces
// direct bindings, and returns the resolved tags plus the owning siteID (for pages,
// its parent site_id; for sites, entityID itself) so callers can sync memory on commit.
func (r *repo) setEntityTagsTx(
	ctx context.Context,
	tx *sql.Tx,
	entityType EntityType,
	entityID int64,
	names []string,
	now int64,
) ([]Tag, int64, error) {
	joinTable, entityCol, err := validateEntityRef(entityType, entityID)
	if err != nil {
		return nil, 0, err
	}

	// Without SQLite foreign keys, verify the owner exists before writing join rows.
	var ownerSiteID int64
	switch entityType {
	case EntitySite:
		err = tx.QueryRowContext(ctx, `SELECT id FROM sites WHERE id = ?;`, entityID).Scan(&ownerSiteID)
	case EntityPage:
		err = tx.QueryRowContext(ctx, `SELECT site_id FROM pages WHERE id = ?;`, entityID).Scan(&ownerSiteID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, fmt.Errorf("%w: %s id=%d", ErrEntityNotFound, entityType, entityID)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("check %s id=%d existence: %w", entityType, entityID, err)
	}

	tags, err := r.ensureTagsTx(ctx, tx, names, now)
	if err != nil {
		return nil, 0, err
	}

	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s = ?;`, joinTable, entityCol), entityID); err != nil {
		return nil, 0, fmt.Errorf("clear %s for %s=%d: %w", joinTable, entityCol, entityID, err)
	}

	if len(tags) > 0 {
		args := make([]any, 0, len(tags)*2)
		for _, t := range tags {
			args = append(args, entityID, t.ID)
		}
		stmt := fmt.Sprintf(
			`INSERT INTO %s (%s, tag_id) VALUES %s;`,
			joinTable, entityCol, pairPlaceholders(len(tags)),
		)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return nil, 0, fmt.Errorf("batch bind tags to %s %d: %w", entityType, entityID, err)
		}
	}
	return tags, ownerSiteID, nil
}

func (r *repo) deleteEntityTags(ctx context.Context, exec dbtx, entityType EntityType, entityID int64) error {
	joinTable, entityCol, err := validateEntityRef(entityType, entityID)
	if err != nil {
		return err
	}
	if _, err := exec.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s = ?;`, joinTable, entityCol), entityID); err != nil {
		return fmt.Errorf("delete %s for %s=%d: %w", joinTable, entityCol, entityID, err)
	}
	return nil
}

func scanTags(rows *sql.Rows, label string) ([]Tag, error) {
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan %s: %w", label, err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", label, err)
	}
	return out, nil
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

func pairPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("(?,?),", n-1) + "(?,?)"
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	type sqliteCoded interface {
		Code() int
	}
	var coded sqliteCoded
	if errors.As(err, &coded) && coded.Code() == 2067 { // SQLITE_CONSTRAINT_UNIQUE
		return true
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}
