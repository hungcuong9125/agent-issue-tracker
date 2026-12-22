package ait

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The dumps in testdata were written by real fork builds: schema 5 by commit
// d4bc9a5, schema 6 by e16b898. They hold nested children, deleted middle,
// highest and only children, notes, dependencies, claims, a re-keyed prefix,
// and closed, cancelled and flushed trees.

func loadForkDB(t *testing.T, version int, extra ...string) string {
	t.Helper()
	dump, err := os.ReadFile(fmt.Sprintf("testdata/fork_schema_%d.sql", version))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ait.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range append([]string{string(dump)}, extra...) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// dumpQuery renders every row of a query, one line each.
func dumpQuery(t *testing.T, path, query string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "%v\n", values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func dumpData(t *testing.T, path string) string {
	t.Helper()
	var out strings.Builder
	for _, query := range []string{
		`SELECT id, legacy_id, public_id, type, title, description, status, parent_id, priority,
			created_at, updated_at, closed_at, claimed_by, claimed_at FROM issues ORDER BY id`,
		`SELECT * FROM issue_dependencies ORDER BY blocked_id, blocker_id`,
		`SELECT * FROM issue_notes ORDER BY id`,
		`SELECT * FROM project_config`,
		`SELECT * FROM flush_history ORDER BY id`,
		`SELECT * FROM flush_history_items ORDER BY id`,
	} {
		out.WriteString(dumpQuery(t, path, query) + "--\n")
	}
	return out.String()
}

func dumpSchema(t *testing.T, path string) string {
	t.Helper()
	return dumpQuery(t, path, `SELECT type, name, sql FROM sqlite_master ORDER BY type, name`) +
		dumpQuery(t, path, `SELECT version FROM schema_version`)
}

func openAndClose(path string) error {
	app, err := Open(context.Background(), path)
	if err != nil {
		return err
	}
	return app.Close()
}

// pretendUpstreamOpened leaves what v1.20.4 makes of a fork database: it runs
// only the migrations above the fork's version, then records version 7.
func pretendUpstreamOpened(version int) string {
	statements := `ALTER TABLE issues ADD COLUMN last_child_number INTEGER NOT NULL DEFAULT 0;
		UPDATE schema_version SET version = 7;`
	if version == 5 {
		statements = `CREATE TABLE issue_aliases (
					public_id TEXT PRIMARY KEY,
					issue_id INTEGER NOT NULL,
					created_at TEXT NOT NULL,
					FOREIGN KEY (issue_id) REFERENCES issues(id) ON DELETE CASCADE
				);
				CREATE INDEX idx_issue_aliases_issue_id ON issue_aliases(issue_id);` + statements
	}
	return statements
}

func TestForkSchemaBecomesUpstreamSchema(t *testing.T) {
	fresh := filepath.Join(t.TempDir(), "fresh.db")
	if err := openAndClose(fresh); err != nil {
		t.Fatal(err)
	}
	wantSchema := dumpSchema(t, fresh)

	for _, version := range []int{5, 6} {
		for name, extra := range map[string][]string{
			"as the fork left it":          nil,
			"after v1.20.4 opened it once": {pretendUpstreamOpened(version)},
		} {
			t.Run(fmt.Sprintf("schema %d %s", version, name), func(t *testing.T) {
				path := loadForkDB(t, version, extra...)
				before := dumpData(t, path)
				issued := dumpQuery(t, path, `SELECT id, last_child_suffix FROM issues ORDER BY id`)

				if err := openAndClose(path); err != nil {
					t.Fatal(err)
				}
				if after := dumpData(t, path); after != before {
					t.Errorf("stored data changed:\n%s\nwant:\n%s", after, before)
				}
				if got := dumpSchema(t, path); got != wantSchema {
					t.Errorf("schema differs from migrations 1 to 7:\n%s\nwant:\n%s", got, wantSchema)
				}
				if got := dumpQuery(t, path, `SELECT id, last_child_number FROM issues ORDER BY id`); got != issued {
					t.Errorf("highest issued child numbers = %s, want %s", got, issued)
				}
			})
		}
	}
}

// The next child after conversion must take a number that neither the fork's
// counter nor upstream's has handed out, whether or not a child is left to show it.
func TestForkSchemaDeletedChildNumberIsNotReissued(t *testing.T) {
	// Upstream can create children only in a schema 5 database; in schema 6 it
	// lacks issue_aliases. Here it created "Epic one".6 and .7 and deleted both.
	upstreamAhead := []string{pretendUpstreamOpened(5), `UPDATE issues SET last_child_number = 7 WHERE title = 'Epic one'`}
	// "Has one child" then has no child left, and had numbers 1 and 2.
	lastChildDeleted := `DELETE FROM issues WHERE title = 'After re-key'`

	for _, tc := range []struct {
		name    string
		version int
		extra   []string
		parent  string
		want    string
	}{
		{"highest child deleted", 6, nil, "Epic one", ".7"},
		{"upstream counter ahead", 5, upstreamAhead, "Epic one", ".8"},
		{"fork counter ahead of upstream's", 5, upstreamAhead, "Has one child", ".3"},
		{"every child deleted, schema 5", 5, []string{lastChildDeleted}, "Has one child", ".3"},
		{"every child deleted, schema 6", 6, []string{lastChildDeleted}, "Has one child", ".3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, err := Open(context.Background(), loadForkDB(t, tc.version, tc.extra...))
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()

			publicID := func(title string) (id string) {
				t.Helper()
				if err := app.db.QueryRow(`SELECT public_id FROM issues WHERE title = ?`, title).Scan(&id); err != nil {
					t.Fatal(err)
				}
				return id
			}
			parent := publicID(tc.parent)
			if err := app.Run(context.Background(), []string{"create", "--title", "Newcomer", "--parent", parent}); err != nil {
				t.Fatal(err)
			}
			if got := publicID("Newcomer"); got != parent+tc.want {
				t.Fatalf("new child got %s, want %s", got, parent+tc.want)
			}
		})
	}
}

func TestForkSchemaFailedConversionLeavesDatabaseAsItWas(t *testing.T) {
	// An index on the column makes its removal, the last schema change, fail.
	path := loadForkDB(t, 6, `CREATE INDEX blocks_drop ON issues(last_child_suffix)`)
	data, schema := dumpData(t, path), dumpSchema(t, path)

	if err := openAndClose(path); err == nil {
		t.Fatal("expected the conversion to fail")
	}
	if dumpData(t, path) != data || dumpSchema(t, path) != schema {
		t.Fatal("a failed conversion changed the database")
	}
}

func TestForkSchemaConcurrentOpens(t *testing.T) {
	path := loadForkDB(t, 6)
	before := dumpData(t, path)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range cap(errs) {
		wg.Go(func() { errs <- openAndClose(path) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if dumpData(t, path) != before {
		t.Fatal("stored data changed")
	}
	if schema := dumpSchema(t, path); strings.Contains(schema, "last_child_suffix") || strings.Contains(schema, "TRIGGER") {
		t.Fatalf("fork schema left behind:\n%s", schema)
	}
}
