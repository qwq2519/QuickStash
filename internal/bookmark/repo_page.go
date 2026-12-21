package bookmark

import (
	"context"
	"fmt"

	"quickstash/internal/db"
)

const pageSelectCols = `id, site_id, url, title, description, status, created_at, updated_at`

// --- Page Writes ---

func (r *repo) createPage(ctx context.Context, exec db.DBTX, p Page) (Page, error) {
	const stmt = `
		INSERT INTO pages (site_id, url, title, description, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?);`

	res, err := exec.ExecContext(ctx, stmt,
		p.SiteID, p.URL, p.Title, p.Description, string(p.Status), p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return Page{}, fmt.Errorf("insert page %q: %w", p.URL, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Page{}, fmt.Errorf("read inserted page id for %q: %w", p.URL, err)
	}
	p.ID = id
	return p, nil
}

func (r *repo) updatePage(ctx context.Context, exec db.DBTX, p Page) (Page, error) {
	const stmt = `
		UPDATE pages
		SET site_id = ?, url = ?, title = ?, description = ?, status = ?, updated_at = ?
		WHERE id = ?;`

	res, err := exec.ExecContext(ctx, stmt,
		p.SiteID, p.URL, p.Title, p.Description, string(p.Status), p.UpdatedAt, p.ID,
	)
	if err != nil {
		return Page{}, fmt.Errorf("update page id=%d: %w", p.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Page{}, fmt.Errorf("check updated page rows id=%d: %w", p.ID, err)
	}
	if affected == 0 {
		return Page{}, fmt.Errorf("%w: id=%d", ErrPageNotFound, p.ID)
	}
	return r.getPageByID(ctx, exec, p.ID)
}

func (r *repo) deletePage(ctx context.Context, exec db.DBTX, id int64) error {
	res, err := exec.ExecContext(ctx, `DELETE FROM pages WHERE id = ?;`, id)
	if err != nil {
		return fmt.Errorf("delete page id=%d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted page rows id=%d: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: id=%d", ErrPageNotFound, id)
	}
	return nil
}

// --- Page Reads ---

func (r *repo) getPageByID(ctx context.Context, q db.DBTX, id int64) (Page, error) {
	query := fmt.Sprintf(`SELECT %s FROM pages WHERE id = ?;`, pageSelectCols)
	p, found, err := db.QueryOne(ctx, q, query, scanPage, id)
	if err != nil {
		return Page{}, fmt.Errorf("get page id=%d: %w", id, err)
	}
	if !found {
		return Page{}, fmt.Errorf("%w: id=%d", ErrPageNotFound, id)
	}
	return p, nil
}

func (r *repo) findPagesByURL(ctx context.Context, q db.DBTX, normalizedURL string) ([]Page, error) {
	query := fmt.Sprintf(
		`SELECT %s FROM pages WHERE url = ? ORDER BY updated_at DESC, id DESC;`,
		pageSelectCols,
	)
	pages, err := db.QueryAll(ctx, q, query, scanPage, normalizedURL)
	if err != nil {
		return nil, fmt.Errorf("find pages by url %q: %w", normalizedURL, err)
	}
	return pages, nil
}

// listPagesBySite returns a sorted, optionally status-filtered and paginated slice of
// pages owned by siteID along with the total matching count before pagination.
func (r *repo) listPagesBySite(
	ctx context.Context,
	q db.DBTX,
	siteID int64,
	statuses []PageStatus,
	sortBy SortOrder,
	limit, offset int,
) ([]Page, int, error) {
	where := `WHERE site_id = ?`
	args := []any{siteID}
	if len(statuses) > 0 {
		where += fmt.Sprintf(` AND status IN (%s)`, db.Placeholders(len(statuses)))
		for _, st := range statuses {
			args = append(args, string(st))
		}
	}

	countQuery := fmt.Sprintf(`SELECT COUNT(*) FROM pages %s;`, where)
	total, _, err := db.QueryOne(ctx, q, countQuery, scanInt, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("count pages for site id=%d: %w", siteID, err)
	}
	if total == 0 {
		return []Page{}, 0, nil
	}

	query := fmt.Sprintf(`SELECT %s FROM pages %s ORDER BY %s`, pageSelectCols, where, pageOrderClause(sortBy))
	queryArgs := append([]any(nil), args...)
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		queryArgs = append(queryArgs, limit, max(offset, 0))
	} else if offset > 0 {
		// SQLite requires LIMIT -1 when OFFSET is specified without an upper bound.
		query += ` LIMIT -1 OFFSET ?`
		queryArgs = append(queryArgs, offset)
	}
	query += `;`

	pages, err := db.QueryAll(ctx, q, query, scanPage, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list pages for site id=%d: %w", siteID, err)
	}
	return pages, total, nil
}

func (r *repo) getPagesByIDs(ctx context.Context, q db.DBTX, ids []int64) (map[int64]Page, error) {
	out := make(map[int64]Page, len(ids))
	for start := 0; start < len(ids); start += maxSQLBindBatch {
		chunk := ids[start:min(start+maxSQLBindBatch, len(ids))]
		query := fmt.Sprintf(`SELECT %s FROM pages WHERE id IN (%s);`, pageSelectCols, db.Placeholders(len(chunk)))
		rows, err := db.QueryAll(ctx, q, query, scanPage, int64Args(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("batch load pages: %w", err)
		}
		for _, p := range rows {
			out[p.ID] = p
		}
	}
	return out, nil
}

// --- Helpers & Scanners ---

// pageOrderClause maps SortOrder strictly to whitelisted SQL ORDER BY expressions.
// Because all pages under a site share the same domain, SortDomainAsc falls back to title order.
func pageOrderClause(sortBy SortOrder) string {
	switch sortBy {
	case SortCreatedDesc:
		return `created_at DESC, id DESC`
	case SortTitleAsc, SortDomainAsc:
		return `LOWER(CASE WHEN title != '' THEN title ELSE url END) ASC, id ASC`
	default:
		return `updated_at DESC, id DESC`
	}
}

func scanPage(s db.RowScanner) (Page, error) {
	var (
		item      Page
		rawStatus string
	)
	err := s.Scan(
		&item.ID,
		&item.SiteID,
		&item.URL,
		&item.Title,
		&item.Description,
		&rawStatus,
		&item.CreatedAt,
		&item.UpdatedAt,
	)
	item.Status = PageStatus(rawStatus)
	return item, err
}
