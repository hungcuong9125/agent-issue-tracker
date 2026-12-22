package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohnotnow/agent-issue-tracker/internal/ait"
)

func TestListPaginationCoversCreatedAtTiesExactlyOnce(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "ties.db")

	ctx := context.Background()
	app, err := ait.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	var created []ait.Issue
	for i := 0; i < 9; i++ {
		var issue ait.Issue
		runJSONCommand(t, app, []string{"create", "--title", fmt.Sprintf("Tied issue %d", i)}, &issue)
		created = append(created, issue)
	}
	if err := app.Close(); err != nil {
		t.Fatalf("close before seeding timestamps: %v", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open seed database: %v", err)
	}
	const tiedTimestamp = "2026-08-23T00:00:00Z"
	if _, err := db.Exec(`UPDATE issues SET created_at = ?, updated_at = ?`, tiedTimestamp, tiedTimestamp); err != nil {
		db.Close()
		t.Fatalf("seed tied timestamps: %v", err)
	}
	// Give SQLite a valid alternative tie order. ORDER BY created_at alone is
	// allowed to use this index, while the production query's id tiebreaker is
	// not satisfied until the final sort key is included.
	if _, err := db.Exec(`CREATE INDEX tied_created_at_public_id ON issues(created_at, public_id DESC)`); err != nil {
		db.Close()
		t.Fatalf("create tie-order index: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seed database: %v", err)
	}

	app, err = ait.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	defer app.Close()

	seen := make(map[string]int, len(created))
	var pagedIDs []string
	for offset := 0; offset < len(created); offset += 3 {
		var page struct {
			Issues []ait.IssueRef `json:"issues"`
		}
		runJSONCommand(t, app, []string{
			"list", "--limit", "3", "--offset", fmt.Sprintf("%d", offset),
		}, &page)
		for _, issue := range page.Issues {
			seen[issue.ID]++
			pagedIDs = append(pagedIDs, issue.ID)
		}
	}

	if len(seen) != len(created) {
		t.Fatalf("paged list returned %d unique issues, want %d: %v", len(seen), len(created), seen)
	}
	for _, issue := range created {
		if seen[issue.ID] != 1 {
			t.Fatalf("issue %s appeared %d times, want exactly once", issue.ID, seen[issue.ID])
		}
	}
	for i, issue := range created {
		if pagedIDs[i] != issue.ID {
			t.Fatalf("paged order at position %d was %s, want %s", i, pagedIDs[i], issue.ID)
		}
	}
}

