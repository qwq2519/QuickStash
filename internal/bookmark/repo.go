package bookmark

import (
	"context"
	"fmt"
	"strings"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

const bookmarkSelectCols = `id, url, domain, title, description, created_at`

type repo struct {
	db *db.DB
}

func newRepo(database *db.DB) *repo {
	return &repo{db: database}
}

// --- Bookmark Writes ---

func (r *repo) create(ctx context.Context, exec db.DBTX, b Bookmark) (Bookmark, error) {
	const stmt = `
		INSERT INTO bookmarks (url, domain, title, description, created_at)
		VALUES (?, ?, ?, ?, ?);`

	res, err := exec.ExecContext(ctx, stmt,
		b.URL,
		b.Domain,
		b.Title,
		b.Description,
		b.CreatedAt,
	)
	if err != nil {
		return Bookmark{}, fmt.Errorf("insert bookmark %q: %w", b.URL, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Bookmark{}, fmt.Errorf("read inserted bookmark id for %q: %w", b.URL, err)
	}
	b.ID = id
	return b, nil
}

func (r *repo) update(ctx context.Context, exec db.DBTX, b Bookmark) error {
	const stmt = `
		UPDATE bookmarks
		SET url = ?, domain = ?, title = ?, description = ?
		WHERE id = ?;`

	res, err := exec.ExecContext(ctx, stmt,
		b.URL,
		b.Domain,
		b.Title,
		b.Description,
		b.ID,
	)
	if err != nil {
		return fmt.Errorf("update bookmark id=%d: %w", b.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check updated bookmark rows id=%d: %w", b.ID, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: id=%d", ErrNotFound, b.ID)
	}
	return nil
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

// --- Bookmark Reads & Search ---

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

func (r *repo) findByURL(ctx context.Context, q db.DBTX, normalizedURL string) ([]Bookmark, error) {
	query := fmt.Sprintf(
		`SELECT %s FROM bookmarks WHERE url = ? ORDER BY created_at DESC, id DESC;`,
		bookmarkSelectCols,
	)
	items, err := db.QueryAll(ctx, q, query, scanBookmark, normalizedURL)
	if err != nil {
		return nil, fmt.Errorf("find bookmarks by url %q: %w", normalizedURL, err)
	}
	return items, nil
}

func (r *repo) findFirstURLByDomain(ctx context.Context, q db.DBTX, domain string) (string, bool, error) {
	rawURL, found, err := db.QueryOne(
		ctx, q,
		`SELECT url FROM bookmarks WHERE domain = ? ORDER BY created_at DESC, id DESC LIMIT 1;`,
		db.ScanScalar[string],
		domain,
	)
	if err != nil {
		return "", false, fmt.Errorf("find first url for domain %q: %w", domain, err)
	}
	return rawURL, found, nil
}

func (r *repo) countByDomain(ctx context.Context, q db.DBTX, domain string) (int, error) {
	count, _, err := db.QueryOne(
		ctx, q,
		`SELECT COUNT(*) FROM bookmarks WHERE domain = ?;`,
		db.ScanScalar[int],
		domain,
	)
	if err != nil {
		return 0, fmt.Errorf("count bookmarks for domain %q: %w", domain, err)
	}
	return count, nil
}

type listSpec struct {
	terms     []string
	tagFilter tag.NormalizedFilter
	domain    string
	sortBy    SortOrder
}

// listBookmarks runs a direct flat SQL query combining LIKE text matching,
// bookmark_tag_map AND/OR/NOT subqueries, optional domain scoping, and whitelisted sorting.
func (r *repo) listBookmarks(ctx context.Context, q db.DBTX, spec listSpec) ([]Bookmark, error) {
	if spec.tagFilter.Impossible {
		return []Bookmark{}, nil
	}

	var (
		clauses []string
		args    []any
	)

	if spec.domain != "" {
		clauses = append(clauses, `domain = ?`)
		args = append(args, spec.domain)
	}

	if len(spec.tagFilter.All) > 0 {
		clauses = append(clauses, fmt.Sprintf(
			`id IN (SELECT bookmark_id FROM bookmark_tag_map WHERE tag_id IN (%s) GROUP BY bookmark_id HAVING COUNT(*) = ?)`,
			db.Placeholders(len(spec.tagFilter.All)),
		))
		args = append(args, db.ToAnyArgs(spec.tagFilter.All)...)
		args = append(args, len(spec.tagFilter.All))
	}

	if len(spec.tagFilter.Any) > 0 {
		clauses = append(clauses, fmt.Sprintf(
			`id IN (SELECT bookmark_id FROM bookmark_tag_map WHERE tag_id IN (%s))`,
			db.Placeholders(len(spec.tagFilter.Any)),
		))
		args = append(args, db.ToAnyArgs(spec.tagFilter.Any)...)
	}

	if len(spec.tagFilter.Exclude) > 0 {
		clauses = append(clauses, fmt.Sprintf(
			`NOT EXISTS (SELECT 1 FROM bookmark_tag_map m WHERE m.bookmark_id = bookmarks.id AND m.tag_id IN (%s))`,
			db.Placeholders(len(spec.tagFilter.Exclude)),
		))
		args = append(args, db.ToAnyArgs(spec.tagFilter.Exclude)...)
	}

	for _, term := range spec.terms {
		pattern := escapeLikePattern(term)
		clauses = append(clauses, `(title LIKE ? ESCAPE '\' OR description LIKE ? ESCAPE '\' OR url LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern, pattern)
	}

	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}

	query := fmt.Sprintf(
		`SELECT %s FROM bookmarks%s ORDER BY %s;`,
		bookmarkSelectCols,
		where,
		bookmarkOrderClause(spec.sortBy),
	)
	rows, err := db.QueryAll(ctx, q, query, scanBookmark, args...)
	if err != nil {
		return nil, fmt.Errorf("list bookmarks: %w", err)
	}
	return rows, nil
}

// --- Domain Icon Cache ---

func (r *repo) getDomainIcon(ctx context.Context, q db.DBTX, domain string) (string, bool, error) {
	iconKey, found, err := db.QueryOne(
		ctx, q,
		`SELECT icon_key FROM domain_icons WHERE domain = ?;`,
		db.ScanScalar[string],
		domain,
	)
	if err != nil {
		return "", false, fmt.Errorf("get domain icon %q: %w", domain, err)
	}
	return iconKey, found, nil
}

func (r *repo) upsertDomainIcon(ctx context.Context, exec db.DBTX, domain, iconKey string) error {
	const stmt = `
		INSERT INTO domain_icons (domain, icon_key)
		VALUES (?, ?)
		ON CONFLICT(domain) DO UPDATE SET icon_key = excluded.icon_key;`
	if _, err := exec.ExecContext(ctx, stmt, domain, iconKey); err != nil {
		return fmt.Errorf("upsert domain icon %q: %w", domain, err)
	}
	return nil
}

func (r *repo) deleteDomainIcon(ctx context.Context, exec db.DBTX, domain string) error {
	if _, err := exec.ExecContext(ctx, `DELETE FROM domain_icons WHERE domain = ?;`, domain); err != nil {
		return fmt.Errorf("delete domain icon %q: %w", domain, err)
	}
	return nil
}

func (r *repo) listDomainIconsByDomains(ctx context.Context, q db.DBTX, domains []string) (map[string]string, error) {
	out := make(map[string]string, len(domains))
	if len(domains) == 0 {
		return out, nil
	}
	type domainIconRow struct {
		domain  string
		iconKey string
	}
	scanRow := func(s db.RowScanner) (domainIconRow, error) {
		var row domainIconRow
		err := s.Scan(&row.domain, &row.iconKey)
		return row, err
	}

	for start := 0; start < len(domains); start += db.MaxBindBatch {
		chunk := domains[start:min(start+db.MaxBindBatch, len(domains))]
		query := fmt.Sprintf(
			`SELECT domain, icon_key FROM domain_icons WHERE domain IN (%s);`,
			db.Placeholders(len(chunk)),
		)
		rows, err := db.QueryAll(ctx, q, query, scanRow, db.ToAnyArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("batch load domain icons: %w", err)
		}
		for _, row := range rows {
			out[strings.ToLower(row.domain)] = row.iconKey
		}
	}
	return out, nil
}

// --- Helpers & Scanners ---

func bookmarkOrderClause(sortBy SortOrder) string {
	switch sortBy {
	case SortTitleAsc:
		return `LOWER(CASE WHEN title != '' THEN title ELSE url END) ASC, id ASC`
	case SortDomainAsc:
		return `domain ASC, created_at DESC, id DESC`
	default:
		return `created_at DESC, id DESC`
	}
}

func escapeLikePattern(term string) string {
	repl := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + repl.Replace(term) + "%"
}

func splitQueryTerms(raw string) []string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(fields))
	terms := make([]string, 0, len(fields))
	for _, f := range fields {
		key := strings.ToLower(f)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		terms = append(terms, f)
	}
	return terms
}

func scanBookmark(s db.RowScanner) (Bookmark, error) {
	var item Bookmark
	err := s.Scan(
		&item.ID,
		&item.URL,
		&item.Domain,
		&item.Title,
		&item.Description,
		&item.CreatedAt,
	)
	return item, err
}
