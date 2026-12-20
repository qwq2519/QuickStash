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

type repo struct {
	db *db.DB
}

func newRepo(database *db.DB) *repo {
	return &repo{db: database}
}

func validateEntityRef(et EntityType, entityID int64) (joinTable, entityCol, ownerTable string, err error) {
	switch et {
	case EntitySite:
		joinTable, entityCol, ownerTable = "site_tags", "site_id", "sites"
	case EntityPage:
		joinTable, entityCol, ownerTable = "page_tags", "page_id", "pages"
	default:
		return "", "", "", fmt.Errorf("%w: %q", ErrInvalidEntityType, et)
	}
	if entityID <= 0 {
		return "", "", "", fmt.Errorf("%w: %d", ErrInvalidEntityID, entityID)
	}
	return joinTable, entityCol, ownerTable, nil
}

func (r *repo) listTagRefInfos(ctx context.Context, q dbtx) ([]TagRefInfo, error) {
	// Pre-aggregate each join table in a subquery to avoid Cartesian row multiplication.
	const stmt = `
		SELECT
			t.id,
			t.name,
			t.created_at,
			COALESCE(st.cnt, 0) AS site_count,
			COALESCE(pt.cnt, 0) AS page_count
		FROM tags t
		LEFT JOIN (
			SELECT tag_id, COUNT(*) AS cnt FROM site_tags GROUP BY tag_id
		) st ON st.tag_id = t.id
		LEFT JOIN (
			SELECT tag_id, COUNT(*) AS cnt FROM page_tags GROUP BY tag_id
		) pt ON pt.tag_id = t.id
		ORDER BY t.name ASC;`

	rows, err := q.QueryContext(ctx, stmt)
	if err != nil {
		return nil, fmt.Errorf("list tag ref infos: %w", err)
	}
	defer rows.Close()

	out := []TagRefInfo{}
	for rows.Next() {
		var item TagRefInfo
		if err := rows.Scan(&item.ID, &item.Name, &item.CreatedAt, &item.SiteCount, &item.PageCount); err != nil {
			return nil, fmt.Errorf("scan tag ref info: %w", err)
		}
		item.RefCount = item.SiteCount + item.PageCount
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tag ref infos: %w", err)
	}
	return out, nil
}

func (r *repo) loadAllTags(ctx context.Context, q dbtx) ([]Tag, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, created_at FROM tags ORDER BY name ASC;`)
	if err != nil {
		return nil, fmt.Errorf("load all tags: %w", err)
	}
	defer rows.Close()
	return scanTags(rows, "load all tags")
}

func (r *repo) loadAllSiteTagIDs(ctx context.Context, q dbtx) (map[int64][]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT site_id, tag_id FROM site_tags ORDER BY site_id ASC, tag_id ASC;`)
	if err != nil {
		return nil, fmt.Errorf("load site tags: %w", err)
	}
	defer rows.Close()

	out := make(map[int64][]int64)
	for rows.Next() {
		var siteID, tagID int64
		if err := rows.Scan(&siteID, &tagID); err != nil {
			return nil, fmt.Errorf("scan site tag: %w", err)
		}
		out[siteID] = append(out[siteID], tagID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate site tags: %w", err)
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

func (r *repo) setEntityTagsTx(
	ctx context.Context,
	tx *sql.Tx,
	entityType EntityType,
	entityID int64,
	names []string,
	now int64,
) ([]Tag, error) {
	joinTable, entityCol, ownerTable, err := validateEntityRef(entityType, entityID)
	if err != nil {
		return nil, err
	}

	// Without SQLite foreign keys, verify the owner exists before writing join rows.
	var exists int
	err = tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT 1 FROM %s WHERE id = ?;`, ownerTable), entityID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s id=%d", ErrEntityNotFound, entityType, entityID)
	}
	if err != nil {
		return nil, fmt.Errorf("check %s id=%d existence: %w", ownerTable, entityID, err)
	}

	tags, err := r.ensureTagsTx(ctx, tx, names, now)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s = ?;`, joinTable, entityCol), entityID); err != nil {
		return nil, fmt.Errorf("clear %s for %s=%d: %w", joinTable, entityCol, entityID, err)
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
			return nil, fmt.Errorf("batch bind tags to %s %d: %w", entityType, entityID, err)
		}
	}
	return tags, nil
}

