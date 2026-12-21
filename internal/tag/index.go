package tag

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// index maintains a lightweight, thread-safe in-memory mirror of the tag dictionary,
// entity ownership, and direct tag bindings so all tag reads and searches run with zero SQL.
// Every write method must be called only after the corresponding SQLite transaction commits.
type index struct {
	mu sync.RWMutex

	// Tag dictionary: O(1) lookup by ID + Name-ASC slice for ListTags and SuggestTags.
	tagsByID   map[int64]Tag
	sortedTags []Tag

	// Entity universe: tracks all existing sites and every page's parent site_id
	// so untagged entities work accurately in GetEntityTags and NOT-only filters.
	sites    map[int64]struct{}
	pageSite map[int64]int64

	// Direct tag bindings: entityID -> set of tagIDs (only entities with >= 1 tag are stored).
	siteTags map[int64]map[int64]struct{}
	pageTags map[int64]map[int64]struct{}
}

// ============================================================================
// Initialization & Full Reload
// ============================================================================

func newIndex() *index {
	return &index{
		tagsByID:   make(map[int64]Tag),
		sortedTags: []Tag{},
		sites:      make(map[int64]struct{}),
		pageSite:   make(map[int64]int64),
		siteTags:   make(map[int64]map[int64]struct{}),
		pageTags:   make(map[int64]map[int64]struct{}),
	}
}

// reset atomically swaps the entire in-memory mirror with a fresh SQLite snapshot.
func (idx *index) reset(snap indexSnapshot) {
	tagsByID := make(map[int64]Tag, len(snap.tags))
	sorted := make([]Tag, len(snap.tags))
	copy(sorted, snap.tags)
	slices.SortFunc(sorted, compareTagsByName)
	for _, t := range sorted {
		tagsByID[t.ID] = t
	}

	sites := make(map[int64]struct{}, len(snap.siteIDs))
	for _, id := range snap.siteIDs {
		sites[id] = struct{}{}
	}

	pageSite := make(map[int64]int64, len(snap.pageSite))
	for pageID, siteID := range snap.pageSite {
		pageSite[pageID] = siteID
		sites[siteID] = struct{}{}
	}

	siteTags := buildIDSetMap(snap.siteTagIDs)
	pageTags := buildIDSetMap(snap.pageTagIDs)

	idx.mu.Lock()
	idx.tagsByID = tagsByID
	idx.sortedTags = sorted
	idx.sites = sites
	idx.pageSite = pageSite
	idx.siteTags = siteTags
	idx.pageTags = pageTags
	idx.mu.Unlock()
}

// ============================================================================
// Post-Commit Mutations
// ============================================================================

// upsertTags inserts or updates tag dictionary entries and re-sorts the cached tag list.
func (idx *index) upsertTags(tags ...Tag) {
	if len(tags) == 0 {
		return
	}
	idx.mu.Lock()
	for _, t := range tags {
		idx.tagsByID[t.ID] = t
	}
	idx.rebuildSortedLocked()
	idx.mu.Unlock()
}

func (idx *index) registerSite(siteID int64) {
	if siteID <= 0 {
		return
	}
	idx.mu.Lock()
	idx.sites[siteID] = struct{}{}
	idx.mu.Unlock()
}

// unregisterSite removes a deleted site, its direct tags, and any cached child pages.
func (idx *index) unregisterSite(siteID int64) {
	idx.mu.Lock()
	delete(idx.sites, siteID)
	delete(idx.siteTags, siteID)
	for pageID, ownerSiteID := range idx.pageSite {
		if ownerSiteID == siteID {
			delete(idx.pageSite, pageID)
			delete(idx.pageTags, pageID)
		}
	}
	idx.mu.Unlock()
}

func (idx *index) registerPage(pageID, siteID int64) {
	if pageID <= 0 || siteID <= 0 {
		return
	}
	idx.mu.Lock()
	idx.sites[siteID] = struct{}{}
	idx.pageSite[pageID] = siteID
	idx.mu.Unlock()
}

func (idx *index) unregisterPage(pageID int64) {
	idx.mu.Lock()
	delete(idx.pageSite, pageID)
	delete(idx.pageTags, pageID)
	idx.mu.Unlock()
}

func (idx *index) setSiteTags(siteID int64, tagIDs []int64) {
	idx.mu.Lock()
	idx.sites[siteID] = struct{}{}
	setIDSet(idx.siteTags, siteID, tagIDs)
	idx.mu.Unlock()
}

func (idx *index) setPageTags(pageID, siteID int64, tagIDs []int64) {
	idx.mu.Lock()
	idx.sites[siteID] = struct{}{}
	idx.pageSite[pageID] = siteID
	setIDSet(idx.pageTags, pageID, tagIDs)
	idx.mu.Unlock()
}

func (idx *index) clearEntityTags(entityType EntityType, entityID int64) {
	idx.mu.Lock()
	switch entityType {
	case EntitySite:
		delete(idx.siteTags, entityID)
	case EntityPage:
		delete(idx.pageTags, entityID)
	}
	idx.mu.Unlock()
}

func (idx *index) rebuildSortedLocked() {
	sorted := make([]Tag, 0, len(idx.tagsByID))
	for _, t := range idx.tagsByID {
		sorted = append(sorted, t)
	}
	slices.SortFunc(sorted, compareTagsByName)
	idx.sortedTags = sorted
}

// ============================================================================
// Read-Only Queries (Zero SQL)
// ============================================================================

