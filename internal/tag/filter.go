package tag

import "slices"

// MatchResult holds the in-memory result of filtering a single entity domain (sites or pages).
// When AllMatched is true, no tag filter was active and IDs is empty.
type MatchResult struct {
	AllMatched bool    `json:"allMatched"`
	IDs        []int64 `json:"ids"`
}

// MatchesTags evaluates whether an item's effective tag set (own union inherited)
// satisfies filter. Exposed as the single source of truth for AND / OR / NOT semantics.
func MatchesTags(ownTagIDs, inheritedTagIDs []int64, filter Filter) bool {
	nf := normalizeFilter(filter)
	if nf.empty {
		return true
	}
	if nf.impossible {
		return false
	}
	return matchesTagSets(sliceToSet(ownTagIDs), sliceToSet(inheritedTagIDs), nf)
}

// matchSites evaluates filter against all sites in memory (sites have no inherited tags).
func (idx *index) matchSites(filter Filter) MatchResult {
	nf := normalizeFilter(filter)
	if nf.empty {
		return MatchResult{AllMatched: true, IDs: []int64{}}
	}
	if nf.impossible {
		return MatchResult{AllMatched: false, IDs: []int64{}}
	}

	idx.mu.RLock()
	matched := []int64{}
	for siteID := range idx.sites {
		if matchesTagSets(idx.siteTags[siteID], nil, nf) {
			matched = append(matched, siteID)
		}
	}
	idx.mu.RUnlock()

	slices.Sort(matched)
	return MatchResult{AllMatched: false, IDs: matched}
}

// matchPages evaluates filter against all pages in memory as peers of sites,
// merging each page's own tags with its parent site's inherited tags.
func (idx *index) matchPages(filter Filter) MatchResult {
	nf := normalizeFilter(filter)
	if nf.empty {
		return MatchResult{AllMatched: true, IDs: []int64{}}
	}
	if nf.impossible {
		return MatchResult{AllMatched: false, IDs: []int64{}}
	}

	idx.mu.RLock()
	matched := []int64{}
	for pageID, siteID := range idx.pageSite {
		if matchesTagSets(idx.pageTags[pageID], idx.siteTags[siteID], nf) {
			matched = append(matched, pageID)
		}
	}
	idx.mu.RUnlock()

	slices.Sort(matched)
	return MatchResult{AllMatched: false, IDs: matched}
}

// normalizedFilter holds deduplicated, positive tag IDs and short-circuit flags.
type normalizedFilter struct {
	all        []int64
	any        []int64
	exclude    []int64
	empty      bool
	impossible bool
}

// normalizeFilter cleans duplicate/invalid IDs and detects contradictory filters
// upfront (e.g. requiring a tag in All while also excluding it in Exclude).
func normalizeFilter(f Filter) normalizedFilter {
	all := dedupePositiveIDs(f.All)
	anyOrig := dedupePositiveIDs(f.Any)
	exclude := dedupePositiveIDs(f.Exclude)

	if len(all) == 0 && len(anyOrig) == 0 && len(exclude) == 0 {
		return normalizedFilter{empty: true}
	}

	excludeSet := sliceToSet(exclude)
	for _, id := range all {
		if _, excluded := excludeSet[id]; excluded {
			return normalizedFilter{impossible: true}
		}
	}

	// Any tag present in Exclude can never satisfy Any; if that leaves Any empty, no item can match.
	var anyClean []int64
	if len(anyOrig) > 0 {
		anyClean = make([]int64, 0, len(anyOrig))
		for _, id := range anyOrig {
			if _, excluded := excludeSet[id]; !excluded {
				anyClean = append(anyClean, id)
			}
		}
		if len(anyClean) == 0 {
			return normalizedFilter{impossible: true}
		}
	}

	return normalizedFilter{
		all:     all,
		any:     anyClean,
		exclude: exclude,
	}
}

// matchesTagSets applies the three-step check against (own union inherited):
//  1. Must contain NONE of Exclude
//  2. Must contain ALL of All
//  3. If Any is non-empty, must contain AT LEAST ONE of Any
func matchesTagSets(own, inherited map[int64]struct{}, nf normalizedFilter) bool {
	if setHasAny(own, inherited, nf.exclude) {
		return false
	}
	for _, id := range nf.all {
		if !inEitherSet(own, inherited, id) {
			return false
		}
	}
	if len(nf.any) > 0 && !setHasAny(own, inherited, nf.any) {
		return false
	}
	return true
}

func setHasAny(a, b map[int64]struct{}, ids []int64) bool {
	for _, id := range ids {
		if inEitherSet(a, b, id) {
			return true
		}
	}
	return false
}

func inEitherSet(a, b map[int64]struct{}, id int64) bool {
	if _, ok := a[id]; ok {
		return true
	}
	_, ok := b[id]
	return ok
}

func dedupePositiveIDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Compact(out)
}
