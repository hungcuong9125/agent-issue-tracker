package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohnotnow/agent-issue-tracker/internal/ait"
)

const runAsCLI = "AIT_TEST_RUN_AS_CLI"

// TestMain lets the test binary stand in for ait, so tests can use real
// separate processes without building a second binary.
func TestMain(m *testing.M) {
	if os.Getenv(runAsCLI) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runProcesses starts one ait process per argument list, all at once, and
// returns the stdout of each. Any failing process fails the test.
func runProcesses(t *testing.T, dbPath string, commands [][]string) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}
	cmds := make([]*exec.Cmd, len(commands))
	stdout := make([]bytes.Buffer, len(commands))
	stderr := make([]bytes.Buffer, len(commands))
	for i, args := range commands {
		cmds[i] = exec.Command(exe, append([]string{"--db", dbPath}, args...)...)
		cmds[i].Env = append(os.Environ(), runAsCLI+"=1")
		cmds[i].Stdout = &stdout[i]
		cmds[i].Stderr = &stderr[i]
	}
	for i, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			t.Fatalf("start %v: %v", commands[i], err)
		}
	}
	out := make([]string, len(cmds))
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("ait %v: %v: %s", commands[i], err, stderr[i].String())
		}
		out[i] = stdout[i].String()
	}
	if t.Failed() {
		t.FailNow()
	}
	return out
}

func openFile(t *testing.T, dbPath string) *ait.App {
	t.Helper()
	a, err := ait.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// titleOf returns the title an ID resolves to, or "" when it resolves to none.
func titleOf(t *testing.T, a *ait.App, id string) string {
	t.Helper()
	var runErr error
	out := captureStdout(t, func() { runErr = a.Run(context.Background(), []string{"show", id}) })
	if runErr != nil {
		var cliErr *ait.CLIError
		if errors.As(runErr, &cliErr) && cliErr.Code == "not_found" {
			return ""
		}
		t.Fatalf("show %s: %v", id, runErr)
	}
	var shown ait.ShowResponse
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("decode show %s: %v", id, err)
	}
	return shown.Issue.Title
}

func TestDeletingAChildLeavesSiblingIDsAlone(t *testing.T) {
	a, _, dbPath := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	ids := map[string]string{}
	for _, title := range []string{"A", "B", "C", "D"} {
		ids[title] = createIssue(t, a, "--title", title, "--parent", epic)
	}
	runJSONCommand[map[string]any](t, a, []string{"delete", ids["B"], "--force"}, nil)

	reopened := openFile(t, dbPath)
	var closed ait.IssueRef
	runJSONCommand(t, reopened, []string{"close", ids["C"]}, &closed)
	if closed.Title != "C" {
		t.Fatalf("close %s closed %q, want C", ids["C"], closed.Title)
	}
	for title, want := range map[string]string{"A": "A", "B": "", "C": "C", "D": "D"} {
		if got := titleOf(t, reopened, ids[title]); got != want {
			t.Errorf("%s (created as %s) resolves to %q, want %q", ids[title], title, got, want)
		}
	}
}

func TestDeletedHighestChildSuffixIsNotReissued(t *testing.T) {
	a, _, dbPath := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	createIssue(t, a, "--title", "A", "--parent", epic)
	last := createIssue(t, a, "--title", "B", "--parent", epic)
	runJSONCommand[map[string]any](t, a, []string{"delete", last, "--force"}, nil)

	reopened := openFile(t, dbPath)
	if got := createIssue(t, reopened, "--title", "C", "--parent", epic); got != epic+".3" {
		t.Fatalf("new child got %s after %s was deleted, want %s.3", got, last, epic)
	}
	if got := titleOf(t, reopened, last); got != "" {
		t.Fatalf("deleted id %s now resolves to %q", last, got)
	}
}

