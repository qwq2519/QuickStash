package tag

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"quickstash/internal/db"
)

func openTestRepo(t *testing.T) (*db.DB, *repo) {
	t.Helper()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	return database, newRepo(database)
}

func insertTestSite(t *testing.T, database *db.DB, domain string) int64 {
	t.Helper()
	res, err := database.SQL().ExecContext(context.Background(),
		`INSERT INTO sites (domain, url, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		domain, "https://"+domain, domain, 100, 100,
	)
	if err != nil {
		t.Fatalf("insert test site %q: %v", domain, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func insertTestPage(t *testing.T, database *db.DB, siteID int64, url string) int64 {
	t.Helper()
	res, err := database.SQL().ExecContext(context.Background(),
		`INSERT INTO pages (site_id, url, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		siteID, url, url, 100, 100,
	)
	if err != nil {
		t.Fatalf("insert test page %q: %v", url, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestRepo_CreateEnsureRenameAndCaseSensitivity(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)

	// Single-statement createTag works directly on *sql.DB without opening a transaction.
	tLower, err := r.createTag(ctx, database.SQL(), "goland", 100)
	if err != nil {
		t.Fatalf("create goland: %v", err)
	}
	tUpper, err := r.createTag(ctx, database.SQL(), "Goland", 101)
	if err != nil {
		t.Fatalf("create Goland: %v", err)
	}
	if tLower.ID == tUpper.ID {
		t.Fatalf("expected distinct IDs for goland and Goland, got %d", tLower.ID)
	}

	// Exact duplicate must return ErrAlreadyExists.
	if _, err := r.createTag(ctx, database.SQL(), "goland", 102); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
	}

	// ensureTagsTx batch-inserts missing tags and returns all requested tags sorted by name.
	var ensured []Tag
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		ensured, txErr = r.ensureTagsTx(ctx, tx, []string{"表情包::猫猫", "goland", "dev::go"}, 103)
		return txErr
	})
	if err != nil {
		t.Fatalf("ensureTagsTx: %v", err)
	}
	gotNames := []string{ensured[0].Name, ensured[1].Name, ensured[2].Name}
	wantNames := []string{"dev::go", "goland", "表情包::猫猫"}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("ensured names = %v, want %v", gotNames, wantNames)
	}

	// Rename colliding with an existing tag must fail with ErrAlreadyExists and hint merge.
	if _, err := r.renameTag(ctx, database.SQL(), tLower.ID, "Goland"); !errors.Is(err, ErrAlreadyExists) || !strings.Contains(err.Error(), "merge") {
		t.Fatalf("rename collision err = %v, want ErrAlreadyExists with merge hint", err)
	}

	// Rename to a new name succeeds, and same-name rename is a safe no-op.
	renamed, err := r.renameTag(ctx, database.SQL(), tLower.ID, "ide::goland")
	if err != nil || renamed.Name != "ide::goland" || renamed.CreatedAt != 100 {
		t.Fatalf("renameTag = (%+v, %v), want name=ide::goland createdAt=100", renamed, err)
	}
	noop, err := r.renameTag(ctx, database.SQL(), tLower.ID, "ide::goland")
	if err != nil || noop.Name != "ide::goland" {
		t.Fatalf("same-name rename = (%+v, %v), want no-op success", noop, err)
	}

	// Rename missing ID returns ErrNotFound.
	if _, err := r.renameTag(ctx, database.SQL(), 99999, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename missing err = %v, want ErrNotFound", err)
	}
}

