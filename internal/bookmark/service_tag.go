package bookmark

import (
	"context"
	"database/sql"
	"fmt"

	"quickstash/internal/tag"
)

// ListTags returns all bookmark-domain tags ordered by name ascending with direct reference counts.
func (s *Service) ListTags(ctx context.Context) ([]tag.RefInfo, error) {
	return s.repo.listTagsWithCount(ctx, s.db.SQL())
}

// SuggestTags returns up to limit bookmark tags matching query, prioritized by full prefix,
// hierarchy segment prefix (after "::"), and substring match.
func (s *Service) SuggestTags(ctx context.Context, query string, limit int) ([]tag.Tag, error) {
	all, err := s.repo.listAllTags(ctx, s.db.SQL())
	if err != nil {
		return nil, err
	}
	return tag.RankSuggest(all, query, limit), nil
}

// CreateTag normalizes (lowercases) rawName and inserts a new bookmark tag.
func (s *Service) CreateTag(ctx context.Context, rawName string) (tag.Tag, error) {
	name, err := tag.NormalizeName(rawName)
	if err != nil {
		return tag.Tag{}, err
	}
	return s.repo.createTag(ctx, s.db.SQL(), name)
}

// RenameTag normalizes newName and renames tag id, skipping disk writes when unchanged.
// Name collisions with another tag return tag.ErrAlreadyExists.
func (s *Service) RenameTag(ctx context.Context, id int64, rawNewName string) (tag.Tag, error) {
	if id <= 0 {
		return tag.Tag{}, fmt.Errorf("%w: %d", tag.ErrInvalidID, id)
	}
	newName, err := tag.NormalizeName(rawNewName)
	if err != nil {
		return tag.Tag{}, err
	}

	existing, err := s.repo.getTagByID(ctx, s.db.SQL(), id)
	if err != nil {
		return tag.Tag{}, err
	}
	if existing.Name == newName {
		return existing, nil
	}
	return s.repo.renameTag(ctx, s.db.SQL(), id, newName)
}

// MergeTags migrates all bookmark associations from sourceID into targetID and deletes sourceID.
func (s *Service) MergeTags(ctx context.Context, sourceID, targetID int64) (tag.Tag, error) {
	if sourceID <= 0 {
		return tag.Tag{}, fmt.Errorf("%w: %d", tag.ErrInvalidID, sourceID)
	}
	if targetID <= 0 {
		return tag.Tag{}, fmt.Errorf("%w: %d", tag.ErrInvalidID, targetID)
	}
	if sourceID == targetID {
		return tag.Tag{}, tag.ErrSameTag
	}

	var target tag.Tag
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		target, txErr = s.repo.mergeTagsTx(ctx, tx, sourceID, targetID)
		return txErr
	})
	if err != nil {
		return tag.Tag{}, err
	}
	return target, nil
}

// DeleteTag removes a bookmark tag and all of its bookmark_tag_map rows inside a transaction.
func (s *Service) DeleteTag(ctx context.Context, id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: %d", tag.ErrInvalidID, id)
	}
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		return s.repo.deleteTagTx(ctx, tx, id)
	})
}

// PruneUnusedTags deletes all bookmark tags with zero references and returns the count removed.
func (s *Service) PruneUnusedTags(ctx context.Context) (int64, error) {
	return s.repo.pruneUnusedTags(ctx, s.db.SQL())
}
