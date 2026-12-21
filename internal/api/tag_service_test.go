package api

import (
	"context"
	"errors"
	"testing"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

func TestTagService_NilSafety(t *testing.T) {
	apiSvc := NewTagService(nil)
	if _, err := apiSvc.List(); !errors.Is(err, errTagServiceUnavailable) {
		t.Fatalf("nil List err = %v, want %v", err, errTagServiceUnavailable)
	}
	if _, err := apiSvc.Create(context.Background(), "go"); !errors.Is(err, errTagServiceUnavailable) {
		t.Fatalf("nil Create err = %v, want %v", err, errTagServiceUnavailable)
	}
}

func TestTagService_EndToEnd(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer database.Close()

	res, err := database.SQL().ExecContext(ctx,
		`INSERT INTO sites (domain, url, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"go.dev", "https://go.dev", "Go", 100, 100,
	)
	if err != nil {
		t.Fatalf("insert site: %v", err)
	}
	siteID, _ := res.LastInsertId()

	res, err = database.SQL().ExecContext(ctx,
		`INSERT INTO pages (site_id, url, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		siteID, "https://go.dev/doc", "Docs", 100, 100,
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

	if _, err := apiSvc.SetEntityTags(ctx, tag.EntitySite, siteID, []string{"dev::go", "tools"}); err != nil {
		t.Fatalf("SetEntityTags(site): %v", err)
	}
	if _, err := apiSvc.SetEntityTags(ctx, tag.EntityPage, pageID, []string{"docs"}); err != nil {
		t.Fatalf("SetEntityTags(page): %v", err)
	}

	pageTags, err := apiSvc.GetEntityTags(tag.EntityPage, pageID)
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
