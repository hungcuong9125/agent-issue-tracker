package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohnotnow/agent-issue-tracker/internal/ait"
)

// longDescription is long enough for the shrink guard to demand --force.
var longDescription = strings.TrimSpace(strings.Repeat("long body ", 50))

func TestUpdateEmptyDescriptionFlagClears(t *testing.T) {
	testApp(t, func(ctx context.Context, a *ait.App) {
		var issue ait.Issue
		runJSONCommand(t, a, []string{"create", "--long", "--title", "Clear me", "--description", longDescription}, &issue)
		id := issue.ID

		runJSONCommand(t, a, []string{"update", id, "--long", "--priority", "P1"}, &issue)
		if issue.Description != longDescription {
			t.Fatalf("leaving the flag out changed the description to %q", issue.Description)
		}

		// The exact arguments a tracker UI sends when its user empties the text.
		runJSONCommand(t, a, []string{"update", id, "--long", "--description="}, &issue)
		if issue.ID != id || issue.Description != "" {
			t.Fatalf("expected %s back with an empty description, got %+v", id, issue)
		}
	})
}

func TestUpdateEmptyDescriptionStillRefusedWhenLikelyAnAccident(t *testing.T) {
	emptyFile := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(emptyFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		session string
		args    []string
		code    string
	}{
		{"", []string{"--description=@" + emptyFile}, "validation"},
		{"", []string{"--description=  "}, "validation"},
		{"", []string{"--human", "--description="}, "usage"},
		{"session-a", []string{"--long", "--description="}, "validation"},
		{"session-a", []string{"--description=", "--force"}, "validation"},
	} {
		t.Setenv("CLAUDE_CODE_SESSION_ID", tc.session)
		testApp(t, func(ctx context.Context, a *ait.App) {
			var created ait.IssueRef
			runJSONCommand(t, a, []string{"create", "--title", "Keep me", "--description", longDescription}, &created)
			var shown ait.ShowResponse
			runJSONCommand(t, a, []string{"show", created.ID}, &shown)

			err := runExpectError(t, a, append([]string{"update", created.ID}, tc.args...))
			var cliErr *ait.CLIError
			if !errors.As(err, &cliErr) || cliErr.Code != tc.code {
				t.Errorf("session %q, %q: expected %s error, got %v", tc.session, tc.args, tc.code, err)
			}
			runJSONCommand(t, a, []string{"show", created.ID}, &shown)
			if shown.Issue.Description != longDescription {
				t.Errorf("session %q, %q changed the description to %q", tc.session, tc.args, shown.Issue.Description)
			}
		})
	}
}
