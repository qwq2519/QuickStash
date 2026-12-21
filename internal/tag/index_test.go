package tag

import (
	"maps"
	"slices"
	"testing"
)

func TestIndex_SuggestTieringAndLimit(t *testing.T) {
	idx := newIndex()
	idx.reset(indexSnapshot{
		tags: []Tag{
			{ID: 1, Name: "algo"},
			{ID: 2, Name: "dev::go"},
			{ID: 3, Name: "dev::golang"},
			{ID: 4, Name: "go"},
			{ID: 5, Name: "Goland"},
			{ID: 6, Name: "表情包::猫猫"},
			{ID: 7, Name: "猫猫"},
		},
	})

	// Tier 1 (full prefix): Goland, go (Name ASC: 'G' < 'g')
	// Tier 2 (:: segment prefix): dev::go, dev::golang
	// Tier 3 (substring): algo
	got := idx.suggest("go", 10)
	wantNames := []string{"Goland", "go", "dev::go", "dev::golang", "algo"}
	if !slices.Equal(tagNames(got), wantNames) {
		t.Fatalf("suggest(\"go\") = %v, want %v", tagNames(got), wantNames)
	}

	// Chinese query: full prefix before :: segment prefix.
	gotCN := idx.suggest("猫", 10)
	wantCN := []string{"猫猫", "表情包::猫猫"}
	if !slices.Equal(tagNames(gotCN), wantCN) {
		t.Fatalf("suggest(\"猫\") = %v, want %v", tagNames(gotCN), wantCN)
	}

	// Empty query returns first N tags in Name ASC order.
	gotEmpty := idx.suggest("  ", 3)
	wantEmpty := []string{"Goland", "algo", "dev::go"}
	if !slices.Equal(tagNames(gotEmpty), wantEmpty) {
		t.Fatalf("suggest(\"\", 3) = %v, want %v", tagNames(gotEmpty), wantEmpty)
	}

	// Limit caps result length.
	if limited := idx.suggest("go", 2); len(limited) != 2 {
		t.Fatalf("suggest(\"go\", 2) len = %d, want 2", len(limited))
	}
}

func TestIndex_MatchBookmarks(t *testing.T) {
	idx := newIndex()
	idx.reset(indexSnapshot{
		tags: []Tag{
			{ID: 1, Name: "dev"},
			{ID: 2, Name: "go"},
			{ID: 3, Name: "ui"},
			{ID: 4, Name: "tool"},
			{ID: 5, Name: "nsfw"},
		},
		bookmarkParent: map[int64]int64{
			// Site roots (parentID == 0)
			10: 0,
			20: 0,
			30: 0,
			40: 0,
			// Child pages
			101: 10, // inherits dev, go; own none
			102: 10, // inherits dev, go; own nsfw (excluded by own NOT!)
			201: 20, // inherits dev; own go, ui
			202: 20, // inherits dev; own tool
			301: 30, // inherits dev, go, nsfw (excluded by parent NOT!)
			401: 40, // untagged parent; own dev, go
			402: 40, // untagged parent; own none
		},
		bookmarkTagIDs: map[int64][]int64{
			10:  {1, 2},    // dev, go
			20:  {1},       // dev
			30:  {1, 2, 5}, // dev, go, nsfw
			102: {5},
			201: {2, 3},
			202: {4},
			401: {1, 2},
		},
	})

	// 1. Empty filter -> AllMatched.
	if res := idx.matchBookmarks(Filter{}); !res.AllMatched || len(res.IDs) != 0 {
		t.Fatalf("empty matchBookmarks = %+v, want AllMatched=true", res)
	}

	// 2. Contradictory filters -> AllMatched=false and empty results.
	for _, f := range []Filter{
		{All: []int64{1}, Exclude: []int64{1}},
		{Any: []int64{5}, Exclude: []int64{5}},
	} {
		if res := idx.matchBookmarks(f); res.AllMatched || len(res.IDs) != 0 {
			t.Fatalf("contradictory matchBookmarks %+v = %+v, want empty", f, res)
		}
	}

	// 3. AND [dev(1), go(2)] + NOT [nsfw(5)] evaluates sites and pages as peers:
	// - site root 10
	// - child pages: 101 (inherited dev+go), 201 (dev inherited + go own), 401 (own dev+go)
	f := Filter{All: []int64{1, 2}, Exclude: []int64{5}}
	if got := idx.matchBookmarks(f); got.AllMatched || !slices.Equal(got.IDs, []int64{10, 101, 201, 401}) {
		t.Fatalf("matchBookmarks = %+v, want [10 101 201 401]", got)
	}

	// 4. Exclude-only filter (NOT nsfw(5)) includes untagged site 40 and untagged page 402.
	excl := Filter{Exclude: []int64{5}}
	wantExcl := []int64{10, 20, 40, 101, 201, 202, 401, 402}
	if got := idx.matchBookmarks(excl); !slices.Equal(got.IDs, wantExcl) {
		t.Fatalf("exclude-only matchBookmarks = %+v, want %v", got, wantExcl)
	}

	// 5. Cross-check matchBookmarks against ground-truth MatchesTags.
	filters := []Filter{
		{All: []int64{1}},
		{Any: []int64{3, 4}},
		{All: []int64{1}, Any: []int64{2, 4}, Exclude: []int64{5}},
		{All: []int64{1, 1, 0, -1}, Any: []int64{3, 5}, Exclude: []int64{5}},
	}
	for _, tf := range filters {
		got := idx.matchBookmarks(tf).IDs
		var want []int64
		for id, parentID := range idx.bookmarkParent {
			var inherited []int64
			if parentID > 0 {
				inherited = slices.Collect(maps.Keys(idx.bookmarkTags[parentID]))
			}
			if MatchesTags(slices.Collect(maps.Keys(idx.bookmarkTags[id])), inherited, tf) {
				want = append(want, id)
			}
		}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("matchBookmarks(%+v) = %v, want %v", tf, got, want)
		}
	}
}

func tagNames(tags []Tag) []string {
	names := make([]string, len(tags))
	for i, t := range tags {
		names[i] = t.Name
	}
	return names
}