// TestPrintedIDsNeverChangeMeaning drives random command sequences and checks,
// after every step, each ID ever printed against an independent record of it.
func TestPrintedIDsNeverChangeMeaning(t *testing.T) {
	type issue struct {
		id, title, kind string
		parent          *issue
		dead            bool
	}
	for seed := int64(1); seed <= 4; seed++ {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			a, _, dbPath := fileApp(t)
			prefix := "aud"
			var issues []*issue
			meaning := map[string]*issue{}

			alive := func() []*issue {
				var out []*issue
				for _, i := range issues {
					if !i.dead {
						out = append(out, i)
					}
				}
				return out
			}
			for step := 0; step < 60; step++ {
				live := alive()
				op := rng.Intn(10)
				action := "create"
				switch {
				case op < 5 || len(live) == 0:
					made := &issue{title: fmt.Sprintf("t%d", step), kind: "epic"}
					args := []string{"--title", made.title}
					if len(live) > 0 && rng.Intn(6) > 0 {
						made.parent, made.kind = live[rng.Intn(len(live))], "task"
						args = append(args, "--parent", made.parent.id)
					}
					made.id = createIssue(t, a, append(args, "--type", made.kind)...)
					if old := meaning[made.id]; old != nil {
						t.Fatalf("step %d: %s issued to %s, already meant %s", step, made.id, made.title, old.title)
					}
					issues = append(issues, made)
					meaning[made.id] = made
				case op < 7:
					victim := live[rng.Intn(len(live))]
					action = "delete " + victim.id
					runJSONCommand[map[string]any](t, a, []string{"delete", victim.id, "--force", "--cascade"}, nil)
					for _, i := range issues {
						for p := i; p != nil; p = p.parent {
							if p == victim {
								i.dead = true
							}
						}
					}
				case op < 8:
					target := live[rng.Intn(len(live))]
					action = "close and flush " + target.id
					runJSONCommand[map[string]any](t, a, []string{"close", target.id, "--cascade"}, nil)
					var flushed ait.FlushResult
					runJSONCommand(t, a, []string{"flush"}, &flushed)
					for _, ref := range flushed.Flushed {
						meaning[ref.ID].dead = true
					}
				case op < 9:
					next := map[string]string{"aud": "other-name", "other-name": "aud"}[prefix]
					action = "init --prefix " + next
					runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", next}, nil)
					for _, i := range live {
						i.id = next + strings.TrimPrefix(i.id, prefix)
						meaning[i.id] = i
					}
					prefix = next
				default:
					action = "reopen"
				}
				a.Close()
				a = openFile(t, dbPath)

				for id, i := range meaning {
					want := ""
					if !i.dead && i.id == id {
						want = i.title
					}
					if got := titleOf(t, a, id); got != want {
						t.Fatalf("step %d (%s): %s resolves to %q, want %q", step, action, id, got, want)
					}
				}
			}
		})
	}
}

func TestSiblingTimestampsOutOfOrderStillOpen(t *testing.T) {
	a, raw, dbPath := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	first := createIssue(t, a, "--title", "A", "--parent", epic)
	second := createIssue(t, a, "--title", "B", "--parent", epic)
	rawExec(t, raw, `UPDATE issues SET created_at = '2020-01-01T00:00:00Z' WHERE public_id = ?`, second)

	reopened := openFile(t, dbPath)
	if got := titleOf(t, reopened, first) + titleOf(t, reopened, second); got != "AB" {
		t.Fatalf("ids moved: %s and %s resolve to %q", first, second, got)
	}
	if got := createIssue(t, reopened, "--title", "C", "--parent", epic); got != epic+".3" {
		t.Fatalf("next child is %s, want %s.3", got, epic)
	}
}