func TestRepo_EntityBindingsRefCountsAndPrune(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)

	site1 := insertTestSite(t, database, "a.example.com")
	site2 := insertTestSite(t, database, "b.example.com")
	page1 := insertTestPage(t, database, site1, "https://a.example.com/1")
	page2 := insertTestPage(t, database, site1, "https://a.example.com/2")
	page3 := insertTestPage(t, database, site2, "https://b.example.com/1")

	// Reject nonexistent entity before writing join rows.
	err := database.WithTx(ctx, func(tx *sql.Tx) error {
		_, txErr := r.setEntityTagsTx(ctx, tx, EntitySite, 9999, []string{"dev"}, 100)
		return txErr
	})
	if !errors.Is(err, ErrEntityNotFound) {
		t.Fatalf("setEntityTagsTx nonexistent site err = %v, want ErrEntityNotFound", err)
	}

	if _, err := r.createTag(ctx, database.SQL(), "unused_tag", 100); err != nil {
		t.Fatalf("create unused_tag: %v", err)
	}

	// Bind "shared" to 2 sites and 3 pages to verify RefCount avoids Cartesian multiplication.
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := r.setEntityTagsTx(ctx, tx, EntitySite, site1, []string{"shared", "site_only"}, 100); err != nil {
			return err
		}
		if _, err := r.setEntityTagsTx(ctx, tx, EntitySite, site2, []string{"shared"}, 100); err != nil {
			return err
		}
		if _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page1, []string{"shared", "page_only"}, 100); err != nil {
			return err
		}
		if _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page2, []string{"shared"}, 100); err != nil {
			return err
		}
		if _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page3, []string{"shared"}, 100); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("bind tags: %v", err)
	}

	infos, err := r.listTagRefInfos(ctx, database.SQL())
	if err != nil {
		t.Fatalf("listTagRefInfos: %v", err)
	}

	byName := make(map[string]TagRefInfo, len(infos))
	names := make([]string, 0, len(infos))
	for _, info := range infos {
		byName[info.Name] = info
		names = append(names, info.Name)
	}
	wantOrder := []string{"page_only", "shared", "site_only", "unused_tag"}
	if !slices.Equal(names, wantOrder) {
		t.Fatalf("listTagRefInfos order = %v, want %v", names, wantOrder)
	}

	shared := byName["shared"]
	if shared.SiteCount != 2 || shared.PageCount != 3 || shared.RefCount != 5 {
		t.Fatalf("shared counts = (%d, %d, %d), want (2, 3, 5)", shared.SiteCount, shared.PageCount, shared.RefCount)
	}
	if byName["unused_tag"].RefCount != 0 {
		t.Fatalf("unused_tag RefCount = %d, want 0", byName["unused_tag"].RefCount)
	}

	// Verify own tags, site tag IDs, page site lookup, and batch page tags.
	ownSite1, err := r.getEntityOwnTags(ctx, database.SQL(), EntitySite, site1)
	if err != nil || len(ownSite1) != 2 {
		t.Fatalf("getEntityOwnTags(site1) = (%v, %v), want 2 tags", ownSite1, err)
	}
	site1IDs, err := r.getSiteTagIDs(ctx, database.SQL(), site1)
	if err != nil || len(site1IDs) != 2 {
		t.Fatalf("getSiteTagIDs(site1) = (%v, %v), want 2 ids", site1IDs, err)
	}
	gotSiteID, err := r.getPageSiteID(ctx, database.SQL(), page1)
	if err != nil || gotSiteID != site1 {
		t.Fatalf("getPageSiteID(page1) = (%d, %v), want %d", gotSiteID, err, site1)
	}
	batch, err := r.getPageOwnTagsBatch(ctx, database.SQL(), []int64{page1, page2, page3})
	if err != nil || len(batch[page1]) != 2 || len(batch[page2]) != 1 || len(batch[page3]) != 1 {
		t.Fatalf("getPageOwnTagsBatch unexpected result: %v, err=%v", batch, err)
	}

	// Removing all bindings from site1 keeps site_only in tags (0-ref retention).
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		_, txErr := r.setEntityTagsTx(ctx, tx, EntitySite, site1, []string{}, 200)
		return txErr
	})
	if err != nil {
		t.Fatalf("clear site1 tags: %v", err)
	}

	// PruneUnusedTags should now delete both "unused_tag" and "site_only".
	pruned, err := r.pruneUnusedTags(ctx, database.SQL())
	if err != nil {
		t.Fatalf("pruneUnusedTags: %v", err)
	}
	if pruned != 2 {
		t.Fatalf("pruned = %d, want 2", pruned)
	}

	allTags, err := r.loadAllTags(ctx, database.SQL())
	if err != nil {
		t.Fatalf("loadAllTags: %v", err)
	}
	if len(allTags) != 2 {
		t.Fatalf("remaining tags = %v, want 2 (page_only, shared)", allTags)
	}

	// Verify loadAllSiteTagIDs reflects only site2 now.
	siteTagMap, err := r.loadAllSiteTagIDs(ctx, database.SQL())
	if err != nil {
		t.Fatalf("loadAllSiteTagIDs: %v", err)
	}
	if len(siteTagMap) != 1 || len(siteTagMap[site2]) != 1 {
		t.Fatalf("loadAllSiteTagIDs = %v, want only site2 with 1 tag", siteTagMap)
	}
}

