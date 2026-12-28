package tag

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"quickstash/internal/db"
)

// Service coordinates SQLite tag persistence and the full in-memory tag index.
// All mutations update memory strictly after SQLite commits so rolled-back
// transactions never leave stale state behind; all reads execute in memory.
type Service struct {
	db   *db.DB
	repo *repo
	idx  *index
	now  func() int64
}

// NewService constructs a tag Service and hydrates its in-memory index directly
// from SQLite (no separate disk cache file).
func NewService(ctx context.Context, database *db.DB) (*Service, error) {
	if database == nil {
		return nil, errors.New("tag service requires a non-nil database")
	}
	s := &Service{
		db:   database,
		repo: newRepo(database),
		idx:  newIndex(),
		now:  func() int64 { return time.Now().Unix() },
	}
	if err := s.Reload(ctx); err != nil {
		return nil, fmt.Errorf("initial tag index load: %w", err)
	}
	return s, nil
}

// Reload rebuilds the entire in-memory tag index from SQLite.
func (s *Service) Reload(ctx context.Context) error {
	snap, err := s.repo.loadSnapshot(ctx, s.db.SQL())
	if err != nil {
		return err
	}
	s.idx.reset(snap)
	return nil
}

// ListTags returns all tags sorted by name ascending with dynamically computed
// direct reference counts purely from memory.
func (s *Service) ListTags() []TagRefInfo {
	return s.idx.listTagRefInfos()
}

// SuggestTags performs fast in-memory autocomplete matching against cached tag names.
func (s *Service) SuggestTags(query string, limit int) []Tag {
	return s.idx.suggest(query, limit)
}

// CreateTag validates and inserts a new tag.
func (s *Service) CreateTag(ctx context.Context, rawName string) (Tag, error) {
	name, err := NormalizeName(rawName)
	if err != nil {
		return Tag{}, err
	}
	created, err := s.repo.createTag(ctx, s.db.SQL(), name, s.now())
	if err != nil {
		return Tag{}, err
	}
	s.idx.upsertTags(created)
	return created, nil
}

// RenameTag renames an existing tag. If newName collides with another existing tag,
// RenameTag returns ErrAlreadyExists so callers can direct the user to MergeTags.
func (s *Service) RenameTag(ctx context.Context, id int64, rawNewName string) (Tag, error) {
	newName, err := NormalizeName(rawNewName)
	if err != nil {
		return Tag{}, err
	}
	updated, err := s.repo.renameTag(ctx, s.db.SQL(), id, newName)
	if err != nil {
		return Tag{}, err
	}
	s.idx.upsertTags(updated)
	return updated, nil
}

// MergeTags migrates all entity associations from sourceID to targetID in a single
// transaction, deletes sourceID, and refreshes the in-memory index.
func (s *Service) MergeTags(ctx context.Context, sourceID, targetID int64) (Tag, error) {
	if sourceID == targetID {
		return Tag{}, ErrSameTag
	}
	target, err := db.WithTxResult(ctx, s.db, func(tx *sql.Tx) (Tag, error) {
		return s.repo.mergeTagsTx(ctx, tx, sourceID, targetID)
	})
	if err != nil {
		return Tag{}, err
	}
	if err := s.Reload(context.WithoutCancel(ctx)); err != nil {
		return Tag{}, fmt.Errorf("reload tag index after merge: %w", err)
	}
	return target, nil
}

// DeleteTag removes a tag and all of its entity associations in a single transaction,
// then refreshes the in-memory index.
func (s *Service) DeleteTag(ctx context.Context, id int64) error {
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		return s.repo.deleteTagTx(ctx, tx, id)
	})
	if err != nil {
		return err
	}
	if err := s.Reload(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("reload tag index after delete: %w", err)
	}
	return nil
}

// PruneUnusedTags deletes all tags with zero direct references and returns the count deleted.
func (s *Service) PruneUnusedTags(ctx context.Context) (int64, error) {
	pruned, err := s.repo.pruneUnusedTags(ctx, s.db.SQL())
	if err != nil {
		return 0, err
	}
	if pruned > 0 {
		if err := s.Reload(context.WithoutCancel(ctx)); err != nil {
			return 0, fmt.Errorf("reload tag index after prune: %w", err)
		}
	}
	return pruned, nil
}