// TestRekeyKeepsSuffixPaths covers gaps, depth, and the siblings under two
// prefixes that a create racing an old binary's re-key could leave behind.
func TestRekeyKeepsSuffixPaths(t *testing.T) {
	a, raw, dbPath := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	gone := createIssue(t, a, "--title", "A", "--parent", epic)
	second := createIssue(t, a, "--title", "B", "--parent", epic)
	grandchild := createIssue(t, a, "--title", "B1", "--parent", second)
	third := createIssue(t, a, "--title", "C", "--parent", epic)
	runJSONCommand[map[string]any](t, a, []string{"delete", gone, "--force"}, nil)

	runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", "new"}, nil)
	for id, want := range map[string]string{epic: "E", second: "B", grandchild: "B1", third: "C"} {
		moved := "new" + strings.TrimPrefix(id, "aud")
		if got := titleOf(t, a, moved); got != want {
			t.Errorf("%s became %s, which resolves to %q, want %q", id, moved, got, want)
		}
	}

	downgradeToV4(t, raw)
	rawExec(t, raw, `UPDATE issues SET public_id = ? WHERE title = 'B'`, "old"+strings.TrimPrefix(third, "aud"))
	a = openFile(t, dbPath)
	runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", "last"}, nil)
	if n := rawCount(t, raw, `SELECT COUNT(DISTINCT public_id) FROM issues WHERE public_id LIKE 'last-%'`); n != 4 {
		t.Fatalf("%d of 4 issues have their own id under the new prefix", n)
	}
}

func TestParallelProcessesCreateDistinctChildren(t *testing.T) {
	a, raw, dbPath := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	const rounds, width = 4, 6
	seen := map[string]string{}
	for round := 0; round < rounds; round++ {
		commands := make([][]string, width)
		for i := range commands {
			commands[i] = []string{"create", "--title", fmt.Sprintf("r%d-%d", round, i), "--parent", epic}
		}
		for i, out := range runProcesses(t, dbPath, commands) {
			var ref ait.IssueRef
			if err := json.Unmarshal([]byte(out), &ref); err != nil {
				t.Fatalf("decode %q: %v", out, err)
			}
			if other, dup := seen[ref.ID]; dup {
				t.Fatalf("%s was given to both %s and %s", ref.ID, other, commands[i][2])
			}
			seen[ref.ID] = commands[i][2]
		}
	}
	for id, title := range seen {
		if got := titleOf(t, a, id); got != title {
			t.Errorf("%s was printed for %s but resolves to %q", id, title, got)
		}
	}
	if n := rawCount(t, raw, `SELECT COUNT(*) FROM issues WHERE parent_id IS NOT NULL`); n != rounds*width {
		t.Fatalf("%d children stored, want %d", n, rounds*width)
	}
}

// legacyDatabase creates a file database with the original TEXT ids.
func legacyDatabase(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, stmt := range []string{
		// Switching to WAL can itself report a lock; that is not under test.
		`PRAGMA journal_mode = WAL`,
		`CREATE TABLE issues (id TEXT PRIMARY KEY, type TEXT NOT NULL, title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, parent_id TEXT NULL,
			priority TEXT NOT NULL DEFAULT 'P2', created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
			closed_at TEXT NULL)`,
		`CREATE TABLE issue_dependencies (blocked_id TEXT NOT NULL, blocker_id TEXT NOT NULL,
			created_at TEXT NOT NULL, PRIMARY KEY (blocked_id, blocker_id))`,
		`CREATE TABLE issue_notes (id TEXT PRIMARY KEY, issue_id TEXT NOT NULL, body TEXT NOT NULL,
			created_at TEXT NOT NULL)`,
		`INSERT INTO issues (id, type, title, status, parent_id, created_at, updated_at) VALUES
			('old-epic', 'epic', 'E', 'open', NULL, '2026-03-01T10:00:00Z', '2026-03-01T10:00:00Z'),
			('old-b', 'task', 'B', 'open', 'old-epic', '2026-03-01T10:02:00Z', '2026-03-01T10:02:00Z'),
			('old-a', 'task', 'A', 'open', 'old-epic', '2026-03-01T10:01:00Z', '2026-03-01T10:01:00Z')`,
	} {
		rawExec(t, raw, stmt)
	}
	return dbPath
}

// downgradeToV4 turns a database back into what v1.15.0 left behind.
func downgradeToV4(t *testing.T, raw *sql.DB) {
	t.Helper()
	version := rawCount(t, raw, `SELECT version FROM schema_version`)
	if version > 5 {
		for _, stmt := range []string{
			`DROP TRIGGER issue_id_permanent`, `DROP TRIGGER issue_id_not_reissued`, `DROP TRIGGER issue_id_counted`,
			`DROP TRIGGER project_prefix_guarded`, `DROP VIEW issues_v2`,
		} {
			rawExec(t, raw, stmt)
		}
	}
	if version > 4 {
		rawExec(t, raw, `ALTER TABLE issues DROP COLUMN last_child_suffix`)
		rawExec(t, raw, `UPDATE schema_version SET version = 4`)
	}
}

