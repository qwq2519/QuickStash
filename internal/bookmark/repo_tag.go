package bookmark

import (
	"context"
	"database/sql"
	"fmt"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

// --- Bookmark Tag Dictionary CRUD ---

func (r *repo) listTagsWithCount(ctx context.Context, q db.DBTX) ([]tag.RefInfo, error) {
	const query = `
		SELECT t.id, t.name, COUNT(m.bookmark_id) AS ref_count
		FROM bookmark_tags t
		LEFT JOIN bookmark_tag_map m ON m.tag_id = t.id
		GROUP BY t.id
		ORDER BY t.name ASC;`

	rows, err := db.QueryAll(ctx, q, query, scanTagRefInfo)
	if err != nil {
		return nil, fmt.Errorf("list bookmark tags with count: %w", err)
	}
	return rows, nil
}

func (r *repo) listAllTags(ctx context.Context, q db.DBTX) ([]tag.Tag, error) {
	rows, err := db.QueryAll(ctx, q, `SELECT id, name FROM bookmark_tags ORDER BY name ASC;`, scanTag)
	if err != nil {
		return nil, fmt.Errorf("list all bookmark tags: %w", err)
	}
	return rows, nil
}

func (r *repo) getTagByID(ctx context.Context, q db.DBTX, id int64) (tag.Tag, error) {
	t, found, err := db.QueryOne(ctx, q, `SELECT id, name FROM bookmark_tags WHERE id = ?;`, scanTag, id)
	if err != nil {
		return tag.Tag{}, fmt.Errorf("get bookmark tag id=%d: %w", id, err)
	}
	if !found {
		return tag.Tag{}, fmt.Errorf("%w: id=%d", tag.ErrNotFound, id)
	}
	return t, nil
}

func (r *repo) createTag(ctx context.Context, exec db.DBTX, name string) (tag.Tag, error) {
	res, err := exec.ExecContext(ctx, `INSERT INTO bookmark_tags (name) VALUES (?);`, name)
	if err != nil {
		if db.IsUniqueErr(err) {
			return tag.Tag{}, fmt.Errorf("%w: %q", tag.ErrAlreadyExists, name)
		}
		return tag.Tag{}, fmt.Errorf("insert bookmark tag %q: %w", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return tag.Tag{}, fmt.Errorf("read inserted bookmark tag id for %q: %w", name, err)
	}
	return tag.Tag{ID: id, Name: name}, nil
}

func (r *repo) renameTag(ctx context.Context, exec db.DBTX, id int64, newName string) (tag.Tag, error) {
	res, err := exec.ExecContext(ctx, `UPDATE bookmark_tags SET name = ? WHERE id = ?;`, newName, id)
	if err != nil {
		if db.IsUniqueErr(err) {
			return tag.Tag{}, fmt.Errorf("%w: %q already exists, use merge instead", tag.ErrAlreadyExists, newName)
		}
		return tag.Tag{}, fmt.Errorf("rename bookmark tag id=%d to %q: %w", id, newName, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return tag.Tag{}, fmt.Errorf("check renamed bookmark tag rows: %w", err)
	}
	if affected == 0 {
		return tag.Tag{}, fmt.Errorf("%w: id=%d", tag.ErrNotFound, id)
	}
	return tag.Tag{ID: id, Name: newName}, nil
}

func (r *repo) mergeTagsTx(ctx context.Context, tx *sql.Tx, sourceID, targetID int64) (tag.Tag, error) {
	if _, err := r.getTagByID(ctx, tx, sourceID); err != nil {
		return tag.Tag{}, err
	}
	target, err := r.getTagByID(ctx, tx, targetID)
	if err != nil {
		return tag.Tag{}, err
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO bookmark_tag_map (bookmark_id, tag_id)
		 SELECT bookmark_id, ? FROM bookmark_tag_map WHERE tag_id = ?;`,
		targetID,
		sourceID,
	); err != nil {
		return tag.Tag{}, fmt.Errorf("rebind bookmark_tag_map %d -> %d: %w", sourceID, targetID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tag_map WHERE tag_id = ?;`, sourceID); err != nil {
		return tag.Tag{}, fmt.Errorf("clear bookmark_tag_map tag_id=%d: %w", sourceID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tags WHERE id = ?;`, sourceID); err != nil {
		return tag.Tag{}, fmt.Errorf("delete merged bookmark tag %d: %w", sourceID, err)
	}
	return target, nil
}

func (r *repo) deleteTagTx(ctx context.Context, tx *sql.Tx, id int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tag_map WHERE tag_id = ?;`, id); err != nil {
		return fmt.Errorf("delete bookmark_tag_map tag_id=%d: %w", id, err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tags WHERE id = ?;`, id)
	if err != nil {
		return fmt.Errorf("delete bookmark tag id=%d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted bookmark tag rows: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: id=%d", tag.ErrNotFound, id)
	}
	return nil
}

func (r *repo) pruneUnusedTags(ctx context.Context, exec db.DBTX) (int64, error) {
	const stmt = `
		DELETE FROM bookmark_tags
		WHERE NOT EXISTS (
			SELECT 1 FROM bookmark_tag_map WHERE bookmark_tag_map.tag_id = bookmark_tags.id
		);`
	res, err := exec.ExecContext(ctx, stmt)
	if err != nil {
		return 0, fmt.Errorf("prune unused bookmark tags: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read pruned bookmark tag count: %w", err)
	}
	return affected, nil
}

// --- Bookmark-Tag Associations ---

func (r *repo) ensureTagsTx(ctx context.Context, tx *sql.Tx, names []string) ([]tag.Tag, error) {
	if len(names) == 0 {
		return []tag.Tag{}, nil
	}

	insertStmt := fmt.Sprintf(
		`INSERT OR IGNORE INTO bookmark_tags (name) VALUES %s;`,
		singleTuplePlaceholders(len(names)),
	)
	if _, err := tx.ExecContext(ctx, insertStmt, db.ToAnyArgs(names)...); err != nil {
		return nil, fmt.Errorf("batch insert bookmark tags: %w", err)
	}

	selectStmt := fmt.Sprintf(
		`SELECT id, name FROM bookmark_tags WHERE name IN (%s) ORDER BY name ASC;`,
		db.Placeholders(len(names)),
	)
	tags, err := db.QueryAll(ctx, tx, selectStmt, scanTag, db.ToAnyArgs(names)...)
	if err != nil {
		return nil, fmt.Errorf("query ensured bookmark tags: %w", err)
	}
	return tags, nil
}

func (r *repo) replaceBookmarkTagsTx(ctx context.Context, tx *sql.Tx, bookmarkID int64, names []string) ([]tag.Tag, error) {
	tags, err := r.ensureTagsTx(ctx, tx, names)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tag_map WHERE bookmark_id = ?;`, bookmarkID); err != nil {
		return nil, fmt.Errorf("clear bookmark_tag_map bookmark_id=%d: %w", bookmarkID, err)
	}
	if len(tags) > 0 {
		args := make([]any, 0, len(tags)*2)
		for _, t := range tags {
			args = append(args, bookmarkID, t.ID)
		}
		stmt := fmt.Sprintf(
			`INSERT INTO bookmark_tag_map (bookmark_id, tag_id) VALUES %s;`,
			db.PairPlaceholders(len(tags)),
		)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return nil, fmt.Errorf("bind bookmark tags bookmark_id=%d: %w", bookmarkID, err)
		}
	}
	return tags, nil
}

func (r *repo) deleteBookmarkTagsTx(ctx context.Context, tx *sql.Tx, bookmarkID int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_tag_map WHERE bookmark_id = ?;`, bookmarkID); err != nil {
		return fmt.Errorf("delete bookmark_tag_map bookmark_id=%d: %w", bookmarkID, err)
	}
	return nil
}

func (r *repo) listBookmarkTags(ctx context.Context, q db.DBTX, bookmarkID int64) ([]tag.Tag, error) {
	const query = `
		SELECT t.id, t.name
		FROM bookmark_tag_map m
		JOIN bookmark_tags t ON t.id = m.tag_id
		WHERE m.bookmark_id = ?
		ORDER BY t.name ASC;`

	tags, err := db.QueryAll(ctx, q, query, scanTag, bookmarkID)
	if err != nil {
		return nil, fmt.Errorf("list tags for bookmark id=%d: %w", bookmarkID, err)
	}
	return tags, nil
}

func (r *repo) listBookmarkTagsBatch(ctx context.Context, q db.DBTX, bookmarkIDs []int64) (map[int64][]tag.Tag, error) {
	out := make(map[int64][]tag.Tag, len(bookmarkIDs))
	if len(bookmarkIDs) == 0 {
		return out, nil
	}
	type linkRow struct {
		bookmarkID int64
		tag        tag.Tag
	}
	scanLink := func(s db.RowScanner) (linkRow, error) {
		var row linkRow
		err := s.Scan(&row.bookmarkID, &row.tag.ID, &row.tag.Name)
		return row, err
	}

	for start := 0; start < len(bookmarkIDs); start += db.MaxBindBatch {
		chunk := bookmarkIDs[start:min(start+db.MaxBindBatch, len(bookmarkIDs))]
		query := fmt.Sprintf(`
			SELECT m.bookmark_id, t.id, t.name
			FROM bookmark_tag_map m
			JOIN bookmark_tags t ON t.id = m.tag_id
			WHERE m.bookmark_id IN (%s)
			ORDER BY t.name ASC;`,
			db.Placeholders(len(chunk)),
		)
		rows, err := db.QueryAll(ctx, q, query, scanLink, db.ToAnyArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("batch load bookmark tags: %w", err)
		}
		for _, row := range rows {
			out[row.bookmarkID] = append(out[row.bookmarkID], row.tag)
		}
	}
	return out, nil
}

// --- Helpers & Scanners ---

func singleTuplePlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	out := make([]byte, 0, n*4-1)
	for i := range n {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, "(?)"...)
	}
	return string(out)
}

func scanTag(s db.RowScanner) (tag.Tag, error) {
	var t tag.Tag
	err := s.Scan(&t.ID, &t.Name)
	return t, err
}

func scanTagRefInfo(s db.RowScanner) (tag.RefInfo, error) {
	var info tag.RefInfo
	err := s.Scan(&info.ID, &info.Name, &info.RefCount)
	return info, err
}
