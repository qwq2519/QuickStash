package attachment

import (
	"context"
	"fmt"

	"quickstash/internal/db"
)

const maxSQLBindBatch = 500

const attachmentSelectCols = `id, bookmark_id, rel_path, original_name, mime_type, file_size, note, sort_order, created_at`

type repo struct {
	db *db.DB
}

func newRepo(database *db.DB) *repo {
	return &repo{db: database}
}

// --- Reads ---

func (r *repo) bookmarkExists(ctx context.Context, q db.DBTX, bookmarkID int64) (bool, error) {
	_, found, err := db.QueryOne(ctx, q, `SELECT 1 FROM bookmarks WHERE id = ? LIMIT 1;`, scanInt, bookmarkID)
	if err != nil {
		return false, fmt.Errorf("check bookmark exists id=%d: %w", bookmarkID, err)
	}
	return found, nil
}

func (r *repo) nextSortOrder(ctx context.Context, q db.DBTX, bookmarkID int64) (int, error) {
	next, _, err := db.QueryOne(
		ctx,
		q,
		`SELECT COALESCE(MAX(sort_order), -1) + 1 FROM attachments WHERE bookmark_id = ?;`,
		scanInt,
		bookmarkID,
	)
	if err != nil {
		return 0, fmt.Errorf("read next attachment sort order bookmark_id=%d: %w", bookmarkID, err)
	}
	return next, nil
}

func (r *repo) getByID(ctx context.Context, q db.DBTX, id int64) (Attachment, error) {
	query := fmt.Sprintf(`SELECT %s FROM attachments WHERE id = ?;`, attachmentSelectCols)
	att, found, err := db.QueryOne(ctx, q, query, scanAttachment, id)
	if err != nil {
		return Attachment{}, fmt.Errorf("get attachment id=%d: %w", id, err)
	}
	if !found {
		return Attachment{}, fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return att, nil
}

func (r *repo) listByBookmark(ctx context.Context, q db.DBTX, bookmarkID int64) ([]Attachment, error) {
	query := fmt.Sprintf(
		`SELECT %s FROM attachments WHERE bookmark_id = ? ORDER BY sort_order ASC, id ASC;`,
		attachmentSelectCols,
	)
	items, err := db.QueryAll(ctx, q, query, scanAttachment, bookmarkID)
	if err != nil {
		return nil, fmt.Errorf("list attachments bookmark_id=%d: %w", bookmarkID, err)
	}
	return items, nil
}

func (r *repo) listRelPathsByBookmark(ctx context.Context, q db.DBTX, bookmarkID int64) ([]string, error) {
	paths, err := db.QueryAll(
		ctx,
		q,
		`SELECT rel_path FROM attachments WHERE bookmark_id = ? ORDER BY id ASC;`,
		scanString,
		bookmarkID,
	)
	if err != nil {
		return nil, fmt.Errorf("list attachment paths bookmark_id=%d: %w", bookmarkID, err)
	}
	return paths, nil
}

func (r *repo) countByBookmarks(ctx context.Context, q db.DBTX, bookmarkIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(bookmarkIDs))
	for start := 0; start < len(bookmarkIDs); start += maxSQLBindBatch {
		chunk := bookmarkIDs[start:min(start+maxSQLBindBatch, len(bookmarkIDs))]
		query := fmt.Sprintf(
			`SELECT bookmark_id, COUNT(*) FROM attachments WHERE bookmark_id IN (%s) GROUP BY bookmark_id;`,
			db.Placeholders(len(chunk)),
		)
		rows, err := db.QueryAll(ctx, q, query, scanIDCount, int64Args(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("batch count attachments: %w", err)
		}
		for _, pair := range rows {
			out[pair.id] = pair.count
		}
	}
	return out, nil
}

// listActiveRelPaths returns rel_path values for attachments whose owning bookmark still exists.
func (r *repo) listActiveRelPaths(ctx context.Context, q db.DBTX) (map[string]struct{}, error) {
	paths, err := db.QueryAll(
		ctx,
		q,
		`SELECT a.rel_path FROM attachments a INNER JOIN bookmarks b ON b.id = a.bookmark_id;`,
		scanString,
	)
	if err != nil {
		return nil, fmt.Errorf("list active attachment paths: %w", err)
	}
	out := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		out[p] = struct{}{}
	}
	return out, nil
}

