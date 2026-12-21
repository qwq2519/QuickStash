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

func TestRepo_EntityBindingsSnapshotAndPrune(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)

	site1 := insertTestSite(t, database, "a.example.com")
	site2 := insertTestSite(t, database, "b.example.com")
	page1 := insertTestPage(t, database, site1, "https://a.example.com/1")
	page2 := insertTestPage(t, database, site1, "https://a.example.com/2")
	page3 := insertTestPage(t, database, site2, "https://b.example.com/1")

	// Reject nonexistent entity before writing join rows.
	err := database.WithTx(ctx, func(tx *sql.Tx) error {
		_, _, txErr := r.setEntityTagsTx(ctx, tx, EntitySite, 9999, []string{"dev"}, 100)
		return txErr
	})
	if !errors.Is(err, ErrEntityNotFound) {
		t.Fatalf("setEntityTagsTx nonexistent site err = %v, want ErrEntityNotFound", err)
	}

	if _, err := r.createTag(ctx, database.SQL(), "unused_tag", 100); err != nil {
		t.Fatalf("create unused_tag: %v", err)
	}

	var gotPageOwnerSite int64
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		if _, _, err := r.setEntityTagsTx(ctx, tx, EntitySite, site1, []string{"shared", "site_only"}, 100); err != nil {
			return err
		}
		if _, _, err := r.setEntityTagsTx(ctx, tx, EntitySite, site2, []string{"shared"}, 100); err != nil {
			return err
		}
		var err error
		if _, gotPageOwnerSite, err = r.setEntityTagsTx(ctx, tx, EntityPage, page1, []string{"shared", "page_only"}, 100); err != nil {
			return err
		}
		if _, _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page2, []string{"shared"}, 100); err != nil {
			return err
		}
		if _, _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page3, []string{"shared"}, 100); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("bind tags: %v", err)
	}
	if gotPageOwnerSite != site1 {
		t.Fatalf("setEntityTagsTx page1 ownerSiteID = %d, want %d", gotPageOwnerSite, site1)
	}

	snap, err := r.loadSnapshot(ctx, database.SQL())
	if err != nil {
		t.Fatalf("loadSnapshot: %v", err)
	}
	if len(snap.tags) != 4 || len(snap.siteIDs) != 2 || len(snap.pageSite) != 3 {
		t.Fatalf("snapshot sizes = (tags:%d sites:%d pages:%d), want (4, 2, 3)",
			len(snap.tags), len(snap.siteIDs), len(snap.pageSite))
	}
	if len(snap.siteTagIDs[site1]) != 2 || len(snap.pageTagIDs[page1]) != 2 {
		t.Fatalf("snapshot bindings unexpected: site1=%v page1=%v", snap.siteTagIDs[site1], snap.pageTagIDs[page1])
	}

	// Removing all bindings from site1 keeps site_only in tags (0-ref retention).
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		_, _, txErr := r.setEntityTagsTx(ctx, tx, EntitySite, site1, []string{}, 200)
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
		if _, _, err := r.setEntityTagsTx(ctx, tx, EntitySite, site1, []string{"猫", "猫猫"}, 100); err != nil {
			return err
		}
		// site2 has ONLY src (tests migration to dst).
		if _, _, err := r.setEntityTagsTx(ctx, tx, EntitySite, site2, []string{"猫"}, 100); err != nil {
			return err
		}
		// page1 has BOTH src and dst; page2 has ONLY src.
		if _, _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page1, []string{"猫", "猫猫"}, 100); err != nil {
			return err
		}
		if _, _, err := r.setEntityTagsTx(ctx, tx, EntityPage, page2, []string{"猫"}, 100); err != nil {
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

	snap, err := r.loadSnapshot(ctx, database.SQL())
	if err != nil {
		t.Fatalf("loadSnapshot after merge: %v", err)
	}
	if len(snap.tags) != 1 || snap.tags[0].ID != dst.ID {
		t.Fatalf("tags after merge = %+v, want only dst", snap.tags)
	}
	if !slices.Equal(snap.siteTagIDs[site1], []int64{dst.ID}) || !slices.Equal(snap.siteTagIDs[site2], []int64{dst.ID}) {
		t.Fatalf("siteTagIDs after merge = %+v, want dst on both sites", snap.siteTagIDs)
	}
	if !slices.Equal(snap.pageTagIDs[page1], []int64{dst.ID}) || !slices.Equal(snap.pageTagIDs[page2], []int64{dst.ID}) {
		t.Fatalf("pageTagIDs after merge = %+v, want dst on both pages", snap.pageTagIDs)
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
		_, _, txErr := r.setEntityTagsTx(ctx, tx, EntityPage, page1, []string{"temp"}, 200)
		return txErr
	})
	if err != nil {
		t.Fatalf("bind temp tag: %v", err)
	}
	if err := r.deleteEntityTags(ctx, database.SQL(), EntityPage, page1); err != nil {
		t.Fatalf("deleteEntityTags: %v", err)
	}
	snap, err = r.loadSnapshot(ctx, database.SQL())
	if err != nil {
		t.Fatalf("loadSnapshot after deleteEntityTags: %v", err)
	}
	if len(snap.pageTagIDs[page1]) != 0 {
		t.Fatalf("page1 tags after deleteEntityTags = %v, want empty", snap.pageTagIDs[page1])
	}
}
