package ait

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found on PATH")
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=ait test",
		"GIT_AUTHOR_EMAIL=ait@example.com",
		"GIT_COMMITTER_NAME=ait test",
		"GIT_COMMITTER_EMAIL=ait@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func sameDir(t *testing.T, got, want string) {
	t.Helper()
	gotResolved, err := filepath.EvalSymlinks(got)
	if err != nil {
		t.Fatalf("resolve %q: %v", got, err)
	}
	wantResolved, err := filepath.EvalSymlinks(want)
	if err != nil {
		t.Fatalf("resolve %q: %v", want, err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("ProjectRoot() = %q, want %q", gotResolved, wantResolved)
	}
}

func TestProjectRootInLinkedWorktree(t *testing.T) {
	requireGit(t)

	mainDir := filepath.Join(t.TempDir(), "main")
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, mainDir, "init")
	runGit(t, mainDir, "commit", "--allow-empty", "-m", "init")

	worktreeDir := filepath.Join(t.TempDir(), "worktree")
	runGit(t, mainDir, "worktree", "add", "-b", "wt-branch", worktreeDir)

	projectDir := filepath.Join(worktreeDir, "nested")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(projectDir)

	got, err := ProjectRoot()
	if err != nil {
		t.Fatal(err)
	}
	sameDir(t, got, mainDir)
}

func TestProjectRootPlainRepository(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(repoDir, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)

	got, err := ProjectRoot()
	if err != nil {
		t.Fatal(err)
	}
	sameDir(t, got, repoDir)
}

func TestProjectRootRelativeGitdirFile(t *testing.T) {
	tmp := t.TempDir()
	mainDir := filepath.Join(tmp, "main")
	worktreeDir := filepath.Join(tmp, "worktree")

	if err := os.MkdirAll(filepath.Join(mainDir, ".git", "worktrees", "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(worktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	gitFile := filepath.Join(worktreeDir, ".git")
	relative := filepath.Join("..", "main", ".git", "worktrees", "wt")
	if err := os.WriteFile(gitFile, []byte("gitdir: "+relative+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(worktreeDir)

	got, err := ProjectRoot()
	if err != nil {
		t.Fatal(err)
	}
	sameDir(t, got, mainDir)
}

func TestProjectRootMalformedGitFileFallsBack(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".git"), []byte("not a gitdir pointer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repoDir)

	got, err := ProjectRoot()
	if err != nil {
		t.Fatal(err)
	}
	sameDir(t, got, repoDir)
}
