package tag

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// HierarchySeparator delimits logical levels in flat tag names (e.g. "dev::go").
	// The backend stores names flat and leaves tree grouping to the frontend.
	HierarchySeparator = "::"

	// MaxNameRunes bounds tag length to guard against accidental multi-KB pastes.
	MaxNameRunes = 100
)

// NormalizeName trims surrounding whitespace and validates a single tag name.
//
// Rules:
//   - Case-sensitive: casing is preserved as-is ("goland" and "Goland" are distinct).
//   - Allowed characters per segment: Unicode letters (including Chinese and ASCII),
//     ASCII digits 0-9, and underscore '_'.
//   - Multi-level tags use "::" between non-empty segments; single ':', empty segments
//     (e.g. "::a", "a::", "a::::b"), '#', and inner whitespace are rejected.
func NormalizeName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("%w: name cannot be empty", ErrInvalidName)
	}
	if utf8.RuneCountInString(name) > MaxNameRunes {
		return "", fmt.Errorf("%w: name exceeds %d characters", ErrInvalidName, MaxNameRunes)
	}

	segments := strings.Split(name, HierarchySeparator)
	for _, seg := range segments {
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

// NormalizeNames validates and normalizes a batch of tag names, removing exact
// case-sensitive duplicates while preserving first-seen order.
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

func isAllowedTagRune(r rune) bool {
	return unicode.IsLetter(r) || (r >= '0' && r <= '9') || r == '_'
}
