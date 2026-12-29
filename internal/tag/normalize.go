package tag

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// HierarchySeparator delimits logical levels in flat tag names (e.g. "dev::go").
	// Backends store names flat and leave tree grouping to the frontend.
	HierarchySeparator = "::"

	// MaxNameRunes bounds tag length to guard against accidental multi-KB pastes.
	MaxNameRunes = 100
)

var (
	// ErrInvalidName indicates a tag name is empty, too long, or uses disallowed characters.
	ErrInvalidName = errors.New("invalid tag name")

	// ErrNotFound indicates a referenced tag ID does not exist.
	ErrNotFound = errors.New("tag not found")

	// ErrAlreadyExists indicates a tag with the same normalized name already exists.
	ErrAlreadyExists = errors.New("tag already exists")

	// ErrSameTag indicates a merge operation targeted the same source and destination tag.
	ErrSameTag = errors.New("source and target tag cannot be the same")

	// ErrInvalidID indicates a tag ID is zero or negative.
	ErrInvalidID = errors.New("tag id must be positive")
)

// Tag represents a tag dictionary entry shared in shape across isolated domain tag tables.
type Tag struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// RefInfo pairs a tag dictionary entry with its direct reference count in its domain.
type RefInfo struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	RefCount int    `json:"refCount"`
}

// NormalizeName trims whitespace, lowercases the tag name, and validates allowed characters.
//
// Rules:
//   - Case-insensitive: input is automatically converted to lowercase before persistence.
//   - Allowed characters per segment: Unicode letters (including Chinese and ASCII),
//     ASCII digits 0-9, and underscore '_'.
//   - Multi-level tags use "::" between non-empty segments; single ':', empty segments
//     (e.g. "::a", "a::", "a::::b"), '#', and inner whitespace are rejected.
func NormalizeName(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", fmt.Errorf("%w: name cannot be empty", ErrInvalidName)
	}
	if utf8.RuneCountInString(name) > MaxNameRunes {
		return "", fmt.Errorf("%w: name exceeds %d characters", ErrInvalidName, MaxNameRunes)
	}

	for seg := range strings.SplitSeq(name, HierarchySeparator) {
		if seg == "" {
			return "", fmt.Errorf("%w: %q contains empty hierarchy segment", ErrInvalidName, name)
		}
		for _, r := range seg {
			if !isAllowedTagRune(r) {
				return "", fmt.Errorf("%w: %q contains disallowed character %q", ErrInvalidName, name, r)
			}
		}
	}
	return name, nil
}

// NormalizeNames validates and lowercases a batch of tag names, deduplicating while
// preserving first-seen order. Always returns a non-nil slice.
func NormalizeNames(rawNames []string) ([]string, error) {
	if len(rawNames) == 0 {
		return []string{}, nil
	}

	seen := make(map[string]struct{}, len(rawNames))
	out := make([]string, 0, len(rawNames))
	for _, raw := range rawNames {
		name, err := NormalizeName(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out, nil
}

// RankSuggest filters and ranks name-sorted tags by query in three priority tiers:
//  1. Full-name prefix match
//  2. Hierarchy segment prefix match (after "::")
//  3. Substring match
//
// Always returns a non-nil slice capped at limit (default 20 when limit <= 0).
func RankSuggest(sortedTags []Tag, query string, limit int) []Tag {
	if limit <= 0 {
		limit = 20
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		n := min(limit, len(sortedTags))
		out := make([]Tag, n)
		copy(out, sortedTags[:n])
		return out
	}

	var prefixMatches, segPrefixMatches, containsMatches []Tag
	for _, t := range sortedTags {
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

// EqualNameSets reports whether two normalized tag name slices represent the same set.
func EqualNameSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	sa := slices.Clone(a)
	sb := slices.Clone(b)
	slices.Sort(sa)
	slices.Sort(sb)
	return slices.Equal(sa, sb)
}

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

func isAllowedTagRune(r rune) bool {
	return unicode.IsLetter(r) || (r >= '0' && r <= '9') || r == '_'
}
