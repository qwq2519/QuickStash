package tag

import (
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

func TestIndex_MatchSitesAndPages(t *testing.T) {
	idx := newIndex()
	idx.reset(indexSnapshot{
		tags: []Tag{
			{ID: 1, Name: "dev"},
			{ID: 2, Name: "go"},
			{ID: 3, Name: "ui"},
			{ID: 4, Name: "tool"},
			{ID: 5, Name: "nsfw"},
		},
		siteIDs: []int64{10, 20, 30, 40},
		siteTagIDs: map[int64][]int64{
			10: {1, 2},    // dev, go
			20: {1},       // dev
			30: {1, 2, 5}, // dev, go, nsfw
			// site 40 is untagged
		},
		pageSite: map[int64]int64{
			101: 10, // inherits dev, go; own none
			102: 10, // inherits dev, go; own nsfw (excluded by own NOT!)
			201: 20, // inherits dev; own go, ui
			202: 20, // inherits dev; own tool
			301: 30, // inherits dev, go, nsfw (excluded by site NOT!)
			401: 40, // untagged site; own dev, go
			402: 40, // untagged site; own none
		},
		pageTagIDs: map[int64][]int64{
			102: {5},
			201: {2, 3},
			202: {4},
			401: {1, 2},
		},
	})

	// 1. Empty filter -> AllMatched.
	if res := idx.matchSites(Filter{}); !res.AllMatched || len(res.IDs) != 0 {
		t.Fatalf("empty matchSites = %+v, want AllMatched=true", res)
	}
	if res := idx.matchPages(Filter{}); !res.AllMatched || len(res.IDs) != 0 {
		t.Fatalf("empty matchPages = %+v, want AllMatched=true", res)
	}

	// 2. Contradictory filters -> AllMatched=false and empty results.
	for _, f := range []Filter{
		{All: []int64{1}, Exclude: []int64{1}},
		{Any: []int64{5}, Exclude: []int64{5}},
	} {
		if res := idx.matchSites(f); res.AllMatched || len(res.IDs) != 0 {
			t.Fatalf("contradictory matchSites %+v = %+v, want empty", f, res)
		}
		if res := idx.matchPages(f); res.AllMatched || len(res.IDs) != 0 {
			t.Fatalf("contradictory matchPages %+v = %+v, want empty", f, res)
		}
	}

	// 3. AND [dev(1), go(2)] + NOT [nsfw(5)]:
	// - sites: only site 10 matches
	// - pages: 101 (inherited dev+go), 201 (dev inherited + go own), 401 (own dev+go)
	f := Filter{All: []int64{1, 2}, Exclude: []int64{5}}
	if gotSites := idx.matchSites(f); gotSites.AllMatched || !slices.Equal(gotSites.IDs, []int64{10}) {
		t.Fatalf("matchSites = %+v, want [10]", gotSites)
	}
	if gotPages := idx.matchPages(f); gotPages.AllMatched || !slices.Equal(gotPages.IDs, []int64{101, 201, 401}) {
		t.Fatalf("matchPages = %+v, want [101 201 401]", gotPages)
	}

	// 4. Exclude-only filter (NOT nsfw(5)) must include untagged site 40 and untagged page 402.
	excl := Filter{Exclude: []int64{5}}
	if gotSites := idx.matchSites(excl); !slices.Equal(gotSites.IDs, []int64{10, 20, 40}) {
		t.Fatalf("exclude-only matchSites = %+v, want [10 20 40]", gotSites)
	}
	if gotPages := idx.matchPages(excl); !slices.Equal(gotPages.IDs, []int64{101, 201, 202, 401, 402}) {
		t.Fatalf("exclude-only matchPages = %+v, want [101 201 202 401 402]", gotPages)
	}

	// 5. Cross-check MatchSites and MatchPages against ground-truth MatchesTags.
	filters := []Filter{
		{All: []int64{1}},
		{Any: []int64{3, 4}},
		{All: []int64{1}, Any: []int64{2, 4}, Exclude: []int64{5}},
		{All: []int64{1, 1, 0, -1}, Any: []int64{3, 5}, Exclude: []int64{5}},
	}
	for _, tf := range filters {
		gotSites := idx.matchSites(tf).IDs
		var wantSites []int64
		for siteID := range idx.sites {
			if MatchesTags(setToSlice(idx.siteTags[siteID]), nil, tf) {
				wantSites = append(wantSites, siteID)
			}
		}
		slices.Sort(wantSites)
		if !slices.Equal(gotSites, wantSites) {
			t.Fatalf("matchSites(%+v) = %v, want %v", tf, gotSites, wantSites)
		}

		gotPages := idx.matchPages(tf).IDs
		var wantPages []int64
		for pageID, siteID := range idx.pageSite {
			if MatchesTags(setToSlice(idx.pageTags[pageID]), setToSlice(idx.siteTags[siteID]), tf) {
				wantPages = append(wantPages, pageID)
			}
		}
		slices.Sort(wantPages)
		if !slices.Equal(gotPages, wantPages) {
			t.Fatalf("matchPages(%+v) = %v, want %v", tf, gotPages, wantPages)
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

func setToSlice(set map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	return out
}