// listTagRefInfos returns all tags in Name-ASC order with dynamically computed
// direct reference counts (SiteCount, PageCount, RefCount).
func (idx *index) listTagRefInfos() []TagRefInfo {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	siteCounts := make(map[int64]int, len(idx.tagsByID))
	for _, set := range idx.siteTags {
		for tagID := range set {
			siteCounts[tagID]++
		}
	}
	pageCounts := make(map[int64]int, len(idx.tagsByID))
	for _, set := range idx.pageTags {
		for tagID := range set {
			pageCounts[tagID]++
		}
	}

	out := make([]TagRefInfo, len(idx.sortedTags))
	for i, t := range idx.sortedTags {
		sc := siteCounts[t.ID]
		pc := pageCounts[t.ID]
		out[i] = TagRefInfo{
			ID:        t.ID,
			Name:      t.Name,
			CreatedAt: t.CreatedAt,
			SiteCount: sc,
			PageCount: pc,
			RefCount:  sc + pc,
		}
	}
	return out
}

// getEntityTags returns an entity's own tags and inherited parent-site tags
// separately without cross-deduplication.
func (idx *index) getEntityTags(entityType EntityType, entityID int64) (EntityTags, error) {
	if _, _, err := validateEntityRef(entityType, entityID); err != nil {
		return EntityTags{}, err
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	switch entityType {
	case EntitySite:
		if _, ok := idx.sites[entityID]; !ok {
			return EntityTags{}, fmt.Errorf("%w: site id=%d", ErrEntityNotFound, entityID)
		}
		return EntityTags{
			Own:       idx.resolveSetLocked(idx.siteTags[entityID]),
			Inherited: []Tag{},
		}, nil

	case EntityPage:
		siteID, ok := idx.pageSite[entityID]
		if !ok {
			return EntityTags{}, fmt.Errorf("%w: page id=%d", ErrEntityNotFound, entityID)
		}
		return EntityTags{
			Own:       idx.resolveSetLocked(idx.pageTags[entityID]),
			Inherited: idx.resolveSetLocked(idx.siteTags[siteID]),
		}, nil

	default:
		return EntityTags{}, fmt.Errorf("%w: %q", ErrInvalidEntityType, entityType)
	}
}

func (idx *index) siteTagsMap(siteIDs []int64) map[int64][]Tag {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	out := make(map[int64][]Tag, len(siteIDs))
	for _, siteID := range siteIDs {
		out[siteID] = idx.resolveSetLocked(idx.siteTags[siteID])
	}
	return out
}

func (idx *index) pageTagsBatch(pageIDs []int64) map[int64]EntityTags {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	out := make(map[int64]EntityTags, len(pageIDs))
	for _, pageID := range pageIDs {
		siteID := idx.pageSite[pageID]
		out[pageID] = EntityTags{
			Own:       idx.resolveSetLocked(idx.pageTags[pageID]),
			Inherited: idx.resolveSetLocked(idx.siteTags[siteID]),
		}
	}
	return out
}

// suggest returns up to limit tags matching query in three priority tiers
// (preserving Name-ASC order within each tier):
//  1. Full-name prefix match
//  2. Hierarchy segment prefix match (after "::")
//  3. Substring match
func (idx *index) suggest(query string, limit int) []Tag {
	if limit <= 0 {
		limit = 20
	}
	q := strings.ToLower(strings.TrimSpace(query))

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	if q == "" {
		n := min(limit, len(idx.sortedTags))
		out := make([]Tag, n)
		copy(out, idx.sortedTags[:n])
		return out
	}

	var prefixMatches, segPrefixMatches, containsMatches []Tag
	for _, t := range idx.sortedTags {
		lower := strings.ToLower(t.Name)
		switch {
		case strings.HasPrefix(lower, q):
			prefixMatches = append(prefixMatches, t)
		case hasSegmentPrefix(lower, q):
			segPrefixMatches = append(segPrefixMatches, t)
		case strings.Contains(lower, q):
			containsMatches = append(containsMatches, t)
		}
	}

	out := make([]Tag, 0, min(limit, len(prefixMatches)+len(segPrefixMatches)+len(containsMatches)))
	for _, tier := range [][]Tag{prefixMatches, segPrefixMatches, containsMatches} {
		for _, t := range tier {
			if len(out) >= limit {
				return out
			}
			out = append(out, t)
		}
	}
	return out
}

func (idx *index) resolveSetLocked(set map[int64]struct{}) []Tag {
	if len(set) == 0 {
		return []Tag{}
	}
	out := make([]Tag, 0, len(set))
	for tagID := range set {
		if t, ok := idx.tagsByID[tagID]; ok {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, compareTagsByName)
	return out
}

// ============================================================================
// Small Collection Helpers
// ============================================================================

func hasSegmentPrefix(lowerName, lowerQuery string) bool {
	if !strings.Contains(lowerName, HierarchySeparator) {
		return false
	}
	for _, seg := range strings.Split(lowerName, HierarchySeparator)[1:] {
		if strings.HasPrefix(seg, lowerQuery) {
			return true
		}
	}
	return false
}

func buildIDSetMap(src map[int64][]int64) map[int64]map[int64]struct{} {
	out := make(map[int64]map[int64]struct{}, len(src))
	for ownerID, ids := range src {
		if len(ids) == 0 {
			continue
		}
		out[ownerID] = sliceToSet(ids)
	}
	return out
}

func setIDSet(dst map[int64]map[int64]struct{}, ownerID int64, ids []int64) {
	if len(ids) == 0 {
		delete(dst, ownerID)
		return
	}
	dst[ownerID] = sliceToSet(ids)
}

func sliceToSet(ids []int64) map[int64]struct{} {
	if len(ids) == 0 {
		return nil
	}
	set := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

func compareTagsByName(a, b Tag) int {
	return strings.Compare(a.Name, b.Name)
}