func TestSortOrdersListAndSearchByCreationTime(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "sort.db")
	ctx := context.Background()
	app, err := ait.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	var created []ait.Issue
	for _, title := range []string{"Sort issue A", "Sort issue B", "Sort issue C"} {
		var issue ait.Issue
		runJSONCommand(t, app, []string{"create", "--title", title}, &issue)
		created = append(created, issue)
	}
	if err := app.Close(); err != nil {
		t.Fatalf("close before seeding sort timestamps: %v", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sort database: %v", err)
	}
	timestamps := []string{
		"2026-08-23T00:00:00Z",
		"2026-08-23T02:00:00Z",
		"2026-08-23T01:00:00Z",
	}
	for i, issue := range created {
		if _, err := db.Exec(`UPDATE issues SET created_at = ?, updated_at = ? WHERE public_id = ?`, timestamps[i], timestamps[i], issue.ID); err != nil {
			db.Close()
			t.Fatalf("seed timestamp for %s: %v", issue.ID, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sort database: %v", err)
	}

	app, err = ait.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	defer app.Close()

	assertOrder := func(command []string, want []string) {
		t.Helper()
		var result struct {
			Issues []ait.Issue `json:"issues"`
		}
		runJSONCommand(t, app, command, &result)
		if len(result.Issues) != len(want) {
			t.Fatalf("%v returned %d issues, want %d", command, len(result.Issues), len(want))
		}
		for i, issue := range result.Issues {
			if issue.ID != want[i] {
				t.Fatalf("%v position %d was %s, want %s", command, i, issue.ID, want[i])
			}
		}
	}

	oldest := []string{created[0].ID, created[2].ID, created[1].ID}
	newest := []string{created[1].ID, created[2].ID, created[0].ID}
	assertOrder([]string{"list", "--long"}, oldest)
	assertOrder([]string{"list", "--long", "--sort", "oldest"}, oldest)
	assertOrder([]string{"list", "--long", "--sort", "newest"}, newest)
	assertOrder([]string{"search", "Sort issue", "--sort", "oldest"}, oldest)
	assertOrder([]string{"search", "Sort issue", "--sort", "newest"}, newest)

	for _, command := range [][]string{
		{"list", "--sort", "recent"},
		{"search", "Sort issue", "--sort", "recent"},
	} {
		err := app.Run(ctx, command)
		var cliErr *ait.CLIError
		if !errors.As(err, &cliErr) {
			t.Fatalf("%v returned %v, want CLIError", command, err)
		}
		if cliErr.Code != "usage" || cliErr.ExitCode != 64 {
			t.Fatalf("%v returned code=%s exit=%d, want usage/64", command, cliErr.Code, cliErr.ExitCode)
		}
	}
}

func createListFixture(t *testing.T, a *ait.App, n int) []ait.Issue {
	t.Helper()

	created := make([]ait.Issue, 0, n)
	for i := 1; i <= n; i++ {
		var iss ait.Issue
		runJSONCommand(t, a, []string{"create", "--title", fmt.Sprintf("Fixture issue %02d", i)}, &iss)
		created = append(created, iss)
	}
	return created
}

func TestListPaginationLimitOnly(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		createListFixture(t, a, 7)

		var result struct {
			Issues     []ait.Issue `json:"issues"`
			TotalCount int         `json:"total_count"`
			HasMore    bool        `json:"has_more"`
		}
		runJSONCommand(t, a, []string{"list", "--limit", "3"}, &result)

		if len(result.Issues) != 3 {
			t.Fatalf("expected 3 issues with --limit 3, got %d", len(result.Issues))
		}
		if result.TotalCount != 7 {
			t.Fatalf("expected total_count=7, got %d", result.TotalCount)
		}
		if !result.HasMore {
			t.Fatal("expected has_more=true")
		}
		for i, iss := range result.Issues {
			if iss.Title != fmt.Sprintf("Fixture issue %02d", i+1) {
				t.Fatalf("expected issue %d in creation order, got %q", i+1, iss.Title)
			}
		}
	})
}

func TestListPaginationOffsetCombos(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		createListFixture(t, a, 7)

		// Mid-list page.
		var mid struct {
			Issues     []ait.Issue `json:"issues"`
			TotalCount int         `json:"total_count"`
			HasMore    bool        `json:"has_more"`
		}
		runJSONCommand(t, a, []string{"list", "--limit", "3", "--offset", "2"}, &mid)
		if len(mid.Issues) != 3 {
			t.Fatalf("expected 3 issues, got %d", len(mid.Issues))
		}
		if mid.Issues[0].Title != "Fixture issue 03" {
			t.Fatalf("expected first item to be issue 03, got %q", mid.Issues[0].Title)
		}
		if mid.TotalCount != 7 || !mid.HasMore {
			t.Fatalf("expected total_count=7 has_more=true, got %d %v", mid.TotalCount, mid.HasMore)
		}

		// Page landing exactly at the end.
		var end struct {
			Issues     []ait.Issue `json:"issues"`
			TotalCount int         `json:"total_count"`
			HasMore    bool        `json:"has_more"`
		}
		runJSONCommand(t, a, []string{"list", "--limit", "3", "--offset", "5"}, &end)
		if len(end.Issues) != 2 {
			t.Fatalf("expected 2 issues on final partial page, got %d", len(end.Issues))
		}
		if end.TotalCount != 7 || end.HasMore {
			t.Fatalf("expected total_count=7 has_more=false, got %d %v", end.TotalCount, end.HasMore)
		}

		// Offset past the end: empty page.
		var past struct {
			Issues     []ait.Issue `json:"issues"`
			TotalCount int         `json:"total_count"`
			HasMore    bool        `json:"has_more"`
		}
		runJSONCommand(t, a, []string{"list", "--limit", "3", "--offset", "7"}, &past)
		if len(past.Issues) != 0 {
			t.Fatalf("expected empty page past the end, got %d issues", len(past.Issues))
		}
		if past.TotalCount != 7 || past.HasMore {
			t.Fatalf("expected total_count=7 has_more=false, got %d %v", past.TotalCount, past.HasMore)
		}
	})
}

