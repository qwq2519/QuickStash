package tag

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
)

// index maintains a lightweight, thread-safe in-memory mirror of the tag dictionary,
// bookmark parent links, and direct tag bindings so all tag reads and searches run with zero SQL.
// Every write method must be called only after the corresponding SQLite transaction commits.
type index struct {
	mu sync.RWMutex

	// Tag dictionary: O(1) lookup by ID + Name-ASC slice for ListTags and SuggestTags.
	tagsByID   map[int64]Tag
	sortedTags []Tag

	// Entity universe: maps every bookmark ID to its parent ID (0 for site roots)
	// so untagged bookmarks participate accurately in GetEntityTags and NOT-only filters.
	bookmarkParent map[int64]int64

	// Direct tag bindings: bookmarkID -> set of tagIDs (only bookmarks with >= 1 tag are stored).
	bookmarkTags map[int64]map[int64]struct{}
}

// --- Initialization & Full Reload ---

func newIndex() *index {
	return &index{
		tagsByID:       make(map[int64]Tag),
		sortedTags:     []Tag{},
		bookmarkParent: make(map[int64]int64),
		bookmarkTags:   make(map[int64]map[int64]struct{}),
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

	bookmarkParent := make(map[int64]int64, len(snap.bookmarkParent))
	maps.Copy(bookmarkParent, snap.bookmarkParent)

	bookmarkTags := buildIDSetMap(snap.bookmarkTagIDs)

	idx.mu.Lock()
	idx.tagsByID = tagsByID
	idx.sortedTags = sorted
	idx.bookmarkParent = bookmarkParent
	idx.bookmarkTags = bookmarkTags
	idx.mu.Unlock()
}

// --- Post-Commit Mutations ---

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

func (idx *index) registerBookmark(id, parentID int64) {
	if id <= 0 || parentID < 0 {
		return
	}
	idx.mu.Lock()
	idx.bookmarkParent[id] = parentID
	if parentID > 0 {
		if _, ok := idx.bookmarkParent[parentID]; !ok {
			idx.bookmarkParent[parentID] = 0
		}
	}
	idx.mu.Unlock()
}

// unregisterBookmark removes a deleted bookmark, its direct tags, and any cached children.
func (idx *index) unregisterBookmark(id int64) {
	idx.mu.Lock()
	delete(idx.bookmarkParent, id)
	delete(idx.bookmarkTags, id)
	for childID, parentID := range idx.bookmarkParent {
		if parentID == id {
			delete(idx.bookmarkParent, childID)
			delete(idx.bookmarkTags, childID)
		}
	}
	idx.mu.Unlock()
}

// applyEntityTags atomically upserts newly created tags and replaces an entity's
// direct bindings under a single write lock so readers never see partial state.
func (idx *index) applyEntityTags(entityType EntityType, entityID, parentID int64, tags []Tag) {
	ids := make([]int64, len(tags))
	for i, t := range tags {
		ids[i] = t.ID
	}

	idx.mu.Lock()
	dictChanged := false
	for _, t := range tags {
		if existing, ok := idx.tagsByID[t.ID]; !ok || existing != t {
			idx.tagsByID[t.ID] = t
			dictChanged = true
		}
	}
	if dictChanged {
		idx.rebuildSortedLocked()
	}
	if entityType == EntityBookmark {
		idx.bookmarkParent[entityID] = parentID
		if parentID > 0 {
			if _, ok := idx.bookmarkParent[parentID]; !ok {
				idx.bookmarkParent[parentID] = 0
			}
		}
		setIDSet(idx.bookmarkTags, entityID, ids)
	}
	idx.mu.Unlock()
}

func (idx *index) clearEntityTags(entityType EntityType, entityID int64) {
	idx.mu.Lock()
	if entityType == EntityBookmark {
		delete(idx.bookmarkTags, entityID)
	}
	idx.mu.Unlock()
}

func (idx *index) rebuildSortedLocked() {
	idx.sortedTags = slices.SortedFunc(maps.Values(idx.tagsByID), compareTagsByName)
}

// --- Read-Only Queries (Zero SQL) ---

// listTagRefInfos returns all tags in Name-ASC order with dynamically computed
// direct reference counts purely from memory.
func (idx *index) listTagRefInfos() []TagRefInfo {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	bookmarkCounts := make(map[int64]int, len(idx.tagsByID))
	for _, set := range idx.bookmarkTags {
		for tagID := range set {
			bookmarkCounts[tagID]++
		}
	}

	out := make([]TagRefInfo, len(idx.sortedTags))
	for i, t := range idx.sortedTags {
		bc := bookmarkCounts[t.ID]
		out[i] = TagRefInfo{
			ID:            t.ID,
			Name:          t.Name,
			CreatedAt:     t.CreatedAt,
			BookmarkCount: bc,
			RefCount:      bc,
		}
	}
	return out
}

// getEntityTags returns an entity's own tags and inherited parent tags separately
// without cross-deduplication. Caller validates entityType and entityID.
func (idx *index) getEntityTags(entityType EntityType, entityID int64) (EntityTags, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	parentID, ok := idx.bookmarkParent[entityID]
	if !ok {
		return EntityTags{}, fmt.Errorf("%w: %s id=%d", ErrEntityNotFound, entityType, entityID)
	}
	return idx.resolveBookmarkTagsLocked(entityID, parentID), nil
}

func (idx *index) bookmarkTagsBatch(ids []int64) map[int64]EntityTags {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	out := make(map[int64]EntityTags, len(ids))
	for _, id := range ids {
		parentID := idx.bookmarkParent[id]
		out[id] = idx.resolveBookmarkTagsLocked(id, parentID)
	}
	return out
}

func (idx *index) resolveBookmarkTagsLocked(id, parentID int64) EntityTags {
	inherited := []Tag{}
	if parentID > 0 {
		inherited = idx.resolveSetLocked(idx.bookmarkTags[parentID])
	}
	return EntityTags{
		Own:       idx.resolveSetLocked(idx.bookmarkTags[id]),
		Inherited: inherited,
	}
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

// --- Small Collection Helpers ---

func hasSegmentPrefix(lowerName, lowerQuery string) bool {
	_, rest, ok := strings.Cut(lowerName, HierarchySeparator)
	if !ok {
		return false
	}
	for seg := range strings.SplitSeq(rest, HierarchySeparator) {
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
