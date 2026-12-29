package tag

import "slices"

// Filter defines multi-tag AND / OR / NOT filtering criteria by tag ID.
type Filter struct {
	All     []int64 `json:"all"`
	Any     []int64 `json:"any"`
	Exclude []int64 `json:"exclude"`
}

// NormalizedFilter holds deduplicated positive tag IDs along with fast-path flags
// so domain SQL builders can short-circuit empty or contradictory filters cleanly.
type NormalizedFilter struct {
	All        []int64
	Any        []int64
	Exclude    []int64
	Empty      bool
	Impossible bool
}

// NormalizeFilter deduplicates positive IDs and detects contradictory filters upfront
// (for example requiring a tag in All while also excluding it in Exclude).
func NormalizeFilter(f Filter) NormalizedFilter {
	all := dedupePositiveIDs(f.All)
	anyOrig := dedupePositiveIDs(f.Any)
	exclude := dedupePositiveIDs(f.Exclude)

	if len(all) == 0 && len(anyOrig) == 0 && len(exclude) == 0 {
		return NormalizedFilter{Empty: true}
	}

	excludeSet := make(map[int64]struct{}, len(exclude))
	for _, id := range exclude {
		excludeSet[id] = struct{}{}
	}
	for _, id := range all {
		if _, excluded := excludeSet[id]; excluded {
			return NormalizedFilter{Impossible: true}
		}
	}

	var anyClean []int64
	if len(anyOrig) > 0 {
		anyClean = make([]int64, 0, len(anyOrig))
		for _, id := range anyOrig {
			if _, excluded := excludeSet[id]; !excluded {
				anyClean = append(anyClean, id)
			}
		}
		if len(anyClean) == 0 {
			return NormalizedFilter{Impossible: true}
		}
	}

	return NormalizedFilter{
		All:     all,
		Any:     anyClean,
		Exclude: exclude,
	}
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
