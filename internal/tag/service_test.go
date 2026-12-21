package tag

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"quickstash/internal/db"
)

func openTestService(t *testing.T) (*db.DB, *Service) {
	t.Helper()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	svc, err := NewService(context.Background(), database)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return database, svc
}

func TestService_CRUDInheritanceGroupedSearchAndRefCounts(t *testing.T) {
	ctx := context.Background()
	database, svc := openTestService(t)

	site1 := insertTestSite(t, database, "go.dev")
	site2 := insertTestSite(t, database, "rust-lang.org")
	page1 := insertTestPage(t, database, site1, "https://go.dev/doc")
	page2 := insertTestPage(t, database, site2, "https://rust-lang.org/learn")

	// Register newly created sites/pages (mirroring bookmark module post-commit hooks).
	svc.RegisterSite(site1)
	svc.RegisterSite(site2)
	svc.RegisterPage(page1, site1)
	svc.RegisterPage(page2, site2)

	// 1. SetEntityTags creates missing tags on demand and updates full in-memory index.
	siteTags, err := svc.SetEntityTags(ctx, EntitySite, site1, []string{"dev::go", "tools"})
	if err != nil || len(siteTags) != 2 {
		t.Fatalf("SetEntityTags(site1) = (%v, %v), want 2 tags", siteTags, err)
	}
	// Page1 also gets "dev::go" directly plus its own "doc" tag.
	if _, err := svc.SetEntityTags(ctx, EntityPage, page1, []string{"dev::go", "doc"}); err != nil {
		t.Fatalf("SetEntityTags(page1): %v", err)
	}

	// 2. ListTags computes accurate SiteCount, PageCount, and RefCount purely from memory.
	infos := svc.ListTags()
	byName := make(map[string]TagRefInfo, len(infos))
	for _, info := range infos {
		byName[info.Name] = info
	}
	if devGo := byName["dev::go"]; devGo.SiteCount != 1 || devGo.PageCount != 1 || devGo.RefCount != 2 {
		t.Fatalf("dev::go ref counts = (%d,%d,%d), want (1,1,2)", devGo.SiteCount, devGo.PageCount, devGo.RefCount)
	}
	if doc := byName["doc"]; doc.SiteCount != 0 || doc.PageCount != 1 || doc.RefCount != 1 {
		t.Fatalf("doc ref counts = (%d,%d,%d), want (0,1,1)", doc.SiteCount, doc.PageCount, doc.RefCount)
	}

	// 3. GetEntityTags keeps Own and Inherited truthful without cross-deduplication (Option A).
	p1Tags, err := svc.GetEntityTags(EntityPage, page1)
	if err != nil {
		t.Fatalf("GetEntityTags(page1): %v", err)
	}
	if !slices.Equal(tagNames(p1Tags.Own), []string{"dev::go", "doc"}) {
		t.Fatalf("page1 Own = %v, want [dev::go doc]", tagNames(p1Tags.Own))
	}
	if !slices.Equal(tagNames(p1Tags.Inherited), []string{"dev::go", "tools"}) {
		t.Fatalf("page1 Inherited = %v, want [dev::go tools]", tagNames(p1Tags.Inherited))
	}

	// Untagged site returns non-nil empty slices; missing site returns ErrEntityNotFound.
	s2Tags, err := svc.GetEntityTags(EntitySite, site2)
	if err != nil || s2Tags.Own == nil || len(s2Tags.Own) != 0 || s2Tags.Inherited == nil || len(s2Tags.Inherited) != 0 {
		t.Fatalf("GetEntityTags(site2) = (%+v, %v), want empty non-nil slices", s2Tags, err)
	}
	if _, err := svc.GetEntityTags(EntitySite, 9999); !errors.Is(err, ErrEntityNotFound) {
		t.Fatalf("GetEntityTags missing site err = %v, want ErrEntityNotFound", err)
	}

	// 4. Pure-memory batch reads for site/page lists.
	siteMap := svc.GetSiteTagsMap([]int64{site1, site2})
	if len(siteMap[site1]) != 2 || len(siteMap[site2]) != 0 {
		t.Fatalf("GetSiteTagsMap = %+v, unexpected counts", siteMap)
	}
	pageBatch := svc.GetPageTagsBatch([]int64{page1, page2})
	if len(pageBatch[page1].Own) != 2 || len(pageBatch[page1].Inherited) != 2 {
		t.Fatalf("pageBatch[page1] = %+v, want 2 own and 2 inherited", pageBatch[page1])
	}
	if pageBatch[page2].Own == nil || len(pageBatch[page2].Own) != 0 || len(pageBatch[page2].Inherited) != 0 {
		t.Fatalf("pageBatch[page2] = %+v, want empty non-nil slices", pageBatch[page2])
	}

	// 5. Rename updates memory index immediately (reflected in inherited tags and ListTags).
	devGoID := byName["dev::go"].ID
	if _, err := svc.RenameTag(ctx, devGoID, "dev::golang"); err != nil {
		t.Fatalf("RenameTag: %v", err)
	}
	p1AfterRename, err := svc.GetEntityTags(EntityPage, page1)
	if err != nil {
		t.Fatalf("GetEntityTags after rename: %v", err)
	}
	if !slices.Equal(tagNames(p1AfterRename.Inherited), []string{"dev::golang", "tools"}) {
		t.Fatalf("page1 Inherited after rename = %v, want [dev::golang tools]", tagNames(p1AfterRename.Inherited))
	}

	// 6. Merge updates memory inheritance & peer-level MatchSites/MatchPages immediately.
	targetTag, err := svc.CreateTag(ctx, "lang::go")
	if err != nil {
		t.Fatalf("CreateTag(lang::go): %v", err)
	}
	if _, err := svc.MergeTags(ctx, devGoID, targetTag.ID); err != nil {
		t.Fatalf("MergeTags: %v", err)
	}
	if gotSites := svc.MatchSites(Filter{All: []int64{targetTag.ID}}); gotSites.AllMatched || !slices.Equal(gotSites.IDs, []int64{site1}) {
		t.Fatalf("MatchSites after merge = %+v, want [%d]", gotSites, site1)
	}
	if gotPages := svc.MatchPages(Filter{All: []int64{targetTag.ID}}); gotPages.AllMatched || !slices.Equal(gotPages.IDs, []int64{page1}) {
		t.Fatalf("MatchPages after merge = %+v, want [%d]", gotPages, page1)
	}

	// 7. PruneUnusedTags removes unused tags from both DB and memory SuggestTags.
	if _, err := svc.CreateTag(ctx, "orphan_tag"); err != nil {
		t.Fatalf("CreateTag(orphan_tag): %v", err)
	}
	if len(svc.SuggestTags("orphan_tag", 5)) != 1 {
		t.Fatal("expected orphan_tag in SuggestTags before prune")
	}
	pruned, err := svc.PruneUnusedTags(ctx)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneUnusedTags = (%d, %v), want (1, nil)", pruned, err)
	}
	if len(svc.SuggestTags("orphan_tag", 5)) != 0 {
		t.Fatal("orphan_tag still present in SuggestTags after prune")
	}

	// 8. DeleteTag removes from DB and memory index.
	if err := svc.DeleteTag(ctx, targetTag.ID); err != nil {
		t.Fatalf("DeleteTag: %v", err)
	}
	if matchDeleted := svc.MatchSites(Filter{All: []int64{targetTag.ID}}); len(matchDeleted.IDs) != 0 {
		t.Fatalf("MatchSites after delete = %+v, want empty", matchDeleted)
	}

	// 9. A fresh NewService on the same DB rebuilds the complete memory index cleanly.
	reloadedSvc, err := NewService(ctx, database)
	if err != nil {
		t.Fatalf("second NewService: %v", err)
	}
	reloadedP1, err := reloadedSvc.GetEntityTags(EntityPage, page1)
	if err != nil {
		t.Fatalf("reloadedSvc.GetEntityTags(page1): %v", err)
	}
	if !slices.Equal(tagNames(reloadedP1.Own), []string{"doc"}) || !slices.Equal(tagNames(reloadedP1.Inherited), []string{"tools"}) {
		t.Fatalf("reloaded page1 tags = %+v, want own=[doc] inherited=[tools]", reloadedP1)
	}
}

