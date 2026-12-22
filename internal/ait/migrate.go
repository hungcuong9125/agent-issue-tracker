package ait

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// migration is a forward-only schema change. Each migration receives
// a transaction and must apply exactly one version step.
type migration struct {
	version     int
	description string
	apply       func(ctx context.Context, tx *sql.Tx) error
	// applied reports that the step's effect is already present: older binaries
	// recorded the version only after all steps had committed, so an interrupted
	// upgrade can hold steps it does not mention. Unset when apply is repeatable.
	applied func(ctx context.Context, tx *sql.Tx) (bool, error)
}

// migrations is the ordered list of all schema migrations. The baseline
// (version 1) creates the initial tables. Future changes append here.
var migrations = []migration{
	{
		version:     1,
		description: "baseline schema",
		apply: func(ctx context.Context, tx *sql.Tx) error {
			statements := []string{
				`CREATE TABLE IF NOT EXISTS issues (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					legacy_id TEXT UNIQUE,
					public_id TEXT UNIQUE,
					type TEXT NOT NULL CHECK (type IN ('task', 'epic')),
					title TEXT NOT NULL,
					description TEXT NOT NULL DEFAULT '',
					status TEXT NOT NULL CHECK (status IN ('open', 'in_progress', 'closed', 'cancelled')),
					parent_id INTEGER NULL,
					priority TEXT NOT NULL DEFAULT 'P2' CHECK (priority IN ('P0', 'P1', 'P2', 'P3', 'P4')),
					created_at TEXT NOT NULL,
					updated_at TEXT NOT NULL,
					closed_at TEXT NULL,
					FOREIGN KEY (parent_id) REFERENCES issues(id)
				);`,
				`CREATE TABLE IF NOT EXISTS issue_dependencies (
					blocked_id INTEGER NOT NULL,
					blocker_id INTEGER NOT NULL,
					created_at TEXT NOT NULL,
					PRIMARY KEY (blocked_id, blocker_id),
					FOREIGN KEY (blocked_id) REFERENCES issues(id) ON DELETE CASCADE,
					FOREIGN KEY (blocker_id) REFERENCES issues(id) ON DELETE CASCADE
				);`,
				`CREATE TABLE IF NOT EXISTS issue_notes (
					id TEXT PRIMARY KEY,
					issue_id INTEGER NOT NULL,
					body TEXT NOT NULL,
					created_at TEXT NOT NULL,
					FOREIGN KEY (issue_id) REFERENCES issues(id) ON DELETE CASCADE
				);`,
				`CREATE TABLE IF NOT EXISTS project_config (
					id INTEGER PRIMARY KEY CHECK (id = 1),
					prefix TEXT NOT NULL,
					updated_at TEXT NOT NULL
				);`,
				`CREATE UNIQUE INDEX IF NOT EXISTS idx_issues_public_id ON issues(public_id);`,
				`CREATE UNIQUE INDEX IF NOT EXISTS idx_issues_legacy_id ON issues(legacy_id) WHERE legacy_id IS NOT NULL;`,
				`CREATE INDEX IF NOT EXISTS idx_issues_status ON issues(status);`,
				`CREATE INDEX IF NOT EXISTS idx_issues_parent_id ON issues(parent_id);`,
				`CREATE INDEX IF NOT EXISTS idx_issue_dependencies_blocker_id ON issue_dependencies(blocker_id);`,
				`CREATE INDEX IF NOT EXISTS idx_issue_notes_issue_id ON issue_notes(issue_id);`,
			}
			for _, stmt := range statements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		version:     2,
		description: "add issue claiming columns",
		applied:     issuesTableContains("claimed_at"),
		apply: func(ctx context.Context, tx *sql.Tx) error {
			statements := []string{
				`ALTER TABLE issues ADD COLUMN claimed_by TEXT NULL;`,
				`ALTER TABLE issues ADD COLUMN claimed_at TEXT NULL;`,
			}
			for _, stmt := range statements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		version:     3,
		description: "add initiative issue type",
		applied:     issuesTableContains("'initiative'"),
		apply: func(ctx context.Context, tx *sql.Tx) error {
			// SQLite cannot ALTER CHECK constraints, so we rebuild the
			// issues table. To avoid FK-reference rewriting problems
			// during renames, we back up all three related tables, drop
			// them, recreate with the updated schema, and restore data.
			statements := []string{
				// Back up existing data
				`CREATE TABLE _issues_backup AS SELECT * FROM issues;`,
				`CREATE TABLE _deps_backup AS SELECT * FROM issue_dependencies;`,
				`CREATE TABLE _notes_backup AS SELECT * FROM issue_notes;`,

				// Drop in dependency order
				`DROP TABLE issue_notes;`,
				`DROP TABLE issue_dependencies;`,
				`DROP TABLE issues;`,

				// Recreate issues with initiative in the CHECK constraint
				`CREATE TABLE issues (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					legacy_id TEXT UNIQUE,
					public_id TEXT UNIQUE,
					type TEXT NOT NULL CHECK (type IN ('task', 'epic', 'initiative')),
					title TEXT NOT NULL,
					description TEXT NOT NULL DEFAULT '',
					status TEXT NOT NULL CHECK (status IN ('open', 'in_progress', 'closed', 'cancelled')),
					parent_id INTEGER NULL,
					priority TEXT NOT NULL DEFAULT 'P2' CHECK (priority IN ('P0', 'P1', 'P2', 'P3', 'P4')),
					created_at TEXT NOT NULL,
					updated_at TEXT NOT NULL,
					closed_at TEXT NULL,
					claimed_by TEXT NULL,
					claimed_at TEXT NULL,
					FOREIGN KEY (parent_id) REFERENCES issues(id)
				);`,
				`INSERT INTO issues SELECT * FROM _issues_backup;`,

				// Recreate dependent tables
				`CREATE TABLE issue_dependencies (
					blocked_id INTEGER NOT NULL,
					blocker_id INTEGER NOT NULL,
					created_at TEXT NOT NULL,
					PRIMARY KEY (blocked_id, blocker_id),
					FOREIGN KEY (blocked_id) REFERENCES issues(id) ON DELETE CASCADE,
					FOREIGN KEY (blocker_id) REFERENCES issues(id) ON DELETE CASCADE
				);`,
				`INSERT INTO issue_dependencies SELECT * FROM _deps_backup;`,

				`CREATE TABLE issue_notes (
					id TEXT PRIMARY KEY,
					issue_id INTEGER NOT NULL,
					body TEXT NOT NULL,
					created_at TEXT NOT NULL,
					FOREIGN KEY (issue_id) REFERENCES issues(id) ON DELETE CASCADE
				);`,
				`INSERT INTO issue_notes SELECT * FROM _notes_backup;`,

				// Clean up backups
				`DROP TABLE _issues_backup;`,
				`DROP TABLE _deps_backup;`,
				`DROP TABLE _notes_backup;`,

				// Recreate indexes
				`CREATE UNIQUE INDEX idx_issues_public_id ON issues(public_id);`,
				`CREATE UNIQUE INDEX idx_issues_legacy_id ON issues(legacy_id) WHERE legacy_id IS NOT NULL;`,
				`CREATE INDEX idx_issues_status ON issues(status);`,
				`CREATE INDEX idx_issues_parent_id ON issues(parent_id);`,
				`CREATE INDEX idx_issue_dependencies_blocker_id ON issue_dependencies(blocker_id);`,
				`CREATE INDEX idx_issue_notes_issue_id ON issue_notes(issue_id);`,
			}
			for _, stmt := range statements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("migration 3: %w", err)
				}
			}
			return nil
		},
	},
	{
		version:     4,
		description: "add flush history tables",
		applied: func(ctx context.Context, tx *sql.Tx) (bool, error) {
			return tableExists(ctx, tx, "flush_history"), nil
		},
		apply: func(ctx context.Context, tx *sql.Tx) error {
			statements := []string{
				`CREATE TABLE flush_history (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					summary TEXT NOT NULL DEFAULT '',
					flushed_at TEXT NOT NULL
				);`,
				`CREATE TABLE flush_history_items (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					flush_id INTEGER NOT NULL,
					public_id TEXT NOT NULL,
					type TEXT NOT NULL,
					title TEXT NOT NULL,
					priority TEXT NOT NULL,
					parent_public_id TEXT,
					close_reason TEXT NOT NULL DEFAULT '',
					FOREIGN KEY (flush_id) REFERENCES flush_history(id) ON DELETE CASCADE
				);`,
				`CREATE INDEX idx_flush_history_items_flush_id ON flush_history_items(flush_id);`,
			}
			for _, stmt := range statements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("migration 4: %w", err)
				}
			}
			return nil
		},
	},
	{
		version:     5,
		description: "remember the highest child suffix ever issued",
		applied:     issuesTableContains("last_child_suffix"),
		apply: func(ctx context.Context, tx *sql.Tx) error {
			statements := []string{
				`ALTER TABLE issues ADD COLUMN last_child_suffix INTEGER NOT NULL DEFAULT 0;`,
				`UPDATE issues SET last_child_suffix = COALESCE((
					SELECT MAX(CAST(substr(c.public_id, length(rtrim(c.public_id, '0123456789')) + 1) AS INTEGER))
					FROM issues c
					WHERE c.parent_id = issues.id
				), 0);`,
			}
			for _, stmt := range statements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("migration 5: %w", err)
				}
			}
			return nil
		},
	},
	{
		version:     6,
		description: "protect assigned issue IDs from older binaries",
		apply: func(ctx context.Context, tx *sql.Tx) error {
			// Repeatable. Rebuilding the issues table drops its triggers, so a
			// later step that does so must create them again.
			const abort = ` BEGIN SELECT RAISE(ABORT, 'this database needs a newer ait: this version would change or reuse existing issue IDs, so the command was stopped. Run "ait self-update" or install the current release, then retry'); END;`
			const suffix = `CAST(substr(NEW.public_id, length(rtrim(NEW.public_id, '0123456789')) + 1) AS INTEGER)`
			statements := []string{
				// An older binary may have added children since step 5.
				`UPDATE issues SET last_child_suffix = MAX(last_child_suffix, COALESCE((
					SELECT MAX(CAST(substr(c.public_id, length(rtrim(c.public_id, '0123456789')) + 1) AS INTEGER))
					FROM issues c
					WHERE c.parent_id = issues.id
				), 0));`,
				`CREATE TRIGGER IF NOT EXISTS issue_id_permanent BEFORE UPDATE OF public_id ON issues
				 WHEN OLD.public_id != '' AND NEW.public_id IS NOT OLD.public_id` + abort,
				`CREATE TRIGGER IF NOT EXISTS issue_id_not_reissued BEFORE UPDATE OF public_id ON issues
				 WHEN COALESCE(OLD.public_id, '') = ''
				  AND ` + suffix + ` <= (SELECT last_child_suffix FROM issues WHERE id = NEW.parent_id)` + abort,
				`CREATE TRIGGER IF NOT EXISTS issue_id_counted AFTER UPDATE OF public_id ON issues
				 WHEN NEW.public_id != '' AND NEW.parent_id IS NOT NULL
				 BEGIN
					UPDATE issues SET last_child_suffix = MAX(last_child_suffix, ` + suffix + `) WHERE id = NEW.parent_id;
				 END;`,
				`CREATE TRIGGER IF NOT EXISTS project_prefix_guarded BEFORE UPDATE OF prefix ON project_config
				 WHEN NEW.prefix IS NOT OLD.prefix` + abort,
				reserveLegacyUpgradeTable,
			}
			for _, stmt := range statements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("migration 6: %w", err)
				}
			}
			return nil
		},
	},
}

