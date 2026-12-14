package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ohnotnow/agent-issue-tracker/internal/ait"
)

func expectCLIError(t *testing.T, err error, code string, exit int) {
	t.Helper()
	var cliErr *ait.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("expected CLIError %s/%d, got %v", code, exit, err)
	}
	if cliErr.Code != code || cliErr.ExitCode != exit {
		t.Fatalf("got %s/%d (%s), want %s/%d", cliErr.Code, cliErr.ExitCode, cliErr.Message, code, exit)
	}
}

// fileApp opens an App plus a raw handle on the same temp-file database.
func fileApp(t *testing.T) (*ait.App, *sql.DB, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "ait.db")
	a, err := ait.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { a.Close() })
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("raw open: %v", err)
	}
	t.Cleanup(func() { raw.Close() })
	runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", "aud"}, nil)
	return a, raw, dbPath
}

func rawExec(t *testing.T, raw *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := raw.Exec(query, args...); err != nil {
		t.Fatalf("raw exec %q: %v", query, err)
	}
}

func rawCount(t *testing.T, raw *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := raw.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("raw count %q: %v", query, err)
	}
	return n
}

func createIssue(t *testing.T, a *ait.App, args ...string) string {
	t.Helper()
	var ref ait.IssueRef
	runJSONCommand(t, a, append([]string{"create"}, args...), &ref)
	return ref.ID
}

// discardStdout points os.Stdout at /dev/null while concurrent commands run,
// since captureStdout swaps a global and is not goroutine-safe.
func discardStdout(t *testing.T, fn func()) {
	t.Helper()
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open devnull: %v", err)
	}
	orig := os.Stdout
	os.Stdout = devNull
	defer func() {
		os.Stdout = orig
		devNull.Close()
	}()
	fn()
}

func openApps(t *testing.T, dbPath string, n int) []*ait.App {
	t.Helper()
	apps := make([]*ait.App, n)
	for i := range apps {
		a, err := ait.Open(context.Background(), dbPath)
		if err != nil {
			t.Fatalf("Open #%d: %v", i, err)
		}
		t.Cleanup(func() { a.Close() })
		apps[i] = a
	}
	return apps
}

func TestFlagOnlyCommandsRejectTrailingPositionalArgs(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", "aud"}, nil)
		id := createIssue(t, a, "--title", "Done")
		runJSONCommand[map[string]any](t, a, []string{"close", id}, nil)

		cases := [][]string{
			{"flush", id, "--dry-run"},
			{"flush", "--dry-run", "extra"},
			{"init", "--prefix", "aud", "extra"},
			{"create", "--title", "T", "extra"},
			{"list", "extra"},
			{"ready", "extra"},
			{"log", "--last", "1", "extra"},
			{"log", "purge", "--keep", "1", "extra"},
			{"update", id, "--priority", "P1", "extra"},
		}
		for _, args := range cases {
			expectCLIError(t, runExpectError(t, a, args), "usage", 64)
		}

		var shown ait.ShowResponse
		runJSONCommand(t, a, []string{"show", id}, &shown)
		if shown.Issue.Priority != "P2" {
			t.Fatalf("rejected update still wrote priority %s", shown.Issue.Priority)
		}
		var list map[string][]ait.IssueRef
		runJSONCommand(t, a, []string{"list", "--all"}, &list)
		if len(list["issues"]) != 1 {
			t.Fatalf("rejected commands changed issue count: %v", list["issues"])
		}
	})

	cmd, _ := ait.LookupCommand("self-update")
	expectCLIError(t, cmd.Run(nil, context.Background(), []string{"--check", "extra"}), "usage", 64)
}

func TestUpdateRejectsBlankTitle(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", "aud"}, nil)
		id := createIssue(t, a, "--title", "Keep me")

		expectCLIError(t, runExpectError(t, a, []string{"update", id, "--title", "   "}), "validation", 65)
		expectCLIError(t, runExpectError(t, a, []string{"update", id, "--title", ""}), "validation", 65)
		expectCLIError(t, runExpectError(t, a, []string{"update", id, "--human", "--title", ""}), "usage", 64)

		var shown ait.ShowResponse
		runJSONCommand(t, a, []string{"show", id}, &shown)
		if shown.Issue.Title != "Keep me" {
			t.Fatalf("title changed to %q", shown.Issue.Title)
		}
	})
}