func TestRepo_MergeAndDeleteTag(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)

	site1 := insertTestSite(t, database, "s1.example.com")
	site2 := insertTestSite(t, database, "s2.example.com")
	page1 := insertTestPage(t, database, site1, "https://s1.example.com/1")
	page2 := insertTestPage(t, database, site2, "https://s2.example.com/1")

	src, err := r.createTag(ctx, database.SQL(), "猫", 100)
	if err != nil {
		t.Fatalf("create src: %v", err)
	}
	dst, err := r.createTag(ctx, database.SQL(), "猫猫", 100)
	if err != nil {
		t.Fatalf("create dst: %v", err)
	}

	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		// site1 has BOTH src and dst (tests overlap deduplication).
		if _, err := r.setEntityTagsTx(ctx, tx, EntitySite, site1, []string{"猫", "猫猫"}, 100); err != nil {
			return err
		}
		// site2 has ONLY src (tests migration to dst).
		if _, err := r.setEntityTagsTx(ctx, tx, EntitySite, site2, []string{"猫"}, 100); err != nil {
			return err
		}
		// page1 has BOTH src and dst; page2 has ONLY src.
		if _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page1, []string{"猫", "猫猫"}, 100); err != nil {
			return err
		}
		if _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page2, []string{"猫"}, 100); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("setup merge fixtures: %v", err)
	}

	// Self-merge must fail with ErrSameTag.
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		_, txErr := r.mergeTagsTx(ctx, tx, src.ID, src.ID)
		return txErr
	})
	if !errors.Is(err, ErrSameTag) {
		t.Fatalf("self merge err = %v, want ErrSameTag", err)
	}

	// Merge src ("猫") into dst ("猫猫").
	var merged Tag
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		merged, txErr = r.mergeTagsTx(ctx, tx, src.ID, dst.ID)
		return txErr
	})
	if err != nil {
		t.Fatalf("mergeTagsTx: %v", err)
	}
	if merged.ID != dst.ID {
		t.Fatalf("merged.ID = %d, want %d", merged.ID, dst.ID)
	}

	infos, err := r.listTagRefInfos(ctx, database.SQL())
	if err != nil {
		t.Fatalf("listTagRefInfos after merge: %v", err)
	}
	if len(infos) != 1 || infos[0].ID != dst.ID || infos[0].SiteCount != 2 || infos[0].PageCount != 2 || infos[0].RefCount != 4 {
		t.Fatalf("infos after merge = %+v, want single tag with SiteCount=2, PageCount=2, RefCount=4", infos)
	}

	// Delete dst tag and ensure join tables are completely cleaned up.
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		return r.deleteTagTx(ctx, tx, dst.ID)
	})
	if err != nil {
		t.Fatalf("deleteTagTx: %v", err)
	}

	// Deleting again must return ErrNotFound.
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		return r.deleteTagTx(ctx, tx, dst.ID)
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing tag err = %v, want ErrNotFound", err)
	}

	// Verify zero dangling join rows remain.
	var joinCount int
	if err := database.SQL().QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM site_tags) + (SELECT COUNT(*) FROM page_tags);`,
	).Scan(&joinCount); err != nil {
		t.Fatalf("count remaining join rows: %v", err)
	}
	if joinCount != 0 {
		t.Fatalf("remaining join rows = %d, want 0", joinCount)
	}

	// Verify deleteEntityTags cleans bindings cleanly without requiring a transaction.
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		_, txErr := r.setEntityTagsTx(ctx, tx, EntityPage, page1, []string{"temp"}, 200)
		return txErr
	})
	if err != nil {
		t.Fatalf("bind temp tag: %v", err)
	}
	if err := r.deleteEntityTags(ctx, database.SQL(), EntityPage, page1); err != nil {
		t.Fatalf("deleteEntityTags: %v", err)
	}
	ownPage1, err := r.getEntityOwnTags(ctx, database.SQL(), EntityPage, page1)
	if err != nil || len(ownPage1) != 0 {
		t.Fatalf("page1 tags after deleteEntityTags = (%v, %v), want empty", ownPage1, err)
	}
}