func TestListPaginationLongPath(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		createListFixture(t, a, 5)

		output := captureStdout(t, func() {
			if err := a.Run(ctx, []string{"list", "--long", "--limit", "2", "--offset", "4"}); err != nil {
				t.Fatalf("run failed: %v", err)
			}
		})

		var payload map[string]any
		if err := json.Unmarshal([]byte(output), &payload); err != nil {
			t.Fatalf("failed to decode JSON output %q: %v", output, err)
		}
		issues, ok := payload["issues"].([]any)
		if !ok {
			t.Fatalf("expected issues array in %q", output)
		}
		if len(issues) != 1 {
			t.Fatalf("expected 1 issue on the last page, got %d", len(issues))
		}
		if payload["total_count"] != float64(5) {
			t.Fatalf("expected total_count=5, got %v", payload["total_count"])
		}
		if payload["has_more"] != false {
			t.Fatalf("expected has_more=false, got %v", payload["has_more"])
		}
	})
}

func TestListWithoutPaginationKeepsOriginalShape(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		createListFixture(t, a, 3)

		// Default filter path: exactly issues + hidden_count, no pagination keys.
		output := captureStdout(t, func() {
			if err := a.Run(ctx, []string{"list"}); err != nil {
				t.Fatalf("run failed: %v", err)
			}
		})
		var payload map[string]any
		if err := json.Unmarshal([]byte(output), &payload); err != nil {
			t.Fatalf("failed to decode JSON output %q: %v", output, err)
		}
		if len(payload) != 2 {
			t.Fatalf("expected exactly issues+hidden_count keys, got %v", payload)
		}
		if _, ok := payload["issues"]; !ok {
			t.Fatal("expected issues key")
		}
		if _, ok := payload["hidden_count"]; !ok {
			t.Fatal("expected hidden_count key")
		}
		if strings.Contains(output, "total_count") || strings.Contains(output, "has_more") {
			t.Fatalf("pagination keys leaked into unpaginated response: %s", output)
		}

		// --all path: exactly issues only.
		output = captureStdout(t, func() {
			if err := a.Run(ctx, []string{"list", "--all"}); err != nil {
				t.Fatalf("run failed: %v", err)
			}
		})
		payload = nil
		if err := json.Unmarshal([]byte(output), &payload); err != nil {
			t.Fatalf("failed to decode JSON output %q: %v", output, err)
		}
		if len(payload) != 1 {
			t.Fatalf("expected exactly issues key for --all, got %v", payload)
		}
		if strings.Contains(output, "total_count") || strings.Contains(output, "has_more") {
			t.Fatalf("pagination keys leaked into unpaginated --all response: %s", output)
		}
	})
}

func TestListPaginationInvalidFlags(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		cases := [][]string{
			{"list", "--limit", "0"},
			{"list", "--limit", "-1"},
			{"list", "--offset", "-1"},
			{"list", "--offset", "5"},
			{"list", "--limit", "3", "--offset", "-2"},
		}
		for _, args := range cases {
			err := runExpectError(t, a, args)
			if err == nil {
				t.Fatalf("expected usage error for %v", args)
			}
			var cliErr *ait.CLIError
			if !errors.As(err, &cliErr) {
				t.Fatalf("expected *ait.CLIError for %v, got %v", args, err)
			}
			if cliErr.Code != "usage" {
				t.Fatalf("expected usage error code for %v, got %q", args, cliErr.Code)
			}
		}
	})
}

func TestListTreeRejectsPagination(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		createListFixture(t, a, 3)

		// --tree with only --offset trips the "--offset requires --limit"
		// check first; either usage error is acceptable.
		err := runExpectError(t, a, []string{"list", "--tree", "--offset", "1"})
		if err == nil {
			t.Fatal("expected usage error for tree + offset")
		}
		var cliErr *ait.CLIError
		if !errors.As(err, &cliErr) || cliErr.Code != "usage" {
			t.Fatalf("expected usage error for [list --tree --offset 1], got %v", err)
		}
		for _, args := range [][]string{
			{"list", "--tree", "--limit", "2"},
			{"list", "--tree", "--limit", "2", "--offset", "1"},
		} {
			err := runExpectError(t, a, args)
			if err == nil {
				t.Fatalf("expected usage error for %v", args)
			}
			var cliErr *ait.CLIError
			if !errors.As(err, &cliErr) {
				t.Fatalf("expected *ait.CLIError for %v, got %v", args, err)
			}
			if cliErr.Code != "usage" || !strings.Contains(cliErr.Message, "--tree") {
				t.Fatalf("expected tree/pagination usage error for %v, got %q", args, cliErr.Message)
			}
		}
	})
}