// TestUpgradeCountsNestedChildren upgrades a version 4 database holding a deep
// tree under a prefix that ends in digits, made by this build and, when given,
// by real old ones.
func TestUpgradeCountsNestedChildren(t *testing.T) {
	for _, exe := range append([]string{""}, filepath.SplitList(os.Getenv("AIT_OLD_BUILDS"))...) {
		t.Run("made by "+filepath.Base(exe), func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "ait.db")
			run := func(args ...string) string {
				t.Helper()
				out, stderr, ok := runBuild(t, exe, dbPath, args...)
				if !ok {
					t.Fatalf("%v: %s", args, stderr)
				}
				return out
			}
			run("init", "--prefix", "proj2024")
			children := map[string]int{} // every issue, with its number of children
			create := func(parent, kind string) string {
				t.Helper()
				args := []string{"create", "--title", fmt.Sprintf("t%d", len(children)), "--type", kind}
				if parent != "" {
					args = append(args, "--parent", parent)
				}
				var ref ait.IssueRef
				if err := json.Unmarshal([]byte(run(args...)), &ref); err != nil {
					t.Fatal(err)
				}
				if parent != "" {
					children[parent]++
					if want := fmt.Sprintf("%s.%d", parent, children[parent]); ref.ID != want {
						t.Fatalf("setup: created %s, want %s", ref.ID, want)
					}
				}
				children[ref.ID] = 0
				return ref.ID
			}
			root := create("", "initiative")
			// Different numbers at each level, so reading the wrong one shows.
			create(root, "epic")
			create(root, "epic")
			create(root, "epic")
			epic := create(root, "epic")
			var task string
			for range 11 {
				task = create(epic, "task")
			}
			sub := create(task, "task")
			create(sub, "task")
			create(sub, "task")
			create(task, "task")
			create(epic, "task")

			raw, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			downgradeToV4(t, raw)

			a := openFile(t, dbPath)
			// Deleted after the upgrade, so these numbers are known only as counted.
			for _, last := range []string{sub + ".2", task + ".2", epic + ".12"} {
				runJSONCommand[map[string]any](t, a, []string{"delete", last, "--force"}, nil)
				delete(children, last)
			}
			for parent, count := range children {
				if parent == root {
					continue
				}
				if got, want := createIssue(t, a, "--title", "next", "--parent", parent), fmt.Sprintf("%s.%d", parent, count+1); got != want {
					t.Errorf("next child is %s, want %s", got, want)
				}
			}
			if got := createIssue(t, a, "--title", "next", "--type", "epic", "--parent", root); got != root+".5" {
				t.Errorf("next child is %s, want %s.5", got, root)
			}
		})
	}
}

func TestParallelProcessesUpgradeOnce(t *testing.T) {
	commands := make([][]string, 8)
	for i := range commands {
		commands[i] = []string{"list", "--all"}
	}

	t.Run("version 4", func(t *testing.T) {
		a, raw, dbPath := fileApp(t)
		epic := createIssue(t, a, "--title", "E", "--type", "epic")
		child := createIssue(t, a, "--title", "A", "--parent", epic)
		a.Close()
		downgradeToV4(t, raw)
		runProcesses(t, dbPath, commands)
		if got := titleOf(t, openFile(t, dbPath), child); got != "A" {
			t.Fatalf("%s resolves to %q after the upgrade, want A", child, got)
		}
	})

	t.Run("legacy text ids", func(t *testing.T) {
		dbPath := legacyDatabase(t)
		runProcesses(t, dbPath, commands)
		a := openFile(t, dbPath)
		for legacyID, title := range map[string]string{"old-epic": "E", "old-a": "A", "old-b": "B"} {
			if got := titleOf(t, a, legacyID); got != title {
				t.Errorf("%s resolves to %q, want %q", legacyID, got, title)
			}
		}
		var shown ait.ShowResponse
		runJSONCommand(t, a, []string{"show", "old-epic"}, &shown)
		for i, want := range []string{"A", "B"} {
			id := fmt.Sprintf("%s.%d", shown.Issue.ID, i+1)
			if got := titleOf(t, a, id); got != want {
				t.Errorf("%s resolves to %q, want %q", id, got, want)
			}
		}
	})
}

