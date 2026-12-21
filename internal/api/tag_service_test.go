package api

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

func TestTagService_NilSafety(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		svc  *TagService
	}{
		{name: "nil underlying service", svc: NewTagService(nil)},
		{name: "nil receiver", svc: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := []struct {
				method string
				err    error
			}{
				{"List", func() error { _, err := tc.svc.List(); return err }()},
				{"Suggest", func() error { _, err := tc.svc.Suggest("go", 5); return err }()},
				{"Create", func() error { _, err := tc.svc.Create(ctx, "go"); return err }()},
				{"Rename", func() error { _, err := tc.svc.Rename(ctx, 1, "go"); return err }()},
				{"Merge", func() error { _, err := tc.svc.Merge(ctx, 1, 2); return err }()},
				{"Delete", tc.svc.Delete(ctx, 1)},
				{"PruneUnused", func() error { _, err := tc.svc.PruneUnused(ctx); return err }()},
				{"SetEntityTags", func() error { _, err := tc.svc.SetEntityTags(ctx, tag.EntityBookmark, 1, []string{"go"}); return err }()},
				{"GetEntityTags", func() error { _, err := tc.svc.GetEntityTags(tag.EntityBookmark, 1); return err }()},
			}
			for _, call := range calls {
				if !errors.Is(call.err, errTagServiceUnavailable) {
					t.Fatalf("%s err = %v, want %v", call.method, call.err, errTagServiceUnavailable)
				}
			}
		})
	}
}

func TestTagService_EmptySlicesMarshalAsJSONArray(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer database.Close()

	res, err := database.SQL().ExecContext(ctx,
		`INSERT INTO bookmarks (parent_id, domain, url, title, created_at, updated_at) VALUES (NULL, ?, ?, ?, ?, ?)`,
		"empty.dev", "https://empty.dev", "Empty", 100, 100,
	)
	if err != nil {
		t.Fatalf("insert bookmark: %v", err)
	}
	siteID, _ := res.LastInsertId()

	svc, err := tag.NewService(ctx, database)
	if err != nil {
		t.Fatalf("tag.NewService: %v", err)
	}
	apiSvc := NewTagService(svc)

	assertJSON := func(label string, v any, want string) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", label, err)
		}
		if string(raw) != want {
			t.Fatalf("%s JSON = %s, want %s", label, raw, want)
		}
	}

	list, err := apiSvc.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	assertJSON("List", list, "[]")

	suggested, err := apiSvc.Suggest("", 10)
	if err != nil {
		t.Fatalf("Suggest: %v", err)
	}
	assertJSON("Suggest", suggested, "[]")

	entityTags, err := apiSvc.GetEntityTags(tag.EntityBookmark, siteID)
	if err != nil {
		t.Fatalf("GetEntityTags: %v", err)
	}
	assertJSON("GetEntityTags", entityTags, `{"own":[],"inherited":[]}`)

	cleared, err := apiSvc.SetEntityTags(ctx, tag.EntityBookmark, siteID, []string{})
	if err != nil {
		t.Fatalf("SetEntityTags(empty): %v", err)
	}
	assertJSON("SetEntityTags(empty)", cleared, "[]")
}

func TestTagService_EndToEnd(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer database.Close()

	res, err := database.SQL().ExecContext(ctx,
		`INSERT INTO bookmarks (parent_id, domain, url, title, created_at, updated_at) VALUES (NULL, ?, ?, ?, ?, ?)`,
		"go.dev", "https://go.dev", "Go", 100, 100,
	)
	if err != nil {
		t.Fatalf("insert site: %v", err)
	}
	siteID, _ := res.LastInsertId()

	res, err = database.SQL().ExecContext(ctx,
		`INSERT INTO bookmarks (parent_id, domain, url, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		siteID, "go.dev", "https://go.dev/doc", "Docs", 100, 100,
	)
	if err != nil {
		t.Fatalf("insert page: %v", err)
	}
	pageID, _ := res.LastInsertId()

	svc, err := tag.NewService(ctx, database)
	if err != nil {
		t.Fatalf("tag.NewService: %v", err)
	}
	apiSvc := NewTagService(svc)

	created, err := apiSvc.Create(ctx, "dev::go")
	if err != nil || created.Name != "dev::go" {
		t.Fatalf("Create = (%+v, %v), want dev::go", created, err)
	}

	if _, err := apiSvc.SetEntityTags(ctx, tag.EntityBookmark, siteID, []string{"dev::go", "tools"}); err != nil {
		t.Fatalf("SetEntityTags(site): %v", err)
	}
	if _, err := apiSvc.SetEntityTags(ctx, tag.EntityBookmark, pageID, []string{"docs"}); err != nil {
		t.Fatalf("SetEntityTags(page): %v", err)
	}

	pageTags, err := apiSvc.GetEntityTags(tag.EntityBookmark, pageID)
	if err != nil || len(pageTags.Own) != 1 || len(pageTags.Inherited) != 2 {
		t.Fatalf("GetEntityTags(page) = (%+v, %v), want 1 own and 2 inherited", pageTags, err)
	}

	list, err := apiSvc.List()
	if err != nil || len(list) != 3 {
		t.Fatalf("List = (%+v, %v), want 3 tags", list, err)
	}

	suggested, err := apiSvc.Suggest("go", 5)
	if err != nil || len(suggested) != 1 || suggested[0].Name != "dev::go" {
		t.Fatalf("Suggest = (%+v, %v), want [dev::go]", suggested, err)
	}

	renamed, err := apiSvc.Rename(ctx, created.ID, "dev::golang")
	if err != nil || renamed.Name != "dev::golang" {
		t.Fatalf("Rename = (%+v, %v), want dev::golang", renamed, err)
	}

	other, err := apiSvc.Create(ctx, "lang::go")
	if err != nil {
		t.Fatalf("Create(lang::go): %v", err)
	}
	if _, err := apiSvc.Merge(ctx, renamed.ID, other.ID); err != nil {
		t.Fatalf("Merge: %v", err)
	}

	if _, err := apiSvc.Create(ctx, "unused"); err != nil {
		t.Fatalf("Create(unused): %v", err)
	}
	pruned, err := apiSvc.PruneUnused(ctx)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneUnused = (%d, %v), want 1", pruned, err)
	}

	if err := apiSvc.Delete(ctx, other.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}