func TestListHumanPagination(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		fixtures := createListFixture(t, a, 5)

		output := captureStdout(t, func() {
			if err := a.Run(ctx, []string{"list", "--human", "--limit", "2", "--offset", "1"}); err != nil {
				t.Fatalf("run failed: %v", err)
			}
		})

		// Only the second and third fixture issues should appear.
		for i, iss := range fixtures {
			shown := strings.Contains(output, iss.ID)
			if i == 1 || i == 2 {
				if !shown {
					t.Fatalf("expected issue %s in paginated human output", iss.ID)
				}
			} else if shown {
				t.Fatalf("did not expect issue %s in paginated human output", iss.ID)
			}
		}
	})
}

func TestSearchPagination(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		runJSONCommand[ait.Issue](t, a, []string{"create", "--title", "Auth flow one"}, nil)
		runJSONCommand[ait.Issue](t, a, []string{"create", "--title", "Auth flow two"}, nil)
		runJSONCommand[ait.Issue](t, a, []string{"create", "--title", "Auth flow three"}, nil)
		runJSONCommand[ait.Issue](t, a, []string{"create", "--title", "Unrelated task"}, nil)

		var page1 struct {
			Issues     []ait.Issue `json:"issues"`
			TotalCount int         `json:"total_count"`
			HasMore    bool        `json:"has_more"`
		}
		runJSONCommand(t, a, []string{"search", "auth", "--limit", "2"}, &page1)
		if len(page1.Issues) != 2 {
			t.Fatalf("expected 2 results, got %d", len(page1.Issues))
		}
		if page1.TotalCount != 3 {
			t.Fatalf("expected total_count=3 (only matching rows), got %d", page1.TotalCount)
		}
		if !page1.HasMore {
			t.Fatal("expected has_more=true")
		}

		var page2 struct {
			Issues     []ait.Issue `json:"issues"`
			TotalCount int         `json:"total_count"`
			HasMore    bool        `json:"has_more"`
		}
		runJSONCommand(t, a, []string{"search", "auth", "--limit", "2", "--offset", "2"}, &page2)
		if len(page2.Issues) != 1 {
			t.Fatalf("expected 1 result on last page, got %d", len(page2.Issues))
		}
		if page2.TotalCount != 3 || page2.HasMore {
			t.Fatalf("expected total_count=3 has_more=false, got %d %v", page2.TotalCount, page2.HasMore)
		}

		// Unpaginated search keeps the original shape.
		output := captureStdout(t, func() {
			if err := a.Run(ctx, []string{"search", "auth"}); err != nil {
				t.Fatalf("run failed: %v", err)
			}
		})
		var payload map[string]any
		if err := json.Unmarshal([]byte(output), &payload); err != nil {
			t.Fatalf("failed to decode JSON output %q: %v", output, err)
		}
		if len(payload) != 1 {
			t.Fatalf("expected exactly issues key, got %v", payload)
		}
		if strings.Contains(output, "total_count") || strings.Contains(output, "has_more") {
			t.Fatalf("pagination keys leaked into unpaginated search response: %s", output)
		}

		// Invalid pagination flags produce usage errors.
		for _, args := range [][]string{
			{"search", "auth", "--limit", "0"},
			{"search", "auth", "--limit", "-3"},
			{"search", "auth", "--offset", "-1"},
			{"search", "auth", "--offset", "2"},
		} {
			err := runExpectError(t, a, args)
			if err == nil {
				t.Fatalf("expected usage error for %v", args)
			}
			var cliErr *ait.CLIError
			if !errors.As(err, &cliErr) {
				t.Fatalf("expected *ait.CLIError for %v, got %v", args, err)
			}
			if cliErr.Code != "usage" {
				t.Fatalf("expected usage error code for %v, got %q", args, cliErr.Code)
			}
		}
	})
}
