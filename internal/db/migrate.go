package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
)

//go:embed sql/*.sql
var schemaFS embed.FS

type migration struct {
	version int
	files   []string
}

// migrations maps each PRAGMA user_version step to its ordered domain SQL files.
// Future milestones (e.g. MVP 2 media library tables) append a new version entry here.
var migrations = []migration{
	{
		version: 1,
		files: []string{
			"sql/01_bookmarks.sql",
			"sql/02_attachments.sql",
			"sql/03_tags.sql",
			"sql/04_fts.sql",
		},
	},
}

func (d *DB) migrate(ctx context.Context) error {
	current, err := d.SchemaVersion(ctx)
	if err != nil {
		return err
	}

	latest := migrations[len(migrations)-1].version
	if current > latest {
		return fmt.Errorf("database schema version %d is newer than supported version %d", current, latest)
	}

	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		if err := d.applyMigration(ctx, m); err != nil {
			return fmt.Errorf("apply migration v%d: %w", m.version, err)
		}
	}
	return nil
}

func (d *DB) applyMigration(ctx context.Context, m migration) error {
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		for _, file := range m.files {
			raw, err := schemaFS.ReadFile(file)
			if err != nil {
				return fmt.Errorf("read embedded sql %q: %w", file, err)
			}
			if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
				return fmt.Errorf("exec %q: %w", file, err)
			}
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d;", m.version)); err != nil {
			return fmt.Errorf("set user_version=%d: %w", m.version, err)
		}
		return nil
	})
}
