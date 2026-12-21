package bookmark

import (
	"context"
	"fmt"

	"quickstash/internal/db"
)

// maxSQLBindBatch keeps dynamic IN (?) queries safely under SQLite's bind parameter ceiling.
const maxSQLBindBatch = 500

const siteSelectCols = `id, domain, url, title, description, favicon_key, created_at, updated_at`

type repo struct {
	db *db.DB
}

func newRepo(database *db.DB) *repo {
	return &repo{db: database}
}

// --- Site Writes ---

func (r *repo) createSite(ctx context.Context, exec db.DBTX, s Site) (Site, error) {
	const stmt = `
		INSERT INTO sites (domain, url, title, description, favicon_key, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?);`

	res, err := exec.ExecContext(ctx, stmt,
		s.Domain, s.URL, s.Title, s.Description, s.FaviconKey, s.CreatedAt, s.UpdatedAt,
	)
	if err != nil {
		if db.IsUniqueErr(err) {
			return Site{}, fmt.Errorf("%w: %q", ErrSiteAlreadyExists, s.Domain)
		}
		return Site{}, fmt.Errorf("insert site %q: %w", s.Domain, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Site{}, fmt.Errorf("read inserted site id for %q: %w", s.Domain, err)
	}
	s.ID = id
	return s, nil
}

func (r *repo) updateSite(ctx context.Context, exec db.DBTX, s Site) (Site, error) {
	const stmt = `
		UPDATE sites
		SET domain = ?, url = ?, title = ?, description = ?, favicon_key = ?, updated_at = ?
		WHERE id = ?;`

	res, err := exec.ExecContext(ctx, stmt,
		s.Domain, s.URL, s.Title, s.Description, s.FaviconKey, s.UpdatedAt, s.ID,
	)
	if err != nil {
		if db.IsUniqueErr(err) {
			return Site{}, fmt.Errorf("%w: %q", ErrSiteAlreadyExists, s.Domain)
		}
		return Site{}, fmt.Errorf("update site id=%d: %w", s.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Site{}, fmt.Errorf("check updated site rows id=%d: %w", s.ID, err)
	}
	if affected == 0 {
		return Site{}, fmt.Errorf("%w: id=%d", ErrSiteNotFound, s.ID)
	}
	return r.getSiteByID(ctx, exec, s.ID)
}

func (r *repo) updateSiteFavicon(ctx context.Context, exec db.DBTX, id int64, faviconKey string, updatedAt int64) (Site, error) {
	res, err := exec.ExecContext(ctx,
		`UPDATE sites SET favicon_key = ?, updated_at = ? WHERE id = ?;`,
		faviconKey, updatedAt, id,
	)
	if err != nil {
		return Site{}, fmt.Errorf("update favicon for site id=%d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Site{}, fmt.Errorf("check updated favicon rows id=%d: %w", id, err)
	}
	if affected == 0 {
		return Site{}, fmt.Errorf("%w: id=%d", ErrSiteNotFound, id)
	}
	return r.getSiteByID(ctx, exec, id)
}

func (r *repo) deleteSite(ctx context.Context, exec db.DBTX, id int64) error {
	res, err := exec.ExecContext(ctx, `DELETE FROM sites WHERE id = ?;`, id)
	if err != nil {
		return fmt.Errorf("delete site id=%d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted site rows id=%d: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: id=%d", ErrSiteNotFound, id)
	}
	return nil
}

// --- Site Reads ---

func (r *repo) getSiteByID(ctx context.Context, q db.DBTX, id int64) (Site, error) {
	query := fmt.Sprintf(`SELECT %s FROM sites WHERE id = ?;`, siteSelectCols)
	s, found, err := db.QueryOne(ctx, q, query, scanSite, id)
	if err != nil {
		return Site{}, fmt.Errorf("get site id=%d: %w", id, err)
	}
	if !found {
		return Site{}, fmt.Errorf("%w: id=%d", ErrSiteNotFound, id)
	}
	return s, nil
}

func (r *repo) getSiteByDomain(ctx context.Context, q db.DBTX, domain string) (Site, bool, error) {
	query := fmt.Sprintf(`SELECT %s FROM sites WHERE domain = ?;`, siteSelectCols)
	s, found, err := db.QueryOne(ctx, q, query, scanSite, domain)
	if err != nil {
		return Site{}, false, fmt.Errorf("get site domain=%q: %w", domain, err)
	}
	return s, found, nil
}

func (r *repo) listSites(ctx context.Context, q db.DBTX, sortBy SortOrder) ([]Site, error) {
	query := fmt.Sprintf(`SELECT %s FROM sites ORDER BY %s;`, siteSelectCols, siteOrderClause(sortBy))
	sites, err := db.QueryAll(ctx, q, query, scanSite)
	if err != nil {
		return nil, fmt.Errorf("list sites: %w", err)
	}
	return sites, nil
}

func (r *repo) getSitesByIDs(ctx context.Context, q db.DBTX, ids []int64) (map[int64]Site, error) {
	out := make(map[int64]Site, len(ids))
	for start := 0; start < len(ids); start += maxSQLBindBatch {
		chunk := ids[start:min(start+maxSQLBindBatch, len(ids))]
		query := fmt.Sprintf(`SELECT %s FROM sites WHERE id IN (%s);`, siteSelectCols, db.Placeholders(len(chunk)))
		rows, err := db.QueryAll(ctx, q, query, scanSite, int64Args(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("batch load sites: %w", err)
		}
		for _, s := range rows {
			out[s.ID] = s
		}
	}
	return out, nil
}

func (r *repo) countPagesBySite(ctx context.Context, q db.DBTX, siteID int64) (int, error) {
	count, _, err := db.QueryOne(ctx, q, `SELECT COUNT(*) FROM pages WHERE site_id = ?;`, scanInt, siteID)
	if err != nil {
		return 0, fmt.Errorf("count pages for site id=%d: %w", siteID, err)
	}
	return count, nil
}

func (r *repo) countPagesBySiteIDs(ctx context.Context, q db.DBTX, siteIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(siteIDs))
	for start := 0; start < len(siteIDs); start += maxSQLBindBatch {
		chunk := siteIDs[start:min(start+maxSQLBindBatch, len(siteIDs))]
		query := fmt.Sprintf(
			`SELECT site_id, COUNT(*) FROM pages WHERE site_id IN (%s) GROUP BY site_id;`,
			db.Placeholders(len(chunk)),
		)
		rows, err := db.QueryAll(ctx, q, query, scanIDCount, int64Args(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("batch count site pages: %w", err)
		}
		for _, pair := range rows {
			out[pair.id] = pair.count
		}
	}
	return out, nil
}

// --- Shared Helpers & Scanners ---

// siteOrderClause maps SortOrder strictly to whitelisted SQL ORDER BY expressions.
func siteOrderClause(sortBy SortOrder) string {
	switch sortBy {
	case SortCreatedDesc:
		return `created_at DESC, id DESC`
	case SortTitleAsc:
		// Fall back to domain when title is blank so untitled sites sort naturally.
		return `LOWER(CASE WHEN title != '' THEN title ELSE domain END) ASC, id ASC`
	case SortDomainAsc:
		return `domain ASC, id ASC`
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

func scanSite(s db.RowScanner) (Site, error) {
	var item Site
	err := s.Scan(
		&item.ID,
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