func TestChildIDAfterSiblingDeletionDoesNotCollide(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", "aud"}, nil)
		epic := createIssue(t, a, "--title", "E", "--type", "epic")
		first := createIssue(t, a, "--title", "one", "--parent", epic)
		createIssue(t, a, "--title", "two", "--parent", epic)
		runJSONCommand[map[string]any](t, a, []string{"delete", first, "--force"}, nil)

		third := createIssue(t, a, "--title", "three", "--parent", epic)
		if third != epic+".3" {
			t.Fatalf("expected %s.3, got %s", epic, third)
		}
	})
}

func TestConcurrentChildCreatesGetUniqueIDs(t *testing.T) {
	a, _, dbPath := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	apps := openApps(t, dbPath, 6)

	errs := make([]error, len(apps))
	discardStdout(t, func() {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, app := range apps {
			wg.Add(1)
			go func(i int, app *ait.App) {
				defer wg.Done()
				<-start
				errs[i] = app.Run(context.Background(), []string{"create", "--title", fmt.Sprintf("c%d", i), "--parent", epic})
			}(i, app)
		}
		close(start)
		wg.Wait()
	})
	for i, err := range errs {
		if err != nil {
			t.Fatalf("create #%d failed: %v", i, err)
		}
	}
	var shown ait.ShowResponse
	runJSONCommand(t, a, []string{"show", epic}, &shown)
	seen := map[string]bool{}
	for _, c := range shown.Children {
		if seen[c.ID] {
			t.Fatalf("duplicate child id %s", c.ID)
		}
		seen[c.ID] = true
	}
	if len(seen) != len(apps) {
		t.Fatalf("expected %d children, got %d", len(apps), len(seen))
	}
}

func TestConcurrentClaimHasSingleWinner(t *testing.T) {
	a, _, dbPath := fileApp(t)
	apps := openApps(t, dbPath, 6)

	for round := 0; round < 15; round++ {
		id := createIssue(t, a, "--title", fmt.Sprintf("r%d", round))
		errs := make([]error, len(apps))
		discardStdout(t, func() {
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i, app := range apps {
				wg.Add(1)
				go func(i int, app *ait.App) {
					defer wg.Done()
					<-start
					agent := fmt.Sprintf("agent-%d", i)
					args := []string{"claim", id, agent}
					if i%2 == 1 {
						args = []string{"update", id, "--claim", agent}
					}
					errs[i] = app.Run(context.Background(), args)
				}(i, app)
			}
			close(start)
			wg.Wait()
		})
		wins := 0
		for _, err := range errs {
			if err == nil {
				wins++
				continue
			}
			expectCLIError(t, err, "conflict", 65)
		}
		if wins != 1 {
			t.Fatalf("round %d: %d claimers succeeded, want 1", round, wins)
		}
	}
}

func TestConcurrentOppositeDepAddCannotCreateCycle(t *testing.T) {
	a, raw, dbPath := fileApp(t)
	apps := openApps(t, dbPath, 2)

	for round := 0; round < 15; round++ {
		x := createIssue(t, a, "--title", fmt.Sprintf("x%d", round))
		y := createIssue(t, a, "--title", fmt.Sprintf("y%d", round))
		errs := make([]error, 2)
		discardStdout(t, func() {
			var wg sync.WaitGroup
			start := make(chan struct{})
			pairs := [][]string{{"dep", "add", x, y}, {"dep", "add", y, x}}
			for i := range pairs {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					errs[i] = apps[i].Run(context.Background(), pairs[i])
				}(i)
			}
			close(start)
			wg.Wait()
		})
		wins := 0
		for _, err := range errs {
			if err == nil {
				wins++
				continue
			}
			expectCLIError(t, err, "validation", 65)
		}
		if wins != 1 {
			t.Fatalf("round %d: %d dep adds succeeded, want 1", round, wins)
		}
	}
	cycles := rawCount(t, raw, `SELECT COUNT(*) FROM issue_dependencies d1
		JOIN issue_dependencies d2 ON d1.blocked_id = d2.blocker_id AND d1.blocker_id = d2.blocked_id`)
	if cycles != 0 {
		t.Fatalf("stored %d cyclic dependency rows", cycles)
	}
}

func TestDeleteCascadeRollsBackOnMidTreeFailure(t *testing.T) {
	a, raw, _ := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	createIssue(t, a, "--title", "c1", "--parent", epic)
	createIssue(t, a, "--title", "c2", "--parent", epic)
	rawExec(t, raw, fmt.Sprintf(`CREATE TRIGGER boom BEFORE DELETE ON issues WHEN OLD.public_id = '%s'
		BEGIN SELECT RAISE(ABORT, 'boom'); END`, epic))

	if err := runExpectError(t, a, []string{"delete", epic, "--force", "--cascade"}); err == nil {
		t.Fatal("expected delete to fail")
	}
	if n := rawCount(t, raw, `SELECT COUNT(*) FROM issues`); n != 3 {
		t.Fatalf("partial delete: %d issues left, want 3", n)
	}
}