// SetEntityTags replaces an entity's direct tags using raw tag names, creating
// missing tags on demand within a single transaction.
func (s *Service) SetEntityTags(
	ctx context.Context,
	entityType EntityType,
	entityID int64,
	rawNames []string,
) ([]Tag, error) {
	var (
		tags     []Tag
		onCommit func()
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		tags, onCommit, txErr = s.SetEntityTagsTx(ctx, tx, entityType, entityID, rawNames)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	onCommit()
	return tags, nil
}

// SetEntityTagsTx replaces an entity's direct tags inside a caller-managed transaction.
// The caller MUST invoke the returned onCommit hook only after the transaction commits
// successfully, ensuring rolled-back writes never pollute the in-memory index.
func (s *Service) SetEntityTagsTx(
	ctx context.Context,
	tx *sql.Tx,
	entityType EntityType,
	entityID int64,
	rawNames []string,
) ([]Tag, func(), error) {
	names, err := NormalizeNames(rawNames)
	if err != nil {
		return nil, nil, err
	}
	if err := validateEntityTarget(entityType, entityID); err != nil {
		return nil, nil, err
	}
	tags, parentID, err := s.repo.setEntityTagsTx(ctx, tx, entityType, entityID, names, s.now())
	if err != nil {
		return nil, nil, err
	}

	onCommit := func() {
		s.idx.applyEntityTags(entityType, entityID, parentID, tags)
	}
	return tags, onCommit, nil
}

// DeleteEntityTagsTx removes all tag associations for an entity inside a caller-managed
// transaction. Invoke onCommit only after the transaction commits.
func (s *Service) DeleteEntityTagsTx(
	ctx context.Context,
	tx *sql.Tx,
	entityType EntityType,
	entityID int64,
) (func(), error) {
	if err := validateEntityTarget(entityType, entityID); err != nil {
		return nil, err
	}
	if err := s.repo.deleteEntityTags(ctx, tx, entityType, entityID); err != nil {
		return nil, err
	}
	onCommit := func() {
		s.idx.clearEntityTags(entityType, entityID)
	}
	return onCommit, nil
}

// RegisterBookmark records or updates a committed bookmark's parent link in the in-memory
// index (parentID = 0 for site roots) so untagged bookmarks participate accurately in
// GetEntityTags and exclude-only searches.
func (s *Service) RegisterBookmark(id, parentID int64) {
	s.idx.registerBookmark(id, parentID)
}

// UnregisterBookmark removes a deleted bookmark and its tags from the in-memory index after commit.
func (s *Service) UnregisterBookmark(id int64) {
	s.idx.unregisterBookmark(id)
}

// GetEntityTags returns an entity's direct tags and inherited tags separately without
// cross-deduplication, served purely from memory.
func (s *Service) GetEntityTags(entityType EntityType, entityID int64) (EntityTags, error) {
	if err := validateEntityTarget(entityType, entityID); err != nil {
		return EntityTags{}, err
	}
	return s.idx.getEntityTags(entityType, entityID)
}

// GetBookmarkTagsBatch resolves both own and inherited tags for a batch of bookmarks
// purely from memory.
func (s *Service) GetBookmarkTagsBatch(ids []int64) map[int64]EntityTags {
	return s.idx.bookmarkTagsBatch(ids)
}

// MatchBookmarks evaluates a multi-tag AND/OR/NOT filter across all bookmarks (sites
// and pages as peers, with child bookmarks inheriting parent tags) in memory.
func (s *Service) MatchBookmarks(filter Filter) MatchResult {
	return s.idx.matchBookmarks(filter)
}

func validateEntityTarget(entityType EntityType, entityID int64) error {
	if !entityType.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidEntityType, entityType)
	}
	if entityID <= 0 {
		return fmt.Errorf("%w: %d", ErrInvalidEntityID, entityID)
	}
	return nil
}
