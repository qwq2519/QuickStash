package api

import (
	"context"
	"errors"
	"log/slog"

	"quickstash/internal/tag"
)

var errTagServiceUnavailable = errors.New("tag service is not initialized")

// TagService exposes tag dictionary management and entity tagging to the frontend
// via MyGo RPC bindings. It is a thin adapter with no business logic.
type TagService struct {
	svc *tag.Service
}

// NewTagService creates a MyGo-bindable TagService wrapping svc.
// A nil svc is permitted so `mygo generate` can inspect method signatures without
// bootstrapping SQLite.
func NewTagService(svc *tag.Service) *TagService {
	return &TagService{svc: svc}
}

// List returns all tags sorted by name ascending along with direct reference counts.
func (a *TagService) List() ([]tag.TagRefInfo, error) {
	if a == nil || a.svc == nil {
		return nil, errTagServiceUnavailable
	}
	return a.svc.ListTags(), nil
}

// Suggest returns up to limit tags matching query from the in-memory index.
func (a *TagService) Suggest(query string, limit int) ([]tag.Tag, error) {
	if a == nil || a.svc == nil {
		return nil, errTagServiceUnavailable
	}
	return a.svc.SuggestTags(query, limit), nil
}

// Create validates and creates a new tag.
func (a *TagService) Create(ctx context.Context, name string) (tag.Tag, error) {
	if a == nil || a.svc == nil {
		return tag.Tag{}, errTagServiceUnavailable
	}
	created, err := a.svc.CreateTag(ctx, name)
	if err != nil {
		logUnexpectedTagErr("create tag", err, "name", name)
		return tag.Tag{}, err
	}
	return created, nil
}

// Rename updates an existing tag's name. Collisions are rejected with a merge hint.
func (a *TagService) Rename(ctx context.Context, id int64, newName string) (tag.Tag, error) {
	if a == nil || a.svc == nil {
		return tag.Tag{}, errTagServiceUnavailable
	}
	updated, err := a.svc.RenameTag(ctx, id, newName)
	if err != nil {
		logUnexpectedTagErr("rename tag", err, "id", id, "new_name", newName)
		return tag.Tag{}, err
	}
	return updated, nil
}

// Merge migrates all associations from sourceID into targetID and deletes sourceID.
func (a *TagService) Merge(ctx context.Context, sourceID, targetID int64) (tag.Tag, error) {
	if a == nil || a.svc == nil {
		return tag.Tag{}, errTagServiceUnavailable
	}
	merged, err := a.svc.MergeTags(ctx, sourceID, targetID)
	if err != nil {
		logUnexpectedTagErr("merge tags", err, "source_id", sourceID, "target_id", targetID)
		return tag.Tag{}, err
	}
	return merged, nil
}

// Delete removes a tag and all of its entity associations.
func (a *TagService) Delete(ctx context.Context, id int64) error {
	if a == nil || a.svc == nil {
		return errTagServiceUnavailable
	}
	if err := a.svc.DeleteTag(ctx, id); err != nil {
		logUnexpectedTagErr("delete tag", err, "id", id)
		return err
	}
	return nil
}

// PruneUnused deletes all tags with zero direct references and returns the count removed.
func (a *TagService) PruneUnused(ctx context.Context) (int64, error) {
	if a == nil || a.svc == nil {
		return 0, errTagServiceUnavailable
	}
	pruned, err := a.svc.PruneUnusedTags(ctx)
	if err != nil {
		logUnexpectedTagErr("prune unused tags", err)
		return 0, err
	}
	return pruned, nil
}

// SetEntityTags replaces an entity's direct tags using raw tag names, creating missing tags on demand.
func (a *TagService) SetEntityTags(
	ctx context.Context,
	entityType tag.EntityType,
	entityID int64,
	names []string,
) ([]tag.Tag, error) {
	if a == nil || a.svc == nil {
		return nil, errTagServiceUnavailable
	}
	tags, err := a.svc.SetEntityTags(ctx, entityType, entityID, names)
	if err != nil {
		logUnexpectedTagErr("set entity tags", err, "entity_type", entityType, "entity_id", entityID)
		return nil, err
	}
	return tags, nil
}

// GetEntityTags returns an entity's own tags and inherited tags separately without deduplication.
func (a *TagService) GetEntityTags(entityType tag.EntityType, entityID int64) (tag.EntityTags, error) {
	if a == nil || a.svc == nil {
		return tag.EntityTags{}, errTagServiceUnavailable
	}
	tags, err := a.svc.GetEntityTags(entityType, entityID)
	if err != nil {
		logUnexpectedTagErr("get entity tags", err, "entity_type", entityType, "entity_id", entityID)
		return tag.EntityTags{}, err
	}
	return tags, nil
}

// logUnexpectedTagErr avoids noisy error logs for expected user-input or domain rejections.
func logUnexpectedTagErr(op string, err error, attrs ...any) {
	if errors.Is(err, tag.ErrInvalidName) ||
		errors.Is(err, tag.ErrAlreadyExists) ||
		errors.Is(err, tag.ErrNotFound) ||
		errors.Is(err, tag.ErrSameTag) ||
		errors.Is(err, tag.ErrInvalidEntityType) ||
		errors.Is(err, tag.ErrInvalidEntityID) ||
		errors.Is(err, tag.ErrEntityNotFound) {
		return
	}
	args := append([]any{"op", op, "err", err}, attrs...)
	slog.Error("tag api failure", args...)
}