func TestFlushRollsBackHistoryAndDeletesOnFailure(t *testing.T) {
	a, raw, _ := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	createIssue(t, a, "--title", "c1", "--parent", epic)
	runJSONCommand[map[string]any](t, a, []string{"close", epic, "--cascade"}, nil)
	rawExec(t, raw, fmt.Sprintf(`CREATE TRIGGER boom BEFORE DELETE ON issues WHEN OLD.public_id = '%s'
		BEGIN SELECT RAISE(ABORT, 'boom'); END`, epic))

	if err := runExpectError(t, a, []string{"flush"}); err == nil {
		t.Fatal("expected flush to fail")
	}
	if n := rawCount(t, raw, `SELECT COUNT(*) FROM issues`); n != 2 {
		t.Fatalf("partial flush: %d issues left, want 2", n)
	}
	if n := rawCount(t, raw, `SELECT COUNT(*) FROM flush_history`); n != 0 {
		t.Fatalf("flush_history committed %d rows for a failed flush", n)
	}
}

func TestCloseCascadeRollsBackOnFailure(t *testing.T) {
	a, raw, _ := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	createIssue(t, a, "--title", "c1", "--parent", epic)
	c2 := createIssue(t, a, "--title", "c2", "--parent", epic)
	rawExec(t, raw, fmt.Sprintf(`CREATE TRIGGER boom BEFORE UPDATE OF status ON issues
		WHEN NEW.public_id = '%s' AND NEW.status = 'closed' BEGIN SELECT RAISE(ABORT, 'boom'); END`, c2))

	if err := runExpectError(t, a, []string{"close", epic, "--cascade", "--note", "done"}); err == nil {
		t.Fatal("expected cascade close to fail")
	}
	if n := rawCount(t, raw, `SELECT COUNT(*) FROM issues WHERE status = 'closed'`); n != 0 {
		t.Fatalf("partial cascade close: %d issues closed", n)
	}
	if n := rawCount(t, raw, `SELECT COUNT(*) FROM issue_notes`); n != 0 {
		t.Fatalf("orphan close note left behind (%d)", n)
	}
}

func TestStatusNoteNotKeptOnRejectedOrFailedTransition(t *testing.T) {
	a, raw, _ := fileApp(t)
	closed := createIssue(t, a, "--title", "closed")
	cancelled := createIssue(t, a, "--title", "cancelled")
	failing := createIssue(t, a, "--title", "failing")
	runJSONCommand[map[string]any](t, a, []string{"close", closed}, nil)
	runJSONCommand[map[string]any](t, a, []string{"cancel", cancelled}, nil)

	expectCLIError(t, runExpectError(t, a, []string{"cancel", closed, "--note", "nope"}), "invalid_transition", 65)
	expectCLIError(t, runExpectError(t, a, []string{"close", cancelled, "--note", "nope"}), "invalid_transition", 65)

	rawExec(t, raw, fmt.Sprintf(`CREATE TRIGGER boom BEFORE UPDATE OF status ON issues
		WHEN NEW.public_id = '%s' BEGIN SELECT RAISE(ABORT, 'boom'); END`, failing))
	if err := runExpectError(t, a, []string{"close", failing, "--note", "nope"}); err == nil {
		t.Fatal("expected close to fail")
	}
	if err := runExpectError(t, a, []string{"cancel", failing, "--note", "nope"}); err == nil {
		t.Fatal("expected cancel to fail")
	}
	if n := rawCount(t, raw, `SELECT COUNT(*) FROM issue_notes`); n != 0 {
		t.Fatalf("%d orphan status notes stored", n)
	}
}

func TestNoteAddRollsBackWhenTouchFails(t *testing.T) {
	a, raw, _ := fileApp(t)
	id := createIssue(t, a, "--title", "x")
	rawExec(t, raw, `CREATE TRIGGER boom BEFORE UPDATE OF updated_at ON issues BEGIN SELECT RAISE(ABORT, 'boom'); END`)

	if err := runExpectError(t, a, []string{"note", "add", id, "hello"}); err == nil {
		t.Fatal("expected note add to fail")
	}
	if n := rawCount(t, raw, `SELECT COUNT(*) FROM issue_notes`); n != 0 {
		t.Fatalf("note committed without updated_at bump (%d)", n)
	}
}
