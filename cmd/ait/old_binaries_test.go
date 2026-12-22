package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ohnotnow/agent-issue-tracker/internal/ait"
)

// oldBuilds lists released or earlier ait binaries to test against, from
// AIT_OLD_BUILDS (separated like PATH). Without it those tests are skipped.
func oldBuilds(t *testing.T) []string {
	t.Helper()
	builds := filepath.SplitList(os.Getenv("AIT_OLD_BUILDS"))
	if len(builds) == 0 {
		t.Skip("AIT_OLD_BUILDS is not set")
	}
	return builds
}

// runBuild runs an ait binary, or this one when exe is empty.
func runBuild(t *testing.T, exe, dbPath string, args ...string) (stdout, stderr string, ok bool) {
	t.Helper()
	cmd := exec.Command(exe)
	if exe == "" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd = exec.Command(self)
		cmd.Env = append(os.Environ(), runAsCLI+"=1")
	}
	cmd.Args = append(cmd.Args, append([]string{"--db", dbPath}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if _, exited := err.(*exec.ExitError); err != nil && !exited {
		t.Fatalf("run %s: %v", exe, err)
	}
	return out.String(), errOut.String(), err == nil
}

func storedIDs(t *testing.T, raw *sql.DB) map[string]string {
	t.Helper()
	rows, err := raw.Query(`SELECT COALESCE(public_id, 'none ' || id), title FROM issues
		UNION ALL SELECT 'prefix', prefix FROM project_config`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	ids := map[string]string{}
	for rows.Next() {
		var id, title string
		if err := rows.Scan(&id, &title); err != nil {
			t.Fatal(err)
		}
		ids[id] = title
	}
	return ids
}

const needsNewer = "this database needs a newer ait"

func TestOldBuildCannotRenumber(t *testing.T) {
	for _, old := range oldBuilds(t) {
		t.Run(filepath.Base(old), func(t *testing.T) {
			a, raw, dbPath := fileApp(t)
			epic := createIssue(t, a, "--title", "E", "--type", "epic")
			var ids []string
			for _, title := range []string{"A", "B", "C", "D", "F"} {
				ids = append(ids, createIssue(t, a, "--title", title, "--parent", epic))
			}
			runJSONCommand[map[string]any](t, a, []string{"delete", ids[0], "--force"}, nil)
			runJSONCommand[map[string]any](t, a, []string{"delete", ids[3], "--force"}, nil)

			refused := func(args ...string) {
				t.Helper()
				before := storedIDs(t, raw)
				_, stderr, ok := runBuild(t, old, dbPath, args...)
				if ok || !strings.Contains(stderr, needsNewer) {
					t.Errorf("old %v: ok=%v stderr=%s", args, ok, stderr)
				}
				if after := storedIDs(t, raw); !maps.Equal(before, after) {
					t.Errorf("old %v changed %v to %v", args, before, after)
				}
			}
			refused("list")
			refused("init", "--prefix", "other")

			if got := createIssue(t, a, "--title", "G", "--parent", epic); got != epic+".6" {
				t.Errorf("new child is %s, want %s.6", got, epic)
			}
			runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", "moved"}, nil)
			for i, title := range map[int]string{1: "B", 2: "C", 4: "F"} {
				if got := titleOf(t, a, "moved"+strings.TrimPrefix(ids[i], "aud")); got != title {
					t.Errorf("%s resolves to %q after the re-key, want %q", ids[i], got, title)
				}
			}
			refused("list")
		})
	}
}

// TestOldBuildOnDatabaseWithoutGaps covers the paths an old build reaches when
// its renumbering at open has nothing to change.
func TestOldBuildOnDatabaseWithoutGaps(t *testing.T) {
	for _, old := range oldBuilds(t) {
		t.Run(filepath.Base(old), func(t *testing.T) {
			a, raw, dbPath := fileApp(t)
			epic := createIssue(t, a, "--title", "E", "--type", "epic")
			createIssue(t, a, "--title", "A", "--parent", epic)

			if _, stderr, ok := runBuild(t, old, dbPath, "create", "--title", "B", "--parent", epic); !ok {
				t.Fatalf("old create: %s", stderr)
			}
			if got := titleOf(t, a, epic+".2"); got != "B" {
				t.Fatalf("%s.2 resolves to %q, want B", epic, got)
			}
			runJSONCommand[map[string]any](t, a, []string{"delete", epic + ".2", "--force"}, nil)

			before := storedIDs(t, raw)
			for _, args := range [][]string{
				{"create", "--title", "reuses .2", "--parent", epic},
				{"init", "--prefix", "other"},
			} {
				_, stderr, ok := runBuild(t, old, dbPath, args...)
				if ok || !strings.Contains(stderr, needsNewer) {
					t.Errorf("old %v: ok=%v stderr=%s", args, ok, stderr)
				}
				if after := storedIDs(t, raw); !maps.Equal(before, after) {
					t.Errorf("old %v changed %v to %v", args, before, after)
				}
			}
			if got := createIssue(t, a, "--title", "C", "--parent", epic); got != epic+".3" {
				t.Errorf("new child is %s, want %s.3", got, epic)
			}
		})
	}
}

// TestMixedBuildsKeepIDs interleaves old builds and this one at random. An ID
// may disappear only through a delete or flush, and never names another issue.
func TestMixedBuildsKeepIDs(t *testing.T) {
	builds := append([]string{""}, oldBuilds(t)...)
	for seed := int64(1); seed <= 4; seed++ {
		_, raw, dbPath := fileApp(t) // swaps os.Stdout, so not in parallel
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewSource(seed))
			meaning := map[string]string{}
			prefix, stopped, worked := "aud", 0, 0
			for step := 0; step < 50; step++ {
				before := storedIDs(t, raw)
				var live []string
				for id := range before {
					if id != "prefix" {
						live = append(live, id)
					}
				}
				exe := builds[rng.Intn(len(builds))]
				args := []string{"create", "--title", fmt.Sprintf("t%d", step), "--type", "epic"}
				if len(live) > 0 {
					target := live[rng.Intn(len(live))]
					switch rng.Intn(9) {
					case 0, 1, 2, 3:
						args = []string{"create", "--title", fmt.Sprintf("t%d", step), "--parent", target}
					case 4, 5:
						args = []string{"delete", target, "--force", "--cascade"}
					case 6:
						args = []string{"close", target, "--cascade"}
					case 7:
						args = []string{"flush"}
					case 8:
						args = []string{"init", "--prefix", []string{"aud", "other"}[rng.Intn(2)]}
					}
				}
				_, stderr, ok := runBuild(t, exe, dbPath, args...)
				after := storedIDs(t, raw)
				label := fmt.Sprintf("step %d: %q %v", step, filepath.Base(exe), args)

				switch {
				case ok && exe != "":
					worked++
				case ok:
				case exe != "" && strings.Contains(stderr, needsNewer):
					stopped++
					if !maps.Equal(before, after) {
						t.Fatalf("%s was stopped but changed %v to %v", label, before, after)
					}
				default:
					t.Fatalf("%s: %s", label, stderr)
				}

				rekeyed := after["prefix"] != prefix
				if rekeyed && exe != "" {
					t.Fatalf("%s changed the prefix", label)
				}
				for id, title := range before {
					if id == "prefix" {
						continue
					}
					if rekeyed {
						id = after["prefix"] + strings.TrimPrefix(id, prefix)
					}
					got, exists := after[id]
					if gone := !exists && (args[0] == "delete" || args[0] == "flush"); got != title && !gone {
						t.Fatalf("%s: %s went from %q to %q", label, id, title, got)
					}
				}
				for id, title := range after {
					if old, seen := meaning[id]; id != "prefix" && seen && old != title {
						t.Fatalf("%s: %s once meant %s, now %s", label, id, old, title)
					}
					meaning[id] = title
				}
				delete(meaning, "prefix")
				prefix = after["prefix"]
			}
			if stopped == 0 || worked == 0 {
				t.Fatalf("old builds were stopped %d times and worked %d times; want both", stopped, worked)
			}
		})
	}
}