// scriptEditor makes $EDITOR a shell script; the edited file is its "$1".
func scriptEditor(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "editor.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", path)
}

func TestHumanUpdateWithoutEditsChangesNothing(t *testing.T) {
	// The help is read from the editor itself, so quoting it tracks its wording.
	helpPath := filepath.Join(t.TempDir(), "help")
	a, raw, _ := fileApp(t)
	probe := createIssue(t, a, "--title", "probe")
	scriptEditor(t, `grep '^#' "$1" > '`+helpPath+`'`)
	runJSONCommand[map[string]any](t, a, []string{"update", probe, "--human", "--priority", "P1"}, nil)
	help, err := os.ReadFile(helpPath)
	if err != nil || len(help) == 0 {
		t.Fatalf("no help captured: %v", err)
	}

	scriptEditor(t, `:`)
	for name, stored := range map[string][2]string{
		"headings":           {"Title", "Intro\n\n## Acceptance\n- one\n\n# Notes\n  # indented\n#\nend"},
		"heading first":      {"Title", "## Acceptance\n- one"},
		"heading title":      {"# 42 is broken", "body"},
		"no description":     {"Title", ""},
		"quotes the help":    {"Title", "It says:\n" + string(help) + "and more"},
		"ends with the help": {"Title", strings.TrimSpace(string(help))},
		"outer whitespace":   {" Title ", "\n  first\nlast  \n\n"},
		"crlf":               {"Title", "one\r\n\r\n# two\r\n"},
		"multi-line title":   {"Title\nsecond\n\nthird", "body"},
	} {
		t.Run(name, func(t *testing.T) {
			id := createIssue(t, a, "--title", "x")
			rawExec(t, raw, `UPDATE issues SET title = ?, description = ? WHERE public_id = ?`, stored[0], stored[1], id)
			runJSONCommand[map[string]any](t, a, []string{"update", id, "--human", "--priority", "P0"}, nil)

			var title, description string
			if err := raw.QueryRow(`SELECT title, description FROM issues WHERE public_id = ?`, id).Scan(&title, &description); err != nil {
				t.Fatal(err)
			}
			if title != stored[0] || description != stored[1] {
				t.Fatalf("stored %q / %q became %q / %q", stored[0], stored[1], title, description)
			}

			err := runExpectError(t, a, []string{"update", id, "--human"})
			expectCLIError(t, err, "validation", 65)
		})
	}
}

func TestHumanUpdateStoresAnEmptiedDescription(t *testing.T) {
	for name, tc := range map[string]struct{ script, title string }{
		"with a new title":      {`{ echo New; grep '^#' "$1"; } > "$1.n" && mv "$1.n" "$1"`, "New"},
		"description only":      {`{ printf 'Old\n\n'; grep '^#' "$1"; } > "$1.n" && mv "$1.n" "$1"`, "Old"},
		"help erased too":       {`echo Old > "$1"`, "Old"},
		"no newline at the end": {`printf Old > "$1"`, "Old"},
	} {
		t.Run(name, func(t *testing.T) {
			testApp(t, func(ctx context.Context, a *ait.App) {
				id := createIssue(t, a, "--title", "Old", "--description", "Intro\n\nmore")
				scriptEditor(t, tc.script)
				var updated ait.Issue
				runJSONCommand(t, a, []string{"update", id, "--human", "--long"}, &updated)
				if updated.Title != tc.title || updated.Description != "" {
					t.Fatalf("got %q / %q, want %q and no description", updated.Title, updated.Description, tc.title)
				}
			})
		})
	}

	t.Run("explicit empty flag clears", func(t *testing.T) {
		testApp(t, func(ctx context.Context, a *ait.App) {
			id := createIssue(t, a, "--title", "Old", "--description", "body")
			var updated ait.Issue
			runJSONCommand(t, a, []string{"update", id, "--description", "", "--long"}, &updated)
			if updated.Title != "Old" || updated.Description != "" {
				t.Fatalf("got %q / %q, want Old and no description", updated.Title, updated.Description)
			}
		})
	})

	t.Run("omitted flag keeps description", func(t *testing.T) {
		testApp(t, func(ctx context.Context, a *ait.App) {
			id := createIssue(t, a, "--title", "Old", "--description", "body")
			var updated ait.Issue
			runJSONCommand(t, a, []string{"update", id, "--title", "New", "--long"}, &updated)
			if updated.Title != "New" || updated.Description != "body" {
				t.Fatalf("got %q / %q, want New / body", updated.Title, updated.Description)
			}
		})
	})
}

