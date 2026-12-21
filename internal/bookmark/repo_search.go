package bookmark

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"quickstash/internal/db"
)

type searchSpec struct {
	ftsTerms    []string
	shortTerms  []string
	parentID    int64
	filterByIDs bool
	allowedIDs  []int64
	sortBy      SortOrder
	limit       int
	offset      int
}

// searchBookmarks executes unified full-text (FTS5 trigram + short-term LIKE fallback),
// parent-scope, and optional tag-matched ID filtering against the single bookmarks table.
func (r *repo) searchBookmarks(ctx context.Context, q db.DBTX, spec searchSpec) ([]Bookmark, int, error) {
	if spec.filterByIDs && len(spec.allowedIDs) == 0 {
		return []Bookmark{}, 0, nil
	}

	// When the tag-filtered candidate set exceeds SQLite's safe IN (?) chunk size,
	// intersect sorted SQL matches in Go memory to avoid bind parameter limits.
	if spec.filterByIDs && len(spec.allowedIDs) > maxSQLBindBatch {
		return r.searchLargeIDSet(ctx, q, spec)
	}

	where, args := buildSearchWhere(spec, spec.filterByIDs)
	countQuery := fmt.Sprintf(`SELECT COUNT(*) FROM bookmarks%s;`, where)
	total, _, err := db.QueryOne(ctx, q, countQuery, scanInt, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("count bookmark search hits: %w", err)
	}
	if total == 0 {
		return []Bookmark{}, 0, nil
	}

	orderClause := searchOrderClause(spec.parentID, spec.sortBy)
	query := fmt.Sprintf(`SELECT %s FROM bookmarks%s ORDER BY %s`, bookmarkSelectCols, where, orderClause)
	queryArgs := append([]any(nil), args...)
	if spec.limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		queryArgs = append(queryArgs, spec.limit, max(spec.offset, 0))
	} else if spec.offset > 0 {
		query += ` LIMIT -1 OFFSET ?`
		queryArgs = append(queryArgs, spec.offset)
	}
	query += `;`

	rows, err := db.QueryAll(ctx, q, query, scanBookmark, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("query bookmark search hits: %w", err)
	}
	return rows, total, nil
}

// searchLargeIDSet preserves exact SQL sort order when intersecting more than
// maxSQLBindBatch tag-matched IDs against SQL text/parent filters.
func (r *repo) searchLargeIDSet(ctx context.Context, q db.DBTX, spec searchSpec) ([]Bookmark, int, error) {
	where, args := buildSearchWhere(spec, false)
	orderClause := searchOrderClause(spec.parentID, spec.sortBy)
	idQuery := fmt.Sprintf(`SELECT id FROM bookmarks%s ORDER BY %s;`, where, orderClause)

	sortedIDs, err := db.QueryAll(ctx, q, idQuery, scanInt64, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("query sorted search ids: %w", err)
	}

	allowed := make(map[int64]struct{}, len(spec.allowedIDs))
	for _, id := range spec.allowedIDs {
		allowed[id] = struct{}{}
	}

	matchedIDs := make([]int64, 0, min(len(sortedIDs), len(allowed)))
	for _, id := range sortedIDs {
		if _, ok := allowed[id]; ok {
			matchedIDs = append(matchedIDs, id)
		}
	}

	total := len(matchedIDs)
	if total == 0 {
		return []Bookmark{}, 0, nil
	}

	pageIDs := sliceWindow(matchedIDs, spec.limit, spec.offset)
	if len(pageIDs) == 0 {
		return []Bookmark{}, total, nil
	}

	byID, err := r.getByIDs(ctx, q, pageIDs)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Bookmark, 0, len(pageIDs))
	for _, id := range pageIDs {
		if item, ok := byID[id]; ok {
			out = append(out, item)
		}
	}
	return out, total, nil
}

// --- Query Parsing & SQL Builders ---

// splitQueryTerms splits raw search text on whitespace and routes terms by rune length:
// >= 3 runes use FTS5 trigram index; 1-2 rune terms fall back to LIKE substring matching.
func splitQueryTerms(raw string) (ftsTerms, shortTerms []string) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil, nil
	}

	seen := make(map[string]struct{}, len(fields))
	for _, term := range fields {
		if _, dup := seen[term]; dup {
			continue
		}
		seen[term] = struct{}{}
		if utf8.RuneCountInString(term) >= 3 {
			ftsTerms = append(ftsTerms, term)
		} else {
			shortTerms = append(shortTerms, term)
		}
	}
	return ftsTerms, shortTerms
}

// buildFTSMatchExpr wraps each term as a literal FTS5 phrase so punctuation and
// FTS5 keywords (-, :, *, ", OR, NOT) never trigger syntax errors.
func buildFTSMatchExpr(terms []string) string {
	quoted := make([]string, len(terms))
	for i, term := range terms {
		quoted[i] = `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
	}
	return strings.Join(quoted, " ")
}

func escapeLikePattern(term string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(term) + "%"
}

func buildSearchWhere(spec searchSpec, includeIDs bool) (string, []any) {
	var (
		clauses []string
		args    []any
	)
	if spec.parentID > 0 {
		clauses = append(clauses, `parent_id = ?`)
		args = append(args, spec.parentID)
	}
	if len(spec.ftsTerms) > 0 {
		clauses = append(clauses, `id IN (SELECT rowid FROM bookmarks_fts WHERE bookmarks_fts MATCH ?)`)
		args = append(args, buildFTSMatchExpr(spec.ftsTerms))
	}
	for _, term := range spec.shortTerms {
		pattern := escapeLikePattern(term)
		clauses = append(clauses, `(title LIKE ? ESCAPE '\' OR description LIKE ? ESCAPE '\' OR domain LIKE ? ESCAPE '\' OR url LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern, pattern, pattern)
	}
	if includeIDs {
		clauses = append(clauses, fmt.Sprintf(`id IN (%s)`, db.Placeholders(len(spec.allowedIDs))))
		args = append(args, int64Args(spec.allowedIDs)...)
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func searchOrderClause(parentID int64, sortBy SortOrder) string {
	if parentID > 0 {
		return childOrderClause(sortBy)
	}
	return bookmarkOrderClause(sortBy)
}

func sliceWindow(ids []int64, limit, offset int) []int64 {
	start := max(offset, 0)
	if start >= len(ids) {
		return nil
	}
	if limit <= 0 {
		return ids[start:]
	}
	return ids[start:min(start+limit, len(ids))]
}

func scanInt64(s db.RowScanner) (int64, error) {
	var id int64
	err := s.Scan(&id)
	return id, err
}
