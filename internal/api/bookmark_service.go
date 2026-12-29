package api

import (
	"context"
	"errors"
	"log/slog"

	"quickstash/internal/bookmark"
	"quickstash/internal/tag"
)

var errBookmarkServiceUnavailable = errors.New("bookmark service is not initialized")

// BookmarkService exposes flat bookmark management, full-result filtering, and metadata/domain-icon
// fetching to the frontend via MyGo RPC bindings. It is a thin adapter with no business logic.
type BookmarkService struct {
	svc *bookmark.Service
}

// NewBookmarkService creates a MyGo-bindable BookmarkService wrapping svc.
// A nil svc is permitted so `mygo generate` can inspect method signatures without
// bootstrapping SQLite.
func NewBookmarkService(svc *bookmark.Service) *BookmarkService {
	return &BookmarkService{svc: svc}
}

// InspectURL validates and normalizes rawURL and checks for existing duplicates.
func (a *BookmarkService) InspectURL(ctx context.Context, rawURL string) (bookmark.URLInspectResult, error) {
	if a == nil || a.svc == nil {
		return bookmark.URLInspectResult{}, errBookmarkServiceUnavailable
	}
	res, err := a.svc.InspectURL(ctx, rawURL)
	if err != nil {
		logUnexpectedBookmarkErr("inspect url", err, "url", rawURL)
		return bookmark.URLInspectResult{}, err
	}
	return res, nil
}

// Create inserts a flat bookmark, binds any tags, and caches the domain's favicon if absent.
func (a *BookmarkService) Create(ctx context.Context, in bookmark.CreateInput) (bookmark.BookmarkItem, error) {
	if a == nil || a.svc == nil {
		return bookmark.BookmarkItem{}, errBookmarkServiceUnavailable
	}
	created, err := a.svc.Create(ctx, in)
	if err != nil {
		logUnexpectedBookmarkErr("create bookmark", err, "url", in.URL)
		return bookmark.BookmarkItem{}, err
	}
	return created, nil
}

// Get returns full details for a bookmark by ID.
func (a *BookmarkService) Get(ctx context.Context, id int64) (bookmark.BookmarkItem, error) {
	if a == nil || a.svc == nil {
		return bookmark.BookmarkItem{}, errBookmarkServiceUnavailable
	}
	item, err := a.svc.Get(ctx, id)
	if err != nil {
		logUnexpectedBookmarkErr("get bookmark", err, "id", id)
		return bookmark.BookmarkItem{}, err
	}
	return item, nil
}

// Update accepts the full bookmark payload and persists only changed fields or tag sets.
func (a *BookmarkService) Update(ctx context.Context, in bookmark.UpdateInput) (bookmark.BookmarkItem, error) {
	if a == nil || a.svc == nil {
		return bookmark.BookmarkItem{}, errBookmarkServiceUnavailable
	}
	updated, err := a.svc.Update(ctx, in)
	if err != nil {
		logUnexpectedBookmarkErr("update bookmark", err, "id", in.ID)
		return bookmark.BookmarkItem{}, err
	}
	return updated, nil
}

// Delete removes a bookmark, its tag links, its managed attachment copies, and any orphaned domain icon.
func (a *BookmarkService) Delete(ctx context.Context, id int64) error {
	if a == nil || a.svc == nil {
		return errBookmarkServiceUnavailable
	}
	if err := a.svc.Delete(ctx, id); err != nil {
		logUnexpectedBookmarkErr("delete bookmark", err, "id", id)
		return err
	}
	return nil
}

// List returns all matching bookmarks (without pagination) hydrated with tags, icons, and attachment counts.
func (a *BookmarkService) List(ctx context.Context, in bookmark.ListInput) ([]bookmark.BookmarkItem, error) {
	if a == nil || a.svc == nil {
		return nil, errBookmarkServiceUnavailable
	}
	items, err := a.svc.List(ctx, in)
	if err != nil {
		logUnexpectedBookmarkErr("list bookmarks", err, "query", in.Query, "domain", in.Domain)
		return nil, err
	}
	return items, nil
}

// FetchPageMeta performs best-effort HTML <head> title and description extraction without fetching icons.
func (a *BookmarkService) FetchPageMeta(ctx context.Context, rawURL string) (bookmark.PageMeta, error) {
	if a == nil || a.svc == nil {
		return bookmark.PageMeta{}, errBookmarkServiceUnavailable
	}
	meta, err := a.svc.FetchPageMeta(ctx, rawURL)
	if err != nil {
		logUnexpectedBookmarkErr("fetch page meta", err, "url", rawURL)
		return bookmark.PageMeta{}, err
	}
	return meta, nil
}

// RefreshDomainIcon re-fetches the cached favicon for domain and broadcasts the result
// via the bookmark:domainIconUpdated event.
func (a *BookmarkService) RefreshDomainIcon(ctx context.Context, domain string) error {
	if a == nil || a.svc == nil {
		return errBookmarkServiceUnavailable
	}
	if err := a.svc.RefreshDomainIcon(ctx, domain); err != nil {
		logUnexpectedBookmarkErr("refresh domain icon", err, "domain", domain)
		return err
	}
	return nil
}

func logUnexpectedBookmarkErr(op string, err error, attrs ...any) {
	if errors.Is(err, bookmark.ErrNotFound) ||
		errors.Is(err, bookmark.ErrInvalidID) ||
		errors.Is(err, bookmark.ErrInvalidURL) ||
		errors.Is(err, bookmark.ErrInvalidDomain) ||
		errors.Is(err, bookmark.ErrInvalidSort) ||
		errors.Is(err, tag.ErrInvalidName) {
		return
	}
	args := append([]any{"op", op, "err", err}, attrs...)
	slog.Error("bookmark api failure", args...)
}