// TestLegacyUpgradeRacingOldBuilds upgrades a legacy database with this build
// while an old one starts at the same moment. Only one: two old builds could
// already spoil a legacy database between themselves.
func TestLegacyUpgradeRacingOldBuilds(t *testing.T) {
	builds := oldBuilds(t)
	const workers, rounds = 4, 15
	var databases [workers][rounds]string
	for w := range databases {
		for r := range databases[w] {
			databases[w][r] = legacyDatabase(t)
		}
	}
	var wg sync.WaitGroup
	for w := range databases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r, dbPath := range databases[w] {
				cmd := exec.Command(builds[r%len(builds)], "--db", dbPath, "list")
				if err := cmd.Start(); err != nil {
					t.Error(err)
					return
				}
				if _, stderr, ok := runBuild(t, "", dbPath, "list"); !ok && !strings.Contains(stderr, "database is locked") {
					t.Errorf("this build: %s", stderr)
				}
				_ = cmd.Wait() // it may be stopped; only its effect matters
			}
		}()
	}
	wg.Wait()

	for w := range databases {
		for r, dbPath := range databases[w] {
			a, err := ait.Open(context.Background(), dbPath)
			if err != nil {
				t.Fatalf("%d/%d: cannot open afterwards: %v", w, r, err)
			}
			for id, title := range map[string]string{"old-epic": "E", "old-a": "A", "old-b": "B"} {
				if got := titleOf(t, a, id); got != title {
					t.Errorf("%d/%d: %s resolves to %q, want %q", w, r, id, got, title)
				}
			}
			a.Close()
		}
	}
}

