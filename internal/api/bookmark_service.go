package api

import (
	"context"
	"errors"
	"log/slog"

	"quickstash/internal/bookmark"
	"quickstash/internal/tag"
)

var errBookmarkServiceUnavailable = errors.New("bookmark service is not initialized")

// BookmarkService exposes unified bookmark management, search, and metadata/favicon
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

// InspectURL validates and normalizes rawURL, reports whether it is a bare root URL,
// previews the owning site root, and checks for duplicates.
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

// CreateBookmark creates a site root or child page based on ParentID and URL structure.
// ParentID > 0 attaches directly under that site root; ParentID == 0 auto-detects site root
// vs child page (auto-creating the domain's site root when needed).
func (a *BookmarkService) CreateBookmark(ctx context.Context, in bookmark.CreateBookmarkInput) (bookmark.BookmarkDetail, error) {
	if a == nil || a.svc == nil {
		return bookmark.BookmarkDetail{}, errBookmarkServiceUnavailable
	}
	created, err := a.svc.CreateBookmark(ctx, in)
	if err != nil {
		logUnexpectedBookmarkErr("create bookmark", err, "url", in.URL, "parent_id", in.ParentID)
		return bookmark.BookmarkDetail{}, err
	}
	return created, nil
}

// Get returns full details for any bookmark (site root or child page).
func (a *BookmarkService) Get(ctx context.Context, id int64) (bookmark.BookmarkDetail, error) {
	if a == nil || a.svc == nil {
		return bookmark.BookmarkDetail{}, errBookmarkServiceUnavailable
	}
	detail, err := a.svc.Get(ctx, id)
	if err != nil {
		logUnexpectedBookmarkErr("get bookmark", err, "id", id)
		return bookmark.BookmarkDetail{}, err
	}
	return detail, nil
}

// Update edits a bookmark's metadata, optional parent site attribution, and optional direct tags.
func (a *BookmarkService) Update(ctx context.Context, in bookmark.UpdateBookmarkInput) (bookmark.BookmarkDetail, error) {
	if a == nil || a.svc == nil {
		return bookmark.BookmarkDetail{}, errBookmarkServiceUnavailable
	}
	updated, err := a.svc.Update(ctx, in)
	if err != nil {
		logUnexpectedBookmarkErr("update bookmark", err, "id", in.ID)
		return bookmark.BookmarkDetail{}, err
	}
	return updated, nil
}

// Delete removes a bookmark and its direct tags. Site roots with remaining child pages are rejected.
func (a *BookmarkService) Delete(ctx context.Context, id int64, opts bookmark.DeleteOptions) error {
	if a == nil || a.svc == nil {
		return errBookmarkServiceUnavailable
	}
	if err := a.svc.Delete(ctx, id, opts); err != nil {
		logUnexpectedBookmarkErr("delete bookmark", err, "id", id)
		return err
	}
	return nil
}

// ListSites returns all site roots ordered by SortBy with child counts and direct tags.
func (a *BookmarkService) ListSites(ctx context.Context, in bookmark.ListSitesInput) ([]bookmark.BookmarkSummary, error) {
	if a == nil || a.svc == nil {
		return nil, errBookmarkServiceUnavailable
	}
	sites, err := a.svc.ListSites(ctx, in)
	if err != nil {
		logUnexpectedBookmarkErr("list sites", err, "sort_by", in.SortBy)
		return nil, err
	}
	return sites, nil
}

// ListChildren returns child pages owned by ParentID with sorting and optional pagination.
func (a *BookmarkService) ListChildren(ctx context.Context, in bookmark.ListChildrenInput) (bookmark.BookmarkListResult, error) {
	if a == nil || a.svc == nil {
		return bookmark.BookmarkListResult{}, errBookmarkServiceUnavailable
	}
	res, err := a.svc.ListChildren(ctx, in)
	if err != nil {
		logUnexpectedBookmarkErr("list children", err, "parent_id", in.ParentID)
		return bookmark.BookmarkListResult{}, err
	}
	return res, nil
}

// Search runs combined full-text and multi-tag AND/OR/NOT filtering across sites and pages as peers.
func (a *BookmarkService) Search(ctx context.Context, in bookmark.SearchInput) (bookmark.SearchResult, error) {
	if a == nil || a.svc == nil {
		return bookmark.SearchResult{}, errBookmarkServiceUnavailable
	}
	res, err := a.svc.Search(ctx, in)
	if err != nil {
		logUnexpectedBookmarkErr("search bookmarks", err, "query", in.Query, "parent_id", in.ParentID)
		return bookmark.SearchResult{}, err
	}
	return res, nil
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

// FetchFavicon independently resolves and saves a favicon under QuickStashData/icons/.
func (a *BookmarkService) FetchFavicon(ctx context.Context, rawURL string) (bookmark.FaviconResult, error) {
	if a == nil || a.svc == nil {
		return bookmark.FaviconResult{}, errBookmarkServiceUnavailable
	}
	res, err := a.svc.FetchFavicon(ctx, rawURL)
	if err != nil {
		logUnexpectedBookmarkErr("fetch favicon", err, "url", rawURL)
		return bookmark.FaviconResult{}, err
	}
	return res, nil
}

// logUnexpectedBookmarkErr avoids noisy error logs for expected user-input or domain rejections.
func logUnexpectedBookmarkErr(op string, err error, attrs ...any) {
	if errors.Is(err, bookmark.ErrNotFound) ||
		errors.Is(err, bookmark.ErrSiteAlreadyExists) ||
		errors.Is(err, bookmark.ErrHasChildren) ||
		errors.Is(err, bookmark.ErrInvalidParent) ||
		errors.Is(err, bookmark.ErrInvalidID) ||
		errors.Is(err, bookmark.ErrInvalidURL) ||
		errors.Is(err, bookmark.ErrInvalidSort) ||
		errors.Is(err, tag.ErrInvalidName) {
		return
	}
	args := append([]any{"op", op, "err", err}, attrs...)
	slog.Error("bookmark api failure", args...)
}
