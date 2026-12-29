package api

import (
	"context"
	"errors"
	"log/slog"

	"quickstash/internal/bookmark"
	"quickstash/internal/tag"
)

var errBookmarkTagServiceUnavailable = errors.New("bookmark tag service is not initialized")

// BookmarkTagService exposes bookmark-domain tag dictionary management to the frontend
// via MyGo RPC bindings. It is a thin adapter delegating to bookmark.Service.
type BookmarkTagService struct {
	svc *bookmark.Service
}

// NewBookmarkTagService creates a MyGo-bindable BookmarkTagService wrapping svc.
// A nil svc is permitted so `mygo generate` can inspect method signatures without
// bootstrapping SQLite.
func NewBookmarkTagService(svc *bookmark.Service) *BookmarkTagService {
	return &BookmarkTagService{svc: svc}
}

// List returns all bookmark tags sorted by name ascending with direct reference counts.
func (a *BookmarkTagService) List(ctx context.Context) ([]tag.RefInfo, error) {
	if a == nil || a.svc == nil {
		return nil, errBookmarkTagServiceUnavailable
	}
	items, err := a.svc.ListTags(ctx)
	if err != nil {
		logUnexpectedBookmarkTagErr("list bookmark tags", err)
		return nil, err
	}
	return items, nil
}

// Suggest returns up to limit bookmark tags matching query.
func (a *BookmarkTagService) Suggest(ctx context.Context, query string, limit int) ([]tag.Tag, error) {
	if a == nil || a.svc == nil {
		return nil, errBookmarkTagServiceUnavailable
	}
	items, err := a.svc.SuggestTags(ctx, query, limit)
	if err != nil {
		logUnexpectedBookmarkTagErr("suggest bookmark tags", err, "query", query)
		return nil, err
	}
	return items, nil
}

// Create validates, lowercases, and inserts a new bookmark tag.
func (a *BookmarkTagService) Create(ctx context.Context, name string) (tag.Tag, error) {
	if a == nil || a.svc == nil {
		return tag.Tag{}, errBookmarkTagServiceUnavailable
	}
	created, err := a.svc.CreateTag(ctx, name)
	if err != nil {
		logUnexpectedBookmarkTagErr("create bookmark tag", err, "name", name)
		return tag.Tag{}, err
	}
	return created, nil
}

// Rename lowercases newName and updates an existing bookmark tag. Collisions return ErrAlreadyExists.
func (a *BookmarkTagService) Rename(ctx context.Context, id int64, newName string) (tag.Tag, error) {
	if a == nil || a.svc == nil {
		return tag.Tag{}, errBookmarkTagServiceUnavailable
	}
	updated, err := a.svc.RenameTag(ctx, id, newName)
	if err != nil {
		logUnexpectedBookmarkTagErr("rename bookmark tag", err, "id", id, "new_name", newName)
		return tag.Tag{}, err
	}
	return updated, nil
}

// Merge migrates all bookmark associations from sourceID into targetID and deletes sourceID.
func (a *BookmarkTagService) Merge(ctx context.Context, sourceID, targetID int64) (tag.Tag, error) {
	if a == nil || a.svc == nil {
		return tag.Tag{}, errBookmarkTagServiceUnavailable
	}
	merged, err := a.svc.MergeTags(ctx, sourceID, targetID)
	if err != nil {
		logUnexpectedBookmarkTagErr("merge bookmark tags", err, "source_id", sourceID, "target_id", targetID)
		return tag.Tag{}, err
	}
	return merged, nil
}

// Delete removes a bookmark tag and all of its bookmark associations.
func (a *BookmarkTagService) Delete(ctx context.Context, id int64) error {
	if a == nil || a.svc == nil {
		return errBookmarkTagServiceUnavailable
	}
	if err := a.svc.DeleteTag(ctx, id); err != nil {
		logUnexpectedBookmarkTagErr("delete bookmark tag", err, "id", id)
		return err
	}
	return nil
}

// PruneUnused deletes all bookmark tags with zero references and returns the count removed.
func (a *BookmarkTagService) PruneUnused(ctx context.Context) (int64, error) {
	if a == nil || a.svc == nil {
		return 0, errBookmarkTagServiceUnavailable
	}
	pruned, err := a.svc.PruneUnusedTags(ctx)
	if err != nil {
		logUnexpectedBookmarkTagErr("prune unused bookmark tags", err)
		return 0, err
	}
	return pruned, nil
}

func logUnexpectedBookmarkTagErr(op string, err error, attrs ...any) {
	if errors.Is(err, tag.ErrInvalidName) ||
		errors.Is(err, tag.ErrAlreadyExists) ||
		errors.Is(err, tag.ErrNotFound) ||
		errors.Is(err, tag.ErrSameTag) ||
		errors.Is(err, tag.ErrInvalidID) {
		return
	}
	args := append([]any{"op", op, "err", err}, attrs...)
	slog.Error("bookmark tag api failure", args...)
}
