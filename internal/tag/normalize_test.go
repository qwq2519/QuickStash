package tag

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeName_Valid(t *testing.T) {
	maxValid := strings.Repeat("a", MaxNameRunes)
	cases := []struct {
		in   string
		want string
	}{
		{in: "go", want: "go"},
		{in: "Goland", want: "Goland"},
		{in: "goland", want: "goland"},
		{in: "Go_1_27", want: "Go_1_27"},
		{in: "表情包", want: "表情包"},
		{in: "猫猫_2026", want: "猫猫_2026"},
		{in: "dev::go::web", want: "dev::go::web"},
		{in: "表情包::猫猫::摊手", want: "表情包::猫猫::摊手"},
		{in: "  dev::Go_后端  ", want: "dev::Go_后端"},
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
		"",
		"   ",
		"#go",
		"dev::#go",
		"a:b",
		"a:::b",
		"::go",
		"go::",
		"a::::b",
		"a b",
		"a\tb",
		"a\nb",
		"a-b",
		"a/b",
		"a.b",
		"a,b",
		tooLong,
	}

	for _, in := range cases {
		got, err := NormalizeName(in)
		if !errors.Is(err, ErrInvalidName) {
			t.Errorf("NormalizeName(%q) = (%q, %v), want ErrInvalidName", in, got, err)
		}
	}
}

func TestNormalizeNames(t *testing.T) {
	empty, err := NormalizeNames(nil)
	if err != nil {
		t.Fatalf("NormalizeNames(nil) error: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("NormalizeNames(nil) = %#v, want empty non-nil slice", empty)
	}

	got, err := NormalizeNames([]string{" goland ", "Goland", "goland", "dev::go", "表情包::猫猫"})
	if err != nil {
		t.Fatalf("NormalizeNames unexpected error: %v", err)
	}
	want := []string{"goland", "Goland", "dev::go", "表情包::猫猫"}
	if !slices.Equal(got, want) {
		t.Fatalf("NormalizeNames = %v, want %v", got, want)
	}

	if _, err := NormalizeNames([]string{"valid", "#invalid"}); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("NormalizeNames with invalid element err = %v, want ErrInvalidName", err)
	}
}