func TestService_TxRollbackAndLifecycleHooks(t *testing.T) {
	ctx := context.Background()
	database, svc := openTestService(t)

	site1 := insertTestSite(t, database, "rollback.example.com")
	site2 := insertTestSite(t, database, "target.example.com")
	page1 := insertTestPage(t, database, site1, "https://rollback.example.com/1")
	svc.RegisterSite(site1)
	svc.RegisterSite(site2)
	svc.RegisterPage(page1, site1)

	if _, err := svc.SetEntityTags(ctx, EntitySite, site1, []string{"initial"}); err != nil {
		t.Fatalf("seed site1 tags: %v", err)
	}
	if _, err := svc.SetEntityTags(ctx, EntityPage, page1, []string{"page_tag"}); err != nil {
		t.Fatalf("seed page1 tags: %v", err)
	}

	// Attempt SetEntityTagsTx inside a transaction that aborts; caller never runs onCommit.
	abortErr := errors.New("simulated bookmark failure")
	err := database.WithTx(ctx, func(tx *sql.Tx) error {
		if _, _, err := svc.SetEntityTagsTx(ctx, tx, EntityPage, page1, []string{"rolled_back_tag"}); err != nil {
			return err
		}
		return abortErr
	})
	if !errors.Is(err, abortErr) {
		t.Fatalf("WithTx err = %v, want %v", err, abortErr)
	}

	// Memory index must stay completely clean after rollback.
	p1Tags, err := svc.GetEntityTags(EntityPage, page1)
	if err != nil || !slices.Equal(tagNames(p1Tags.Own), []string{"page_tag"}) {
		t.Fatalf("page1 tags after rollback = (%+v, %v), want [page_tag]", p1Tags, err)
	}
	if len(svc.SuggestTags("rolled_back_tag", 5)) != 0 {
		t.Fatal("rolled_back_tag leaked into SuggestTags after rollback")
	}

	// Moving page1 to site2 updates inherited tags immediately.
	svc.RegisterPage(page1, site2)
	p1Moved, err := svc.GetEntityTags(EntityPage, page1)
	if err != nil || len(p1Moved.Inherited) != 0 {
		t.Fatalf("page1 inherited after move to untagged site2 = (%+v, %v), want empty", p1Moved, err)
	}

	// DeleteEntityTagsTx + UnregisterPage cleans both DB and memory on commit.
	onCommit, err := db.WithTxResult(ctx, database, func(tx *sql.Tx) (func(), error) {
		return svc.DeleteEntityTagsTx(ctx, tx, EntityPage, page1)
	})
	if err != nil {
		t.Fatalf("DeleteEntityTagsTx: %v", err)
	}
	onCommit()
	svc.UnregisterPage(page1)

	if _, err := svc.GetEntityTags(EntityPage, page1); !errors.Is(err, ErrEntityNotFound) {
		t.Fatalf("GetEntityTags after UnregisterPage err = %v, want ErrEntityNotFound", err)
	}

	// UnregisterSite cleans site1 from memory index.
	svc.UnregisterSite(site1)
	if _, err := svc.GetEntityTags(EntitySite, site1); !errors.Is(err, ErrEntityNotFound) {
		t.Fatalf("GetEntityTags after UnregisterSite err = %v, want ErrEntityNotFound", err)
	}
}