func (r *repo) deleteEntityTags(ctx context.Context, exec dbtx, entityType EntityType, entityID int64) error {
	joinTable, entityCol, _, err := validateEntityRef(entityType, entityID)
	if err != nil {
		return err
	}
	if _, err := exec.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s = ?;`, joinTable, entityCol), entityID); err != nil {
		return fmt.Errorf("delete %s for %s=%d: %w", joinTable, entityCol, entityID, err)
	}
	return nil
}

func (r *repo) getEntityOwnTags(ctx context.Context, q dbtx, entityType EntityType, entityID int64) ([]Tag, error) {
	joinTable, entityCol, _, err := validateEntityRef(entityType, entityID)
	if err != nil {
		return nil, err
	}

	stmt := fmt.Sprintf(`
		SELECT t.id, t.name, t.created_at
		FROM %s j
		INNER JOIN tags t ON t.id = j.tag_id
		WHERE j.%s = ?
		ORDER BY t.name ASC;`, joinTable, entityCol)

	rows, err := q.QueryContext(ctx, stmt, entityID)
	if err != nil {
		return nil, fmt.Errorf("get own tags for %s %d: %w", entityType, entityID, err)
	}
	defer rows.Close()
	return scanTags(rows, fmt.Sprintf("own tags for %s %d", entityType, entityID))
}

func (r *repo) getSiteTagIDs(ctx context.Context, q dbtx, siteID int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT tag_id FROM site_tags WHERE site_id = ? ORDER BY tag_id ASC;`, siteID)
	if err != nil {
		return nil, fmt.Errorf("get tag ids for site %d: %w", siteID, err)
	}
	defer rows.Close()

	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan tag id for site %d: %w", siteID, err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tag ids for site %d: %w", siteID, err)
	}
	return out, nil
}

func (r *repo) getPageSiteID(ctx context.Context, q dbtx, pageID int64) (int64, error) {
	if pageID <= 0 {
		return 0, fmt.Errorf("%w: %d", ErrInvalidEntityID, pageID)
	}
	var siteID int64
	err := q.QueryRowContext(ctx, `SELECT site_id FROM pages WHERE id = ?;`, pageID).Scan(&siteID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: page id=%d", ErrEntityNotFound, pageID)
	}
	if err != nil {
		return 0, fmt.Errorf("get site_id for page %d: %w", pageID, err)
	}
	return siteID, nil
}

func (r *repo) getPageOwnTagsBatch(ctx context.Context, q dbtx, pageIDs []int64) (map[int64][]Tag, error) {
	result := make(map[int64][]Tag, len(pageIDs))
	if len(pageIDs) == 0 {
		return result, nil
	}

	args := make([]any, len(pageIDs))
	for i, id := range pageIDs {
		args[i] = id
	}
	stmt := fmt.Sprintf(`
		SELECT pt.page_id, t.id, t.name, t.created_at
		FROM page_tags pt
		INNER JOIN tags t ON t.id = pt.tag_id
		WHERE pt.page_id IN (%s)
		ORDER BY pt.page_id ASC, t.name ASC;`, placeholders(len(pageIDs)))

	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, fmt.Errorf("batch get page own tags: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var pageID int64
		var t Tag
		if err := rows.Scan(&pageID, &t.ID, &t.Name, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan batch page own tag: %w", err)
		}
		result[pageID] = append(result[pageID], t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate batch page own tags: %w", err)
	}
	return result, nil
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
