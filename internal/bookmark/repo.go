package bookmark

import (
	"context"
	"fmt"

	"quickstash/internal/db"
)

// maxSQLBindBatch keeps dynamic IN (?) queries safely under SQLite's bind parameter ceiling.
const maxSQLBindBatch = 500

const bookmarkSelectCols = `id, COALESCE(parent_id, 0), domain, url, title, description, favicon_key, created_at, updated_at`

type repo struct {
	db *db.DB
}

func newRepo(database *db.DB) *repo {
	return &repo{db: database}
}

// --- Writes ---

func (r *repo) create(ctx context.Context, exec db.DBTX, b Bookmark) (Bookmark, error) {
	const stmt = `
		INSERT INTO bookmarks (parent_id, domain, url, title, description, favicon_key, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?);`

	res, err := exec.ExecContext(ctx, stmt,
		nullableParentID(b.ParentID),
		b.Domain,
		b.URL,
		b.Title,
		b.Description,
		b.FaviconKey,
		b.CreatedAt,
		b.UpdatedAt,
	)
	if err != nil {
		if db.IsUniqueErr(err) {
			return Bookmark{}, fmt.Errorf("%w: %q", ErrSiteAlreadyExists, b.Domain)
		}
		return Bookmark{}, fmt.Errorf("insert bookmark %q: %w", b.URL, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Bookmark{}, fmt.Errorf("read inserted bookmark id for %q: %w", b.URL, err)
	}
	b.ID = id
	return b, nil
}

func (r *repo) update(ctx context.Context, exec db.DBTX, b Bookmark) (Bookmark, error) {
	const stmt = `
		UPDATE bookmarks
		SET parent_id = ?, domain = ?, url = ?, title = ?, description = ?, favicon_key = ?, updated_at = ?
		WHERE id = ?;`

	res, err := exec.ExecContext(ctx, stmt,
		nullableParentID(b.ParentID),
		b.Domain,
		b.URL,
		b.Title,
		b.Description,
		b.FaviconKey,
		b.UpdatedAt,
		b.ID,
	)
	if err != nil {
		if db.IsUniqueErr(err) {
			return Bookmark{}, fmt.Errorf("%w: %q", ErrSiteAlreadyExists, b.Domain)
		}
		return Bookmark{}, fmt.Errorf("update bookmark id=%d: %w", b.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Bookmark{}, fmt.Errorf("check updated bookmark rows id=%d: %w", b.ID, err)
	}
	if affected == 0 {
		return Bookmark{}, fmt.Errorf("%w: id=%d", ErrNotFound, b.ID)
	}
	return r.getByID(ctx, exec, b.ID)
}

func (r *repo) updateFavicon(ctx context.Context, exec db.DBTX, id int64, faviconKey string, updatedAt int64) (Bookmark, error) {
	res, err := exec.ExecContext(ctx,
		`UPDATE bookmarks SET favicon_key = ?, updated_at = ? WHERE id = ?;`,
		faviconKey, updatedAt, id,
	)
	if err != nil {
		return Bookmark{}, fmt.Errorf("update favicon for bookmark id=%d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Bookmark{}, fmt.Errorf("check updated favicon rows id=%d: %w", id, err)
	}
	if affected == 0 {
		return Bookmark{}, fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return r.getByID(ctx, exec, id)
}

func (r *repo) delete(ctx context.Context, exec db.DBTX, id int64) error {
	res, err := exec.ExecContext(ctx, `DELETE FROM bookmarks WHERE id = ?;`, id)
	if err != nil {
		return fmt.Errorf("delete bookmark id=%d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted bookmark rows id=%d: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return nil
}

// --- Reads ---

func (r *repo) getByID(ctx context.Context, q db.DBTX, id int64) (Bookmark, error) {
	query := fmt.Sprintf(`SELECT %s FROM bookmarks WHERE id = ?;`, bookmarkSelectCols)
	b, found, err := db.QueryOne(ctx, q, query, scanBookmark, id)
	if err != nil {
		return Bookmark{}, fmt.Errorf("get bookmark id=%d: %w", id, err)
	}
	if !found {
		return Bookmark{}, fmt.Errorf("%w: id=%d", ErrNotFound, id)
	}
	return b, nil
}

func (r *repo) getSiteByDomain(ctx context.Context, q db.DBTX, domain string) (Bookmark, bool, error) {
	query := fmt.Sprintf(`SELECT %s FROM bookmarks WHERE parent_id IS NULL AND domain = ?;`, bookmarkSelectCols)
	b, found, err := db.QueryOne(ctx, q, query, scanBookmark, domain)
	if err != nil {
		return Bookmark{}, false, fmt.Errorf("get site domain=%q: %w", domain, err)
	}
	return b, found, nil
}

func (r *repo) findByURL(ctx context.Context, q db.DBTX, normalizedURL string) ([]Bookmark, error) {
	query := fmt.Sprintf(
		`SELECT %s FROM bookmarks WHERE url = ? ORDER BY updated_at DESC, id DESC;`,
		bookmarkSelectCols,
	)
	items, err := db.QueryAll(ctx, q, query, scanBookmark, normalizedURL)
	if err != nil {
		return nil, fmt.Errorf("find bookmarks by url %q: %w", normalizedURL, err)
	}
	return items, nil
}

func (r *repo) listSites(ctx context.Context, q db.DBTX, sortBy SortOrder) ([]Bookmark, error) {
	query := fmt.Sprintf(
		`SELECT %s FROM bookmarks WHERE parent_id IS NULL ORDER BY %s;`,
		bookmarkSelectCols,
		bookmarkOrderClause(sortBy),
	)
	sites, err := db.QueryAll(ctx, q, query, scanBookmark)
	if err != nil {
		return nil, fmt.Errorf("list sites: %w", err)
	}
	return sites, nil
}

// listChildren returns a sorted, optionally paginated slice of child bookmarks owned by
// parentID along with the total matching count before pagination.
func (r *repo) listChildren(
	ctx context.Context,
	q db.DBTX,
	parentID int64,
	sortBy SortOrder,
	limit, offset int,
) ([]Bookmark, int, error) {
	total, err := r.countChildren(ctx, q, parentID)
	if err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []Bookmark{}, 0, nil
	}

	query := fmt.Sprintf(
		`SELECT %s FROM bookmarks WHERE parent_id = ? ORDER BY %s`,
		bookmarkSelectCols,
		childOrderClause(sortBy),
	)
	args := []any{parentID}
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, max(offset, 0))
	} else if offset > 0 {
		// SQLite requires LIMIT -1 when OFFSET is specified without an upper bound.
		query += ` LIMIT -1 OFFSET ?`
		args = append(args, offset)
	}
	query += `;`

	items, err := db.QueryAll(ctx, q, query, scanBookmark, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list children for bookmark id=%d: %w", parentID, err)
	}
	return items, total, nil
}

func (r *repo) getByIDs(ctx context.Context, q db.DBTX, ids []int64) (map[int64]Bookmark, error) {
	out := make(map[int64]Bookmark, len(ids))
	for start := 0; start < len(ids); start += maxSQLBindBatch {
		chunk := ids[start:min(start+maxSQLBindBatch, len(ids))]
		query := fmt.Sprintf(`SELECT %s FROM bookmarks WHERE id IN (%s);`, bookmarkSelectCols, db.Placeholders(len(chunk)))
		rows, err := db.QueryAll(ctx, q, query, scanBookmark, int64Args(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("batch load bookmarks: %w", err)
		}
		for _, b := range rows {
			out[b.ID] = b
		}
	}
	return out, nil
}

func (r *repo) countChildren(ctx context.Context, q db.DBTX, parentID int64) (int, error) {
	count, _, err := db.QueryOne(ctx, q, `SELECT COUNT(*) FROM bookmarks WHERE parent_id = ?;`, scanInt, parentID)
	if err != nil {
		return 0, fmt.Errorf("count children for bookmark id=%d: %w", parentID, err)
	}
	return count, nil
}

func (r *repo) countChildrenByParentIDs(ctx context.Context, q db.DBTX, parentIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(parentIDs))
	for start := 0; start < len(parentIDs); start += maxSQLBindBatch {
		chunk := parentIDs[start:min(start+maxSQLBindBatch, len(parentIDs))]
		query := fmt.Sprintf(
			`SELECT parent_id, COUNT(*) FROM bookmarks WHERE parent_id IN (%s) GROUP BY parent_id;`,
			db.Placeholders(len(chunk)),
		)
		rows, err := db.QueryAll(ctx, q, query, scanIDCount, int64Args(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("batch count bookmark children: %w", err)
		}
		for _, pair := range rows {
			out[pair.id] = pair.count
		}
	}
	return out, nil
}

// --- Helpers & Scanners ---

// nullableParentID stores 0 as SQL NULL so the partial unique index
// idx_bookmarks_site_domain (WHERE parent_id IS NULL) applies only to site roots.
func nullableParentID(parentID int64) any {
	if parentID == 0 {
		return nil
	}
	return parentID
}

// bookmarkOrderClause maps SortOrder strictly to whitelisted SQL ORDER BY expressions.
func bookmarkOrderClause(sortBy SortOrder) string {
	switch sortBy {
	case SortCreatedDesc:
		return `created_at DESC, id DESC`
	case SortTitleAsc:
		return `LOWER(CASE WHEN title != '' THEN title ELSE domain END) ASC, id ASC`
	case SortDomainAsc:
		return `domain ASC, id ASC`
	default:
		return `updated_at DESC, id DESC`
	}
}

// childOrderClause orders pages within a single site; because every child shares
// the same site, SortDomainAsc falls back to title/URL order.
func childOrderClause(sortBy SortOrder) string {
	switch sortBy {
	case SortCreatedDesc:
		return `created_at DESC, id DESC`
	case SortTitleAsc, SortDomainAsc:
		return `LOWER(CASE WHEN title != '' THEN title ELSE url END) ASC, id ASC`
	default:
		return `updated_at DESC, id DESC`
	}
}

func int64Args(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

type idCount struct {
	id    int64
	count int
}

func scanBookmark(s db.RowScanner) (Bookmark, error) {
	var item Bookmark
	err := s.Scan(
		&item.ID,
		&item.ParentID,
		&item.Domain,
		&item.URL,
		&item.Title,
		&item.Description,
		&item.FaviconKey,
		&item.CreatedAt,
		&item.UpdatedAt,
	)
	return item, err
}

func scanInt(s db.RowScanner) (int, error) {
	var n int
	err := s.Scan(&n)
	return n, err
}

func scanIDCount(s db.RowScanner) (idCount, error) {
	var c idCount
	err := s.Scan(&c.id, &c.count)
	return c, err
}
