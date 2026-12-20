package tag

import "errors"

var (
	// ErrNotFound indicates the requested tag ID does not exist.
	ErrNotFound = errors.New("tag not found")

	// ErrInvalidName indicates a tag name violates character, length, or hierarchy rules.
	ErrInvalidName = errors.New("invalid tag name")

	// ErrAlreadyExists indicates a tag with the exact same name already exists.
	ErrAlreadyExists = errors.New("tag already exists")

	// ErrSameTag indicates a merge operation received the same ID for source and target.
	ErrSameTag = errors.New("source and target tags must be different")

	// ErrInvalidEntityType indicates an unsupported entity type was supplied.
	ErrInvalidEntityType = errors.New("invalid tag entity type")

	// ErrInvalidEntityID indicates an entity ID is zero or negative.
	ErrInvalidEntityID = errors.New("entity id must be positive")

	// ErrEntityNotFound indicates the target site or page does not exist.
	ErrEntityNotFound = errors.New("tag target entity not found")
)

// EntityType identifies which domain table owns a tag association.
// MVP 1 supports sites and pages; MVP 2 will add folders and media files.
type EntityType string

const (
	EntitySite EntityType = "site"
	EntityPage EntityType = "page"
)

// Valid reports whether e is a supported MVP 1 entity type.
func (e EntityType) Valid() bool {
	return e == EntitySite || e == EntityPage
}

// Tag represents a single entry in the global tags dictionary.
type Tag struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
}

// TagRefInfo pairs a tag with its direct reference counts across entity domains.
// RefCount is computed dynamically (SiteCount + PageCount) and never persisted.
type TagRefInfo struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	SiteCount int    `json:"siteCount"`
	PageCount int    `json:"pageCount"`
	RefCount  int    `json:"refCount"`
}

// EntityTags separates tags directly attached to an entity from tags inherited
// from its parent container (e.g. a page's parent site). Both lists are returned
// without cross-deduplication so the UI retains full ownership context.
type EntityTags struct {
	Own       []Tag `json:"own"`
	Inherited []Tag `json:"inherited"`
}

// Filter defines multi-tag AND / OR / NOT filtering criteria using tag IDs.
type Filter struct {
	All     []int64 `json:"all"`
	Any     []int64 `json:"any"`
	Exclude []int64 `json:"exclude"`
}

// IsEmpty reports whether no tag filter constraints are specified.
func (f Filter) IsEmpty() bool {
	return len(f.All) == 0 && len(f.Any) == 0 && len(f.Exclude) == 0
}
