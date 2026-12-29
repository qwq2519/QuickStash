package api

import (
	"context"
	"errors"
	"testing"

	"quickstash/internal/bookmark"
	"quickstash/internal/db"
)

func TestBookmarkTagService_NilSafety(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		svc  *BookmarkTagService
	}{
		{name: "nil underlying service", svc: NewBookmarkTagService(nil)},
		{name: "nil receiver", svc: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := []struct {
				method string
				err    error
			}{
				{"List", func() error { _, err := tc.svc.List(ctx); return err }()},
				{"Suggest", func() error { _, err := tc.svc.Suggest(ctx, "go", 5); return err }()},
				{"Create", func() error { _, err := tc.svc.Create(ctx, "go"); return err }()},
				{"Rename", func() error { _, err := tc.svc.Rename(ctx, 1, "go"); return err }()},
				{"Merge", func() error { _, err := tc.svc.Merge(ctx, 1, 2); return err }()},
				{"Delete", tc.svc.Delete(ctx, 1)},
				{"PruneUnused", func() error { _, err := tc.svc.PruneUnused(ctx); return err }()},
			}
			for _, call := range calls {
				if !errors.Is(call.err, errBookmarkTagServiceUnavailable) {
					t.Fatalf("%s err = %v, want %v", call.method, call.err, errBookmarkTagServiceUnavailable)
				}
			}
		})
	}
}

func TestBookmarkTagService_EmptySlicesAndEndToEnd(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer database.Close()

	bmSvc, err := bookmark.NewService(database, bookmark.ServiceOptions{})
	if err != nil {
		t.Fatalf("bookmark.NewService: %v", err)
	}
	tagAPI := NewBookmarkTagService(bmSvc)
	bmAPI := NewBookmarkService(bmSvc)

	emptyList, err := tagAPI.List(ctx)
	if err != nil {
		t.Fatalf("List empty: %v", err)
	}
	assertJSON(t, "List", emptyList, "[]")

	emptySuggest, err := tagAPI.Suggest(ctx, "", 10)
	if err != nil {
		t.Fatalf("Suggest empty: %v", err)
	}
	assertJSON(t, "Suggest", emptySuggest, "[]")

	created, err := tagAPI.Create(ctx, "Dev::Go")
	if err != nil || created.Name != "dev::go" {
		t.Fatalf("Create = (%+v, %v), want dev::go", created, err)
	}

	if _, err := bmAPI.Create(ctx, bookmark.CreateInput{
		URL:   "https://go.dev/doc",
		Title: "Go Docs",
		Tags:  []string{"dev::go", "Tools"},
	}); err != nil {
		t.Fatalf("Create bookmark: %v", err)
	}

	list, err := tagAPI.List(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "dev::go" || list[0].RefCount != 1 {
		t.Fatalf("List = (%+v, %v)", list, err)
	}

	suggested, err := tagAPI.Suggest(ctx, "go", 5)
	if err != nil || len(suggested) != 1 || suggested[0].Name != "dev::go" {
		t.Fatalf("Suggest = (%+v, %v)", suggested, err)
	}

	renamed, err := tagAPI.Rename(ctx, created.ID, "DEV::Golang")
	if err != nil || renamed.Name != "dev::golang" {
		t.Fatalf("Rename = (%+v, %v)", renamed, err)
	}

	other, err := tagAPI.Create(ctx, "lang::go")
	if err != nil {
		t.Fatalf("Create other: %v", err)
	}
	if _, err := tagAPI.Merge(ctx, renamed.ID, other.ID); err != nil {
		t.Fatalf("Merge: %v", err)
	}

	if _, err := tagAPI.Create(ctx, "unused"); err != nil {
		t.Fatalf("Create unused: %v", err)
	}
	pruned, err := tagAPI.PruneUnused(ctx)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneUnused = (%d, %v), want 1", pruned, err)
	}

	if err := tagAPI.Delete(ctx, other.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}