// reserveLegacyUpgradeTable occupies the name older binaries create first when
// converting a legacy database. One that waited for the lock while a newer
// binary converted it then fails instead of converting twice, which loses IDs.
const reserveLegacyUpgradeTable = `CREATE VIEW IF NOT EXISTS issues_v2 AS SELECT 'reserved: already upgraded' AS note;`

func latestSchemaVersion() int {
	return migrations[len(migrations)-1].version
}

// issuesTableContains probes the stored CREATE TABLE text of issues, which
// SQLite keeps current across ALTER TABLE.
func issuesTableContains(fragment string) func(context.Context, *sql.Tx) (bool, error) {
	return func(ctx context.Context, tx *sql.Tx) (bool, error) {
		var found bool
		err := tx.QueryRowContext(ctx,
			`SELECT instr(sql, ?) > 0 FROM sqlite_master WHERE type = 'table' AND name = 'issues'`, fragment,
		).Scan(&found)
		return found, err
	}
}

// currentSchemaVersion returns the version recorded in schema_version,
// or 0 if the table does not exist or has no row yet. A version this binary
// does not know is an error, so no caller can go on to touch the database.
func currentSchemaVersion(ctx context.Context, db querier) (int, error) {
	if !tableExists(ctx, db, "schema_version") {
		// If the issues table already exists, this is a pre-migration
		// database that is already at the baseline schema (version 1).
		if tableExists(ctx, db, "issues") {
			return 1, nil
		}
		return 0, nil
	}
	var version int
	err := db.QueryRowContext(ctx, `SELECT version FROM schema_version WHERE id = 1`).Scan(&version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	if latest := latestSchemaVersion(); version > latest {
		return 0, &CLIError{
			Code: "schema_too_new",
			Message: fmt.Sprintf("this database has schema version %d, but this ait only understands up to %d; nothing was changed. "+
				"Run 'ait self-update' or install the current release, then retry", version, latest),
			ExitCode: 1,
		}
	}
	return version, nil
}

func setSchemaVersion(ctx context.Context, tx *sql.Tx, version int) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO schema_version (id, version, updated_at)
		 VALUES (1, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET version = excluded.version, updated_at = excluded.updated_at`,
		version, NowUTC(),
	)
	return err
}

// runMigrations applies all pending migrations in order, each in its own
// transaction together with the version it reaches.
func runMigrations(ctx context.Context, db *sql.DB) error {
	// Ensure the schema_version table exists before anything else.
	if _, err := db.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_version (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			version INTEGER NOT NULL,
			updated_at TEXT NOT NULL
		);`,
	); err != nil {
		return err
	}

	current, err := currentSchemaVersion(ctx, db)
	if err != nil {
		return err
	}

	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		if err := runMigration(ctx, db, m); err != nil {
			return fmt.Errorf("migration %d (%s): %w", m.version, m.description, err)
		}
	}
	return nil
}

func runMigration(ctx context.Context, db *sql.DB, m migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Another process may have taken this step while we waited for the lock.
	current, err := currentSchemaVersion(ctx, tx)
	if err != nil {
		return err
	}
	if current >= m.version {
		return nil
	}

	done := false
	if m.applied != nil {
		if done, err = m.applied(ctx, tx); err != nil {
			return err
		}
	}
	if !done {
		if err := m.apply(ctx, tx); err != nil {
			return err
		}
	}
	if err := setSchemaVersion(ctx, tx, m.version); err != nil {
		return err
	}
	return tx.Commit()
}
