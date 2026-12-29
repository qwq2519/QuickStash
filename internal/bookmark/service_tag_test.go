package bookmark

import (
	"context"
	"errors"
	"slices"
	"testing"

	"quickstash/internal/tag"
)

func TestService_TagCRUDMergeAndPrune(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t, ServiceOptions{})

	// CreateTag lowercases names and rejects case-insensitive duplicates.
	tGo, err := svc.CreateTag(ctx, "  Dev::Go  ")
	if err != nil || tGo.Name != "dev::go" {
		t.Fatalf("CreateTag = (%+v, %v)", tGo, err)
	}
	if _, err := svc.CreateTag(ctx, "DEV::GO"); !errors.Is(err, tag.ErrAlreadyExists) {
		t.Fatalf("CreateTag duplicate err = %v, want ErrAlreadyExists", err)
	}
	if _, err := svc.CreateTag(ctx, "#bad"); !errors.Is(err, tag.ErrInvalidName) {
		t.Fatalf("CreateTag invalid err = %v, want ErrInvalidName", err)
	}

	tUnused, err := svc.CreateTag(ctx, "unused")
	if err != nil {
		t.Fatalf("CreateTag unused: %v", err)
	}
	tOld, err := svc.CreateTag(ctx, "golang")
	if err != nil {
		t.Fatalf("CreateTag golang: %v", err)
	}

	// Bind tags via bookmarks.
	b1, err := svc.Create(ctx, CreateInput{URL: "https://a.dev/1", Tags: []string{"dev::go", "golang"}})
	if err != nil {
		t.Fatalf("Create b1: %v", err)
	}
	b2, err := svc.Create(ctx, CreateInput{URL: "https://a.dev/2", Tags: []string{"golang"}})
	if err != nil {
		t.Fatalf("Create b2: %v", err)
	}

	// ListTags returns Name-ASC order with accurate direct reference counts.
	list, err := svc.ListTags(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("ListTags = (%+v, %v), want 3", list, err)
	}
	if list[0].Name != "dev::go" || list[0].RefCount != 1 ||
		list[1].Name != "golang" || list[1].RefCount != 2 ||
		list[2].Name != "unused" || list[2].RefCount != 0 {
		t.Fatalf("unexpected ListTags counts: %+v", list)
	}

	// SuggestTags ranks prefix > segment prefix > substring.
	suggested, err := svc.SuggestTags(ctx, "GO", 10)
	if err != nil || !slices.Equal(tagNames(suggested), []string{"golang", "dev::go"}) {
		t.Fatalf("SuggestTags(GO) = (%v, %v)", tagNames(suggested), err)
	}

	// RenameTag normalizes to lowercase, no-ops on identical name, rejects collision.
	renamed, err := svc.RenameTag(ctx, tUnused.ID, "Temp_Tag")
	if err != nil || renamed.Name != "temp_tag" {
		t.Fatalf("RenameTag = (%+v, %v)", renamed, err)
	}
	if _, err := svc.RenameTag(ctx, tUnused.ID, "DEV::GO"); !errors.Is(err, tag.ErrAlreadyExists) {
		t.Fatalf("RenameTag collision err = %v, want ErrAlreadyExists", err)
	}

	// MergeTags migrates b2 to dev::go and deduplicates b1 (which had both).
	if _, err := svc.MergeTags(ctx, tOld.ID, tOld.ID); !errors.Is(err, tag.ErrSameTag) {
		t.Fatalf("MergeTags same err = %v, want ErrSameTag", err)
	}
	merged, err := svc.MergeTags(ctx, tOld.ID, tGo.ID)
	if err != nil || merged.ID != tGo.ID {
		t.Fatalf("MergeTags = (%+v, %v)", merged, err)
	}

	got1, _ := svc.Get(ctx, b1.ID)
	got2, _ := svc.Get(ctx, b2.ID)
	if !slices.Equal(tagNames(got1.Tags), []string{"dev::go"}) || !slices.Equal(tagNames(got2.Tags), []string{"dev::go"}) {
		t.Fatalf("post-merge tags b1=%v b2=%v", tagNames(got1.Tags), tagNames(got2.Tags))
	}

	// PruneUnusedTags deletes only 0-ref tags (temp_tag).
	pruned, err := svc.PruneUnusedTags(ctx)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneUnusedTags = (%d, %v), want 1", pruned, err)
	}

	// DeleteTag deletes tag and clears bookmark associations.
	if err := svc.DeleteTag(ctx, tGo.ID); err != nil {
		t.Fatalf("DeleteTag: %v", err)
	}
	got1After, _ := svc.Get(ctx, b1.ID)
	if len(got1After.Tags) != 0 {
		t.Fatalf("expected b1 tags cleared after DeleteTag, got %+v", got1After.Tags)
	}
	remaining, err := svc.ListTags(ctx)
	if err != nil || remaining == nil || len(remaining) != 0 {
		t.Fatalf("ListTags after delete = (%#v, %v), want non-nil empty", remaining, err)
	}
}
