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

// writeLinkedWorktree writes the layout git itself creates for a linked
// worktree: <root>/.git (directory), <root>/.git/worktrees/<name>/gitdir (the
// back-pointer to the worktree's .git file) and <worktree>/.git (the gitdir
// pointer). It returns the gitdir directory.
func writeLinkedWorktree(t *testing.T, root, worktree, name string) string {
	t.Helper()

	gitdir := filepath.Join(root, ".git", "worktrees", name)
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	gitFile := filepath.Join(worktree, ".git")
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(gitFile+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitFile, []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return gitdir
}

// requireFallback asserts that ProjectRoot() refuses a worktree pointer and
// keeps the directory the command ran in, so no phantom project root (and no
// phantom .ait/) is created elsewhere.
func requireFallback(t *testing.T, dir string) {
	t.Helper()

	t.Chdir(dir)
	got, err := ProjectRoot()
	if err != nil {
		t.Fatal(err)
	}
	sameDir(t, got, dir)
}

func TestProjectRootRelativeGitdirFile(t *testing.T) {
	tmp := t.TempDir()
	mainDir := filepath.Join(tmp, "main")
	worktreeDir := filepath.Join(tmp, "worktree")

	gitdir := filepath.Join(mainDir, ".git", "worktrees", "wt")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(worktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	gitFile := filepath.Join(worktreeDir, ".git")
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(gitFile+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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

func TestProjectRootCRLFGitFile(t *testing.T) {
	tmp := t.TempDir()
	mainDir := filepath.Join(tmp, "main")
	worktreeDir := filepath.Join(tmp, "worktree")
	gitdir := writeLinkedWorktree(t, mainDir, worktreeDir, "wt")

	// Editors and Windows shells rewrite the pointer with CRLF line endings.
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(filepath.Join(worktreeDir, ".git")+"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, ".git"), []byte("gitdir: "+gitdir+"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	nested := filepath.Join(worktreeDir, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)

	got, err := ProjectRoot()
	if err != nil {
		t.Fatal(err)
	}
	sameDir(t, got, mainDir)
}

func TestProjectRootStaleWorktreePointerFallsBack(t *testing.T) {
	tmp := t.TempDir()
	mainDir := filepath.Join(tmp, "main")
	worktreeDir := filepath.Join(tmp, "worktree")

	if err := os.MkdirAll(filepath.Join(mainDir, ".git", "worktrees"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(worktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// `git worktree remove` deleted the entry but the pointer survived.
	gone := filepath.Join(mainDir, ".git", "worktrees", "gone")
	gitFile := filepath.Join(worktreeDir, ".git")
	if err := os.WriteFile(gitFile, []byte("gitdir: "+gone+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireFallback(t, worktreeDir)

	// A regular file where the worktree gitdir should be is not a gitdir.
	if err := os.WriteFile(gone, []byte("gitdir: "+gitFile+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireFallback(t, worktreeDir)
}

func TestProjectRootUnverifiedBackPointerFallsBack(t *testing.T) {
	tmp := t.TempDir()
	mainDir := filepath.Join(tmp, "main")
	worktreeDir := filepath.Join(tmp, "worktree")

	gitdir := filepath.Join(mainDir, ".git", "worktrees", "wt")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(worktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// No <gitdir>/gitdir back-pointer at all.
	requireFallback(t, worktreeDir)

	// A back-pointer naming another worktree's .git file: a forged pointer must
	// not be able to reach this repository's shared DB.
	otherGitFile := filepath.Join(tmp, "other", ".git")
	if err := os.MkdirAll(filepath.Dir(otherGitFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherGitFile, []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(otherGitFile+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireFallback(t, worktreeDir)

	// An empty back-pointer.
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(" \n\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireFallback(t, worktreeDir)
}

func TestProjectRootSubmoduleInsideWorktreeFallsBack(t *testing.T) {
	tmp := t.TempDir()
	mainDir := filepath.Join(tmp, "main")
	worktreeDir := filepath.Join(tmp, "worktree")
	gitdir := writeLinkedWorktree(t, mainDir, worktreeDir, "wt")

	// <main>/.git/worktrees/<wt>/modules/<submod> belongs to a submodule checked
	// out inside the linked worktree, not to the worktree itself.
	subGitdir := filepath.Join(gitdir, "modules", "submod")
	if err := os.MkdirAll(subGitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subGitdir, "gitdir"), []byte(filepath.Join(worktreeDir, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, ".git"), []byte("gitdir: "+subGitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireFallback(t, worktreeDir)
}

func TestProjectRootBareRepoWorktreeFallsBack(t *testing.T) {
	tmp := t.TempDir()
	bareRepo := filepath.Join(tmp, "repo.git")
	worktreeDir := filepath.Join(tmp, "worktree")

	gitdir := filepath.Join(bareRepo, "worktrees", "wt")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(worktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(filepath.Join(worktreeDir, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireFallback(t, worktreeDir)
}

func TestProjectRootFilesystemRootPointerFallsBack(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// This pointer collapses the main checkout to "/", which must never be
	// treated as a project root.
	pointer := string(filepath.Separator) + filepath.Join(".git", "worktrees", "wt")
	if err := os.WriteFile(filepath.Join(repoDir, ".git"), []byte("gitdir: "+pointer+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireFallback(t, repoDir)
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