func TestHumanEditsKeepHeadingsAndDropHelp(t *testing.T) {
	const before = "Intro\n\n## Acceptance\n- one"
	for name, tc := range map[string]struct{ script, title, description string }{
		"title only":         {`sed '1s/.*/New/' "$1" > "$1.n" && mv "$1.n" "$1"`, "New", before},
		"typed below help":   {`echo '## Later' >> "$1"`, "Old", before + "\n\n## Later"},
		"help partly erased": {`sed '$d' "$1" > "$1.n" && mv "$1.n" "$1"`, "Old", before},
		"help indented":      {`sed 's/^# /  # /' "$1" > "$1.n" && mv "$1.n" "$1"`, "Old", before},
		"new heading":        {`printf 'Old\n\n# Plan\ntext\n' > "$1"`, "Old", "# Plan\ntext"},
	} {
		t.Run(name, func(t *testing.T) {
			testApp(t, func(ctx context.Context, a *ait.App) {
				id := createIssue(t, a, "--title", "Old", "--description", before)
				scriptEditor(t, tc.script)
				var updated ait.Issue
				runJSONCommand(t, a, []string{"update", id, "--human", "--priority", "P0", "--long"}, &updated)
				if updated.Title != tc.title || updated.Description != tc.description {
					t.Fatalf("got %q / %q, want %q / %q", updated.Title, updated.Description, tc.title, tc.description)
				}
			})
		})
	}

	for name, tc := range map[string]struct{ script, title, description string }{
		"help below":        {`{ printf 'Made\n\nIntro\n\n## Acceptance\n# one\n#\n'; cat "$1"; } > "$1.n" && mv "$1.n" "$1"`, "Made", "Intro\n\n## Acceptance\n# one\n#"},
		"help above":        {`printf '# Made\n\n## Acceptance\n' >> "$1"`, "# Made", "## Acceptance"},
		"help erased":       {`printf '# Made\nsecond\n\nthird\n' > "$1"`, "# Made", "second\n\nthird"},
		"starts with an at": {`printf 'Made\n\n@someone please look\n' > "$1"`, "Made", "@someone please look"},
	} {
		t.Run("create/"+name, func(t *testing.T) {
			testApp(t, func(ctx context.Context, a *ait.App) {
				scriptEditor(t, tc.script)
				var created ait.Issue
				runJSONCommand(t, a, []string{"create", "--human", "--long"}, &created)
				if created.Title != tc.title || created.Description != tc.description {
					t.Fatalf("got %q / %q, want %q / %q", created.Title, created.Description, tc.title, tc.description)
				}

				scriptEditor(t, `:`)
				var updated ait.Issue
				runJSONCommand(t, a, []string{"update", created.ID, "--human", "--priority", "P0", "--long"}, &updated)
				if updated.Title != tc.title || updated.Description != tc.description {
					t.Fatalf("round trip gave %q / %q", updated.Title, updated.Description)
				}
			})
		})
	}

	t.Run("create/untouched template aborts", func(t *testing.T) {
		testApp(t, func(ctx context.Context, a *ait.App) {
			scriptEditor(t, `:`)
			expectCLIError(t, runExpectError(t, a, []string{"create", "--human"}), "validation", 1)
		})
	})
}
