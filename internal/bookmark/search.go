package bookmark

import (
	"context"
	"fmt"

	"quickstash/internal/tag"
)

// SearchInput combines free-text search, multi-tag AND/OR/NOT filtering, optional
// parent-site scoping, sorting, and optional pagination.
// Sites and pages are always evaluated as peers; leaving Limit <= 0 returns all matches.
type SearchInput struct {
	Query     string     `json:"query"`
	TagFilter tag.Filter `json:"tagFilter"`
	ParentID  int64      `json:"parentId"`
	SortBy    SortOrder  `json:"sortBy"`
	Limit     int        `json:"limit"`
	Offset    int        `json:"offset"`
}

// SearchResult returns matching bookmarks as flat BookmarkDetail entries along with
// the total match count before optional pagination.
type SearchResult struct {
	Items []BookmarkDetail `json:"items"`
	Total int              `json:"total"`
}

// Search evaluates multi-tag filters in memory (with parent-to-child tag inheritance),
// intersects them with single-table FTS5/LIKE text matching, and hydrates full details
// in flat batch queries without N+1 round trips.
func (s *Service) Search(ctx context.Context, in SearchInput) (SearchResult, error) {
	if in.ParentID < 0 {
		return SearchResult{}, fmt.Errorf("%w: %d", ErrInvalidID, in.ParentID)
	}
	sortBy, err := normalizeSortOrder(in.SortBy)
	if err != nil {
		return SearchResult{}, err
	}

	// Step 1: pure-memory multi-tag evaluation (zero SQL).
	tagMatch := s.tags.MatchBookmarks(in.TagFilter)
	if !tagMatch.AllMatched && len(tagMatch.IDs) == 0 {
		return SearchResult{Items: []BookmarkDetail{}, Total: 0}, nil
	}

	// Step 2: single-table text, parent-scope, and tag-ID intersection query.
	ftsTerms, shortTerms := splitQueryTerms(in.Query)
	rows, total, err := s.repo.searchBookmarks(ctx, s.db.SQL(), searchSpec{
		ftsTerms:    ftsTerms,
		shortTerms:  shortTerms,
		parentID:    in.ParentID,
		filterByIDs: !tagMatch.AllMatched,
		allowedIDs:  tagMatch.IDs,
		sortBy:      sortBy,
		limit:       in.Limit,
		offset:      in.Offset,
	})
	if err != nil {
		return SearchResult{}, err
	}
	if len(rows) == 0 {
		return SearchResult{Items: []BookmarkDetail{}, Total: total}, nil
	}

	// Step 3: batch-hydrate parent refs, child counts, tags, and optional attachment counts.
	items, err := s.hydrateDetails(ctx, rows)
	if err != nil {
		return SearchResult{}, err
	}
	return SearchResult{Items: items, Total: total}, nil
}

func (s *Service) hydrateDetails(ctx context.Context, rows []Bookmark) ([]BookmarkDetail, error) {
	allIDs := make([]int64, len(rows))
	var (
		siteIDs      []int64
		parentIDSet  = make(map[int64]struct{})
		parentIDList []int64
	)
	for i, row := range rows {
		allIDs[i] = row.ID
		if row.IsSite() {
			siteIDs = append(siteIDs, row.ID)
			continue
		}
		if _, seen := parentIDSet[row.ParentID]; !seen {
			parentIDSet[row.ParentID] = struct{}{}
			parentIDList = append(parentIDList, row.ParentID)
		}
	}

	var (
		parentsByID map[int64]Bookmark
		childCounts map[int64]int
		attCounts   map[int64]int
		err         error
	)
	if len(parentIDList) > 0 {
		parentsByID, err = s.repo.getByIDs(ctx, s.db.SQL(), parentIDList)
		if err != nil {
			return nil, err
		}
	}
	if len(siteIDs) > 0 {
		childCounts, err = s.repo.countChildrenByParentIDs(ctx, s.db.SQL(), siteIDs)
		if err != nil {
			return nil, err
		}
	}
	if s.attachments != nil {
		attCounts, err = s.attachments.CountByBookmarks(ctx, allIDs)
		if err != nil {
			return nil, fmt.Errorf("batch count bookmark attachments: %w", err)
		}
	}

	tagsByID := s.tags.GetBookmarkTagsBatch(allIDs)
	out := make([]BookmarkDetail, len(rows))
	for i, row := range rows {
		var parentRef *BookmarkRef
		if !row.IsSite() {
			if parent, ok := parentsByID[row.ParentID]; ok {
				ref := parent.Ref()
				parentRef = &ref
			}
		}
		et := tagsByID[row.ID]
		out[i] = BookmarkDetail{
			BookmarkSummary: BookmarkSummary{
				Bookmark:   row,
				ChildCount: childCounts[row.ID],
				OwnTags:    nonNilTags(et.Own),
			},
			Parent:          parentRef,
			InheritedTags:   nonNilTags(et.Inherited),
			AttachmentCount: attCounts[row.ID],
		}
	}
	return out, nil
}
