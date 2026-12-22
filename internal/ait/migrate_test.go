package ait

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// partlyMigrated commits the first `steps` migrations of a file database whose
// recorded version is `recorded` (0 for none), then adds one epic with
// children .1 and .3.
func partlyMigrated(t *testing.T, steps, recorded int) string {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ait.db")
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`CREATE TABLE schema_version (id INTEGER PRIMARY KEY CHECK (id = 1), version INTEGER NOT NULL, updated_at TEXT NOT NULL)`)
	if recorded > 0 {
		exec(`INSERT INTO schema_version VALUES (1, ?, '2026-01-01T00:00:00Z')`, recorded)
	}
	for _, m := range migrations[:steps] {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.apply(ctx, tx); err != nil {
			t.Fatalf("step %d: %v", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO project_config VALUES (1, 'demo', '2026-01-01T00:00:00Z')`)
	for i, row := range []struct {
		publicID, issueType string
		parent              any
	}{{"demo-UkLWZ", "epic", nil}, {"demo-UkLWZ.1", "task", 1}, {"demo-UkLWZ.3", "task", 1}} {
		// Later children get earlier timestamps.
		at := fmt.Sprintf("2026-01-01T00:00:%02dZ", 30-i)
		exec(`INSERT INTO issues (public_id, type, title, status, parent_id, created_at, updated_at) VALUES (?, ?, ?, 'open', ?, ?, ?)`,
			row.publicID, row.issueType, row.publicID, row.parent, at, at)
	}
	exec(`INSERT INTO issue_notes VALUES ('n1', 2, 'kept', '2026-01-01T00:00:00Z')`)
	exec(`INSERT INTO issue_dependencies VALUES (2, 3, '2026-01-01T00:00:00Z')`)
	return dbPath
}

func TestOpenResumesInterruptedUpgrade(t *testing.T) {
	ctx := context.Background()
	for steps := 1; steps <= len(migrations); steps++ {
		for recorded := 0; recorded <= steps; recorded++ {
			t.Run(fmt.Sprintf("%d applied, %d recorded", steps, recorded), func(t *testing.T) {
				dbPath := partlyMigrated(t, steps, recorded)
				for range 2 {
					a, err := Open(ctx, dbPath)
					if err != nil {
						t.Fatalf("Open: %v", err)
					}
					defer a.Close()

					var version, intact, claims, linked int
					if err := a.db.QueryRowContext(ctx, `SELECT
						(SELECT version FROM schema_version),
						(SELECT COUNT(*) FROM issues WHERE public_id = title),
						(SELECT COUNT(*) FROM issues WHERE claimed_by IS NULL AND claimed_at IS NULL),
						(SELECT COUNT(*) FROM issue_notes) + (SELECT COUNT(*) FROM issue_dependencies)`,
					).Scan(&version, &intact, &claims, &linked); err != nil {
						t.Fatal(err)
					}
					if version != len(migrations) || intact != 3 || claims != 3 || linked != 2 {
						t.Fatalf("version=%d intact=%d claims=%d linked=%d", version, intact, claims, linked)
					}
					if _, err := a.db.ExecContext(ctx, `SELECT 1 FROM flush_history_items`); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

func TestUpgradeRemembersHighestExistingSuffix(t *testing.T) {
	ctx := context.Background()
	a, err := Open(ctx, partlyMigrated(t, 4, 4))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	if _, err := a.deleteIssueTree(ctx, 3, false); err != nil {
		t.Fatal(err)
	}
	id, err := a.insertIssue(ctx, "demo", "task", "next", "", "P2", int64(1))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := a.fetchIssueRefByInternalID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if ref.ID != "demo-UkLWZ.4" {
		t.Fatalf("next child is %s, want demo-UkLWZ.4", ref.ID)
	}
}

func TestOpenNumbersOnlyIssuesWithoutID(t *testing.T) {
	ctx := context.Background()
	dbPath := partlyMigrated(t, 4, 4)
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO issues (public_id, type, title, status, parent_id, created_at, updated_at) VALUES
		(NULL, 'task', 'demo-UkLWZ.4', 'open', 1, '2020-01-01T00:00:00Z', ''),
		(NULL, 'task', 'demo-UkLWZ.4.1', 'open', 4, '2019-01-01T00:00:00Z', ''),
		(NULL, 'task', 'demo-UkLWZ.5', 'open', 1, '2021-01-01T00:00:00Z', '')`); err != nil {
		t.Fatal(err)
	}

	a, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	var wrong int
	if err := a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues WHERE public_id IS NOT title`).Scan(&wrong); err != nil {
		t.Fatal(err)
	}
	if wrong != 0 {
		t.Fatalf("%d issues did not get the id their title names", wrong)
	}
}