// TestDatabaseRefusesOldBuildStatements replays, without an old binary, the
// statements through which builds up to v1.15.0 could change what an ID means.
func TestDatabaseRefusesOldBuildStatements(t *testing.T) {
	a, raw, _ := fileApp(t)
	epic := createIssue(t, a, "--title", "E", "--type", "epic")
	createIssue(t, a, "--title", "A", "--parent", epic)
	child := createIssue(t, a, "--title", "B", "--parent", epic)
	last := createIssue(t, a, "--title", "C", "--parent", epic)
	runJSONCommand[map[string]any](t, a, []string{"delete", last, "--force"}, nil)

	check := func(when string) {
		t.Helper()
		before := storedIDs(t, raw)
		for name, statements := range map[string][]string{
			"renumber":     {`UPDATE issues SET public_id = public_id || '9' WHERE title = 'B'`},
			"clear":        {`UPDATE issues SET public_id = NULL WHERE title = 'B'`},
			"prefix":       {`UPDATE project_config SET prefix = 'other'`},
			"legacy again": {`CREATE TABLE issues_v2 (id INTEGER PRIMARY KEY)`},
			"reissue": {
				`INSERT INTO issues (type, title, status, parent_id, created_at, updated_at) SELECT 'task', 'new', 'open', id, '', '' FROM issues WHERE title = 'E'`,
				`UPDATE issues SET public_id = (SELECT public_id FROM issues WHERE title = 'E') || '.3' WHERE title = 'new'`,
			},
		} {
			tx, err := raw.Begin()
			if err != nil {
				t.Fatal(err)
			}
			for _, stmt := range statements {
				if err == nil {
					_, err = tx.Exec(stmt)
				}
			}
			tx.Rollback()
			if err == nil {
				t.Errorf("%s: %s was accepted", when, name)
			}
		}
		if after := storedIDs(t, raw); !maps.Equal(before, after) {
			t.Errorf("%s: %v became %v", when, before, after)
		}
	}
	check("created")
	runJSONCommand[map[string]any](t, a, []string{"init", "--prefix", "moved"}, nil)
	check("re-keyed")
	if got := titleOf(t, a, "moved"+strings.TrimPrefix(child, "aud")); got != "B" {
		t.Errorf("%s resolves to %q after the re-key, want B", child, got)
	}
}

func TestNewerDatabaseIsRefusedUntouched(t *testing.T) {
	a, raw, dbPath := fileApp(t)
	createIssue(t, a, "--title", "E", "--type", "epic")
	a.Close()
	rawExec(t, raw, `UPDATE schema_version SET version = version + 1`)
	// Work a refusal must not do: number an issue, switch the journal mode.
	rawExec(t, raw, `INSERT INTO issues (type, title, status, created_at, updated_at) VALUES ('task', 'x', 'open', '', '')`)
	rawExec(t, raw, `PRAGMA journal_mode = DELETE`)
	raw.Close()
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"list"}, {"create", "--title", "y"}, {"init", "--prefix", "other"}, {"flush"}, {"config"},
	} {
		_, stderr, ok := runBuild(t, "", dbPath, args...)
		if ok || !strings.Contains(stderr, `"schema_too_new"`) || !strings.Contains(stderr, "ait self-update") {
			t.Errorf("%v: ok=%v stderr=%s", args, ok, stderr)
		}
		after, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("%v changed the database file", args)
		}
	}
}
