package tag

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeName_ValidAndLowercased(t *testing.T) {
	maxValid := strings.Repeat("a", MaxNameRunes)
	cases := []struct {
		in   string
		want string
	}{
		{in: "go", want: "go"},
		{in: "Goland", want: "goland"},
		{in: "Go_1_27", want: "go_1_27"},
		{in: "表情包", want: "表情包"},
		{in: "猫猫_2026", want: "猫猫_2026"},
		{in: "DEV::Go::Web", want: "dev::go::web"},
		{in: "表情包::猫猫::摊手", want: "表情包::猫猫::摊手"},
		{in: "  dev::Go_后端  ", want: "dev::go_后端"},
		{in: maxValid, want: maxValid},
	}

	for _, tc := range cases {
		got, err := NormalizeName(tc.in)
		if err != nil {
			t.Errorf("NormalizeName(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeName_Invalid(t *testing.T) {
	tooLong := strings.Repeat("中", MaxNameRunes+1)
	cases := []string{
		"", "   ", "#go", "dev::#go", "a:b", "a:::b", "::go", "go::",
		"a::::b", "a b", "a\tb", "a\nb", "a-b", "a/b", "a.b", "a,b", tooLong,
	}

	for _, in := range cases {
		got, err := NormalizeName(in)
		if !errors.Is(err, ErrInvalidName) {
			t.Errorf("NormalizeName(%q) = (%q, %v), want ErrInvalidName", in, got, err)
		}
	}
}

func TestNormalizeNames_DedupCaseInsensitive(t *testing.T) {
	empty, err := NormalizeNames(nil)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("NormalizeNames(nil) = (%#v, %v), want non-nil empty slice", empty, err)
	}

	got, err := NormalizeNames([]string{" Goland ", "goland", "DEV::Go", "dev::go", "表情包::猫猫"})
	if err != nil {
		t.Fatalf("NormalizeNames unexpected error: %v", err)
	}
	want := []string{"goland", "dev::go", "表情包::猫猫"}
	if !slices.Equal(got, want) {
		t.Fatalf("NormalizeNames = %v, want %v", got, want)
	}

	if _, err := NormalizeNames([]string{"valid", "#invalid"}); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("NormalizeNames with invalid element err = %v, want ErrInvalidName", err)
	}
}

func TestNormalizeFilter(t *testing.T) {
	if nf := NormalizeFilter(Filter{}); !nf.Empty || nf.Impossible {
		t.Fatalf("empty filter = %+v", nf)
	}
	if nf := NormalizeFilter(Filter{All: []int64{0, -1}}); !nf.Empty {
		t.Fatalf("non-positive filter = %+v, want empty", nf)
	}
	if nf := NormalizeFilter(Filter{All: []int64{1, 2}, Exclude: []int64{2}}); !nf.Impossible {
		t.Fatalf("conflicting All/Exclude = %+v, want impossible", nf)
	}
	if nf := NormalizeFilter(Filter{Any: []int64{3}, Exclude: []int64{3}}); !nf.Impossible {
		t.Fatalf("conflicting Any/Exclude = %+v, want impossible", nf)
	}

	nf := NormalizeFilter(Filter{
		All:     []int64{2, 1, 2},
		Any:     []int64{3, 4, 3},
		Exclude: []int64{4, 5},
	})
	if nf.Empty || nf.Impossible ||
		!slices.Equal(nf.All, []int64{1, 2}) ||
		!slices.Equal(nf.Any, []int64{3}) ||
		!slices.Equal(nf.Exclude, []int64{4, 5}) {
		t.Fatalf("unexpected normalized filter: %+v", nf)
	}
}

func TestRankSuggestAndEqualNameSets(t *testing.T) {
	sorted := []Tag{
		{ID: 1, Name: "backend::golang"},
		{ID: 2, Name: "dev::go"},
		{ID: 3, Name: "go"},
		{ID: 4, Name: "my_go_tool"},
	}

	got := RankSuggest(sorted, "GO", 10)
	wantNames := []string{"go", "backend::golang", "dev::go", "my_go_tool"}
	gotNames := make([]string, len(got))
	for i, item := range got {
		gotNames[i] = item.Name
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("RankSuggest(GO) = %v, want %v", gotNames, wantNames)
	}

	if !EqualNameSets([]string{"b", "a"}, []string{"a", "b"}) {
		t.Fatal("EqualNameSets expected true for same elements in different order")
	}
	if EqualNameSets([]string{"a"}, []string{"a", "b"}) {
		t.Fatal("EqualNameSets expected false for different lengths")
	}
}