func TestService_BoundaryValidation(t *testing.T) {
	ctx := context.Background()
	database, svc := openTestService(t)

	// Self-merge is rejected upfront at the Service boundary without opening a transaction.
	if _, err := svc.MergeTags(ctx, 1, 1); !errors.Is(err, ErrSameTag) {
		t.Fatalf("MergeTags(1, 1) err = %v, want ErrSameTag", err)
	}

	cases := []struct {
		name       string
		entityType EntityType
		entityID   int64
		wantErr    error
	}{
		{name: "invalid entity type", entityType: EntityType("folder"), entityID: 1, wantErr: ErrInvalidEntityType},
		{name: "zero entity id", entityType: EntitySite, entityID: 0, wantErr: ErrInvalidEntityID},
		{name: "negative entity id", entityType: EntityPage, entityID: -5, wantErr: ErrInvalidEntityID},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.GetEntityTags(tc.entityType, tc.entityID); !errors.Is(err, tc.wantErr) {
				t.Fatalf("GetEntityTags err = %v, want %v", err, tc.wantErr)
			}
			if _, err := svc.SetEntityTags(ctx, tc.entityType, tc.entityID, []string{"go"}); !errors.Is(err, tc.wantErr) {
				t.Fatalf("SetEntityTags err = %v, want %v", err, tc.wantErr)
			}
			err := database.WithTx(ctx, func(tx *sql.Tx) error {
				_, txErr := svc.DeleteEntityTagsTx(ctx, tx, tc.entityType, tc.entityID)
				return txErr
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("DeleteEntityTagsTx err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
