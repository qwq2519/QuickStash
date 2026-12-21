package tag

import (
	"context"
	"database/sql"
	"fmt"

	"quickstash/internal/db"
)

// indexSnapshot holds the complete SQLite state loaded into the in-memory tag index at startup.
type indexSnapshot struct {
	tags       []Tag
	siteIDs    []int64
	siteTagIDs map[int64][]int64
	pageSite   map[int64]int64
	pageTagIDs map[int64][]int64
}

type entityJoinSpec struct {
	entityType EntityType
	joinTable  string
	entityCol  string
	ownerQuery string
}

// entityJoinSpecs is the single source of truth for domain join tables and owner lookups.
// Adding a new taggable entity (e.g. folder/media in MVP 2) updates bindings, merge, and delete together.
var entityJoinSpecs = []entityJoinSpec{
	{
		entityType: EntitySite,
		joinTable:  "site_tags",
		entityCol:  "site_id",
		ownerQuery: `SELECT id FROM sites WHERE id = ?;`,
	},
	{
		entityType: EntityPage,
		joinTable:  "page_tags",
		entityCol:  "page_id",
		ownerQuery: `SELECT site_id FROM pages WHERE id = ?;`,
	},
}

type repo struct {
	db *db.DB
}

func newRepo(database *db.DB) *repo {
	return &repo{db: database}
}

func resolveEntitySpec(et EntityType, entityID int64) (entityJoinSpec, error) {
	for _, spec := range entityJoinSpecs {
		if spec.entityType == et {
			if entityID <= 0 {
				return entityJoinSpec{}, fmt.Errorf("%w: %d", ErrInvalidEntityID, entityID)
			}
			return spec, nil
		}
	}
	return entityJoinSpec{}, fmt.Errorf("%w: %q", ErrInvalidEntityType, et)
}

func validateEntityRef(et EntityType, entityID int64) (joinTable, entityCol string, err error) {
	spec, err := resolveEntitySpec(et, entityID)
	if err != nil {
		return "", "", err
	}
	return spec.joinTable, spec.entityCol, nil
}

// --- Snapshot ---

// loadSnapshot reads all tag dictionary entries, entity IDs, page->site ownership,
// and tag join rows in one pass to hydrate or rebuild the in-memory index.
func (r *repo) loadSnapshot(ctx context.Context, q db.DBTX) (indexSnapshot, error) {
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

func (r *repo) loadAllTags(ctx context.Context, q db.DBTX) ([]Tag, error) {
	tags, err := db.QueryAll(ctx, q, `SELECT id, name, created_at FROM tags ORDER BY name ASC;`, scanTag)
	if err != nil {
		return nil, fmt.Errorf("load all tags: %w", err)
	}
	return tags, nil
}

func (r *repo) loadAllSiteIDs(ctx context.Context, q db.DBTX) ([]int64, error) {
	ids, err := db.QueryAll(ctx, q, `SELECT id FROM sites ORDER BY id ASC;`, scanInt64)
	if err != nil {
		return nil, fmt.Errorf("load site ids: %w", err)
	}
	return ids, nil
}

func (r *repo) loadAllPageSites(ctx context.Context, q db.DBTX) (map[int64]int64, error) {
	pairs, err := db.QueryAll(ctx, q, `SELECT id, site_id FROM pages ORDER BY id ASC;`, scanIDPair)
	if err != nil {
		return nil, fmt.Errorf("load page site mappings: %w", err)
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

	args := make([]any, len(names))
	for i, n := range names {
		args[i] = n
	}
	stmt := fmt.Sprintf(
		`SELECT id, name, created_at FROM tags WHERE name IN (%s) ORDER BY name ASC;`,
		db.Placeholders(len(names)),
	)
	tags, err := db.QueryAll(ctx, q, stmt, scanTag, args...)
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
	for _, spec := range entityJoinSpecs {
		rebind := fmt.Sprintf(
			`INSERT OR IGNORE INTO %s (%s, tag_id) SELECT %s, ? FROM %s WHERE tag_id = ?;`,
			spec.joinTable, spec.entityCol, spec.entityCol, spec.joinTable,
		)
		if _, err := tx.ExecContext(ctx, rebind, targetID, sourceID); err != nil {
			return Tag{}, fmt.Errorf("rebind %s from %d to %d: %w", spec.joinTable, sourceID, targetID, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE tag_id = ?;`, spec.joinTable), sourceID); err != nil {
			return Tag{}, fmt.Errorf("clear %s for tag %d: %w", spec.joinTable, sourceID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE id = ?;`, sourceID); err != nil {
		return Tag{}, fmt.Errorf("delete merged source tag %d: %w", sourceID, err)
	}
	return target, nil
}

func (r *repo) deleteTagTx(ctx context.Context, tx *sql.Tx, id int64) error {
	// Schema runs with foreign_keys = OFF; clean up all join tables explicitly.
	for _, spec := range entityJoinSpecs {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE tag_id = ?;`, spec.joinTable), id); err != nil {
			return fmt.Errorf("delete %s for tag %d: %w", spec.joinTable, id, err)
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

func (r *repo) pruneUnusedTags(ctx context.Context, exec db.DBTX) (int64, error) {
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

// --- Entity Tag Bindings ---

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
	spec, err := resolveEntitySpec(entityType, entityID)
	if err != nil {
		return nil, 0, err
	}

	// Without SQLite foreign keys, verify the owner exists before writing join rows.
	ownerSiteID, found, err := db.QueryOne(ctx, tx, spec.ownerQuery, scanInt64, entityID)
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

	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s = ?;`, spec.joinTable, spec.entityCol), entityID); err != nil {
		return nil, 0, fmt.Errorf("clear %s for %s=%d: %w", spec.joinTable, spec.entityCol, entityID, err)
	}

	if len(tags) > 0 {
		args := make([]any, 0, len(tags)*2)
		for _, t := range tags {
			args = append(args, entityID, t.ID)
		}
		stmt := fmt.Sprintf(
			`INSERT INTO %s (%s, tag_id) VALUES %s;`,
			spec.joinTable, spec.entityCol, db.PairPlaceholders(len(tags)),
		)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return nil, 0, fmt.Errorf("batch bind tags to %s %d: %w", entityType, entityID, err)
		}
	}
	return tags, ownerSiteID, nil
}

func (r *repo) deleteEntityTags(ctx context.Context, exec db.DBTX, entityType EntityType, entityID int64) error {
	spec, err := resolveEntitySpec(entityType, entityID)
	if err != nil {
		return err
	}
	if _, err := exec.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s = ?;`, spec.joinTable, spec.entityCol), entityID); err != nil {
		return fmt.Errorf("delete %s for %s=%d: %w", spec.joinTable, spec.entityCol, entityID, err)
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

func scanInt64(s db.RowScanner) (int64, error) {
	var id int64
	err := s.Scan(&id)
	return id, err
}

func scanIDPair(s db.RowScanner) (idPair, error) {
	var p idPair
	err := s.Scan(&p.first, &p.second)
	return p, err
}