func (r *repo) countOrphanedRecords(ctx context.Context, q db.DBTX) (int, error) {
	count, _, err := db.QueryOne(
		ctx,
		q,
		`SELECT COUNT(*) FROM attachments a WHERE NOT EXISTS (SELECT 1 FROM bookmarks b WHERE b.id = a.bookmark_id);`,
		scanInt,
	)
	if err != nil {
		return 0, fmt.Errorf("count orphaned attachment records: %w", err)
	}
	return count, nil
}

// --- Writes ---

func (r *repo) create(ctx context.Context, exec db.DBTX, att Attachment) (Attachment, error) {
	const stmt = `
		INSERT INTO attachments (bookmark_id, rel_path, original_name, mime_type, file_size, note, sort_order, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?);`

	res, err := exec.ExecContext(ctx, stmt,
		att.BookmarkID,
		att.RelPath,
		att.OriginalName,
		att.MimeType,
		att.FileSize,
		att.Note,
		att.SortOrder,
		att.CreatedAt,
	)
	if err != nil {
		return Attachment{}, fmt.Errorf("insert attachment %q: %w", att.OriginalName, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Attachment{}, fmt.Errorf("read inserted attachment id: %w", err)
	}
	att.ID = id
	return att, nil
}

func (r *repo) updateNote(ctx context.Context, exec db.DBTX, id int64, note string) (Attachment, error) {
	res, err := exec.ExecContext(ctx, `UPDATE attachments SET note = ? WHERE id = ?;`, note, id)
	if err != nil {
		return Attachment{}, fmt.Errorf("update attachment note id=%d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Attachment{}, fmt.Errorf("check updated attachment rows id=%d: %w", id, err)
	}
	if affected == 0 {
		return Attachment{}, fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return r.getByID(ctx, exec, id)
}

func (r *repo) deleteByID(ctx context.Context, exec db.DBTX, id int64) error {
	res, err := exec.ExecContext(ctx, `DELETE FROM attachments WHERE id = ?;`, id)
	if err != nil {
		return fmt.Errorf("delete attachment id=%d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted attachment rows id=%d: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return nil
}

func (r *repo) deleteByBookmark(ctx context.Context, exec db.DBTX, bookmarkID int64) error {
	if _, err := exec.ExecContext(ctx, `DELETE FROM attachments WHERE bookmark_id = ?;`, bookmarkID); err != nil {
		return fmt.Errorf("delete attachments bookmark_id=%d: %w", bookmarkID, err)
	}
	return nil
}

func (r *repo) deleteOrphanedRecords(ctx context.Context, exec db.DBTX) (int, error) {
	res, err := exec.ExecContext(ctx, `DELETE FROM attachments WHERE NOT EXISTS (SELECT 1 FROM bookmarks b WHERE b.id = attachments.bookmark_id);`)
	if err != nil {
		return 0, fmt.Errorf("delete orphaned attachment records: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count deleted orphaned attachment records: %w", err)
	}
	return int(affected), nil
}

// --- Scanners & Helpers ---

type idCount struct {
	id    int64
	count int
}

func int64Args(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

func scanAttachment(s db.RowScanner) (Attachment, error) {
	var att Attachment
	err := s.Scan(
		&att.ID,
		&att.BookmarkID,
		&att.RelPath,
		&att.OriginalName,
		&att.MimeType,
		&att.FileSize,
		&att.Note,
		&att.SortOrder,
		&att.CreatedAt,
	)
	return att, err
}

func scanInt(s db.RowScanner) (int, error) {
	var n int
	err := s.Scan(&n)
	return n, err
}

func scanString(s db.RowScanner) (string, error) {
	var v string
	err := s.Scan(&v)
	return v, err
}

func scanIDCount(s db.RowScanner) (idCount, error) {
	var c idCount
	err := s.Scan(&c.id, &c.count)
	return c, err
}
