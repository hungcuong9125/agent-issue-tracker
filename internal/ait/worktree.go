package ait

import (
	"os"
	"path/filepath"
	"strings"
)

// mainCheckoutFromGitFile resolves the .git file of a linked git worktree to
// the main checkout, so every worktree shares one .ait/ait.db. Every check must
// pass before the main checkout is trusted: a stale, forged or nested pointer
// reports false, and ProjectRoot() then keeps the directory ait was run in
// rather than reaching for another repository's database.
func mainCheckoutFromGitFile(gitFilePath string) (string, bool) {
	data, err := os.ReadFile(gitFilePath)
	if err != nil {
		return "", false
	}

	const prefix = "gitdir:"
	line := strings.TrimSpace(string(data))
	if !strings.HasPrefix(line, prefix) {
		return "", false
	}

	resolvedGitFile, err := filepath.EvalSymlinks(gitFilePath)
	if err != nil {
		resolvedGitFile = filepath.Clean(gitFilePath)
	}

	gitdir := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if gitdir == "" {
		return "", false
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(filepath.Dir(resolvedGitFile), gitdir)
	}
	gitdir = filepath.Clean(gitdir)

	// Exactly <root>/.git/worktrees/<name>: a submodule's modules/<name> under a
	// worktree and a bare repo's <repo>.git/worktrees/<name> are both one level
	// deeper or named differently and must not resolve.
	if filepath.Base(filepath.Dir(gitdir)) != "worktrees" ||
		filepath.Base(filepath.Dir(filepath.Dir(gitdir))) != ".git" {
		return "", false
	}

	root := filepath.Dir(filepath.Dir(filepath.Dir(gitdir)))
	if root == "" || root == "." || filepath.Dir(root) == root {
		return "", false
	}

	info, err := os.Stat(gitdir)
	if err != nil || !info.IsDir() {
		return "", false
	}

	// git records the worktree's own .git path in <gitdir>/gitdir. Without that
	// back-pointer, or with one naming another file, the layout is not a linked
	// worktree of this repository.
	backPointer, err := os.ReadFile(filepath.Join(gitdir, "gitdir"))
	if err != nil {
		return "", false
	}
	backRef := strings.TrimSpace(string(backPointer))
	if backRef == "" {
		return "", false
	}
	if !filepath.IsAbs(backRef) {
		backRef = filepath.Join(gitdir, backRef)
	}
	backResolved, err := filepath.EvalSymlinks(backRef)
	if err != nil || backResolved != resolvedGitFile {
		return "", false
	}

	mainGit, err := os.Stat(filepath.Join(root, ".git"))
	if err != nil || !mainGit.IsDir() {
		return "", false
	}

	return root, true
}
