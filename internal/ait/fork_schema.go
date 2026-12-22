package ait

import (
	"context"
	"database/sql"
	"fmt"
)

// The fork once shipped its own migrations 5 and 6, which are not upstream's:
// a last_child_suffix column, then triggers and a view. convertForkSchema turns
// such a database into the one upstream's migrations 1 to 7 produce. It is not a
// numbered migration, so it can never collide with one upstream adds.

// forkSchemaSteps pairs each upstream migration the fork's numbering hid with a
// column only that migration creates.
var forkSchemaSteps = map[int]struct{ table, column string }{
	5: {"issues", "shown_at"},
	6: {"issue_aliases", "public_id"},
	7: {"issues", "last_child_number"},
}

// convertForkSchema goes by the fork's column, never by the version: an
// upstream binary that opened such a database has already recorded version 7
// there without creating the tables that version stands for.
func convertForkSchema(ctx context.Context, db *sql.DB) error {
	if found, err := columnExists(ctx, db, "issues", "last_child_suffix"); err != nil || !found {
		return err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Take the write lock before looking again: another process may have
	// converted the database in the meantime.
	if _, err := tx.ExecContext(ctx, `UPDATE schema_version SET updated_at = updated_at WHERE id = 1`); err != nil {
		return err
	}
	if found, err := columnExists(ctx, tx, "issues", "last_child_suffix"); err != nil || !found {
		return err
	}

	// The triggers refuse the ID changes behind update --parent and
	// init --prefix, and they and the view would block dropping the column.
	for _, stmt := range []string{
		`DROP TRIGGER IF EXISTS issue_id_permanent`,
		`DROP TRIGGER IF EXISTS issue_id_not_reissued`,
		`DROP TRIGGER IF EXISTS issue_id_counted`,
		`DROP TRIGGER IF EXISTS project_prefix_guarded`,
		`DROP VIEW IF EXISTS issues_v2`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}

	// An upstream binary may already have added last_child_number. Fold it into
	// the fork's column and add it again below, so the columns end in upstream's
	// order: upstream has rebuilt issues with a positional SELECT * before.
	if found, err := columnExists(ctx, tx, "issues", "last_child_number"); err != nil {
		return err
	} else if found {
		for _, stmt := range []string{
			`UPDATE issues SET last_child_suffix = MAX(last_child_suffix, last_child_number)`,
			`ALTER TABLE issues DROP COLUMN last_child_number`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
	}

	latest := 0
	for _, m := range migrations {
		step, ok := forkSchemaSteps[m.version]
		if !ok {
			continue
		}
		latest = m.version
		if done, err := columnExists(ctx, tx, step.table, step.column); err != nil {
			return err
		} else if done {
			continue
		}
		if err := m.apply(ctx, tx); err != nil {
			return err
		}
	}

	for _, stmt := range []string{
		`UPDATE issues SET last_child_number = last_child_suffix`,
		`ALTER TABLE issues DROP COLUMN last_child_suffix`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE schema_version SET version = MAX(version, ?), updated_at = ? WHERE id = 1`, latest, NowUTC(),
	); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func columnExists(ctx context.Context, db interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, table, column string) (bool, error) {
	var found bool
	err := db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = ?)`, table, column,
	).Scan(&found)
	return found, err
}
