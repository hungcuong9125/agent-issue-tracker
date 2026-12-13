package ait

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var prefixPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func ProjectRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}

	root := cwd
	current := cwd
	for {
		gitPath := filepath.Join(current, ".git")
		if info, err := os.Stat(gitPath); err == nil {
			root = current
			if info.Mode().IsRegular() {
				if mainRoot, ok := mainCheckoutFromGitFile(gitPath); ok {
					root = mainRoot
				}
			}
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}

	return root, nil
}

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

func NormalizePrefix(value string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	normalized = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= '0' && r <= '9':
			return r
		case r == '-' || r == '_' || r == ' ':
			return '-'
		default:
			return '-'
		}
	}, normalized)

	for strings.Contains(normalized, "--") {
		normalized = strings.ReplaceAll(normalized, "--", "-")
	}
	normalized = strings.Trim(normalized, "-")

	if !prefixPattern.MatchString(normalized) {
		return "", &CLIError{Code: "validation", Message: "prefix must contain only lowercase letters, numbers, and hyphens", ExitCode: 65}
	}

	return normalized, nil
}

func DefaultPrefix() (string, error) {
	root, err := ProjectRoot()
	if err != nil {
		return "", err
	}

	return NormalizePrefix(filepath.Base(root))
}

func ensureProjectPrefix(ctx context.Context, db *sql.DB) (string, error) {
	row := db.QueryRowContext(ctx, `SELECT prefix FROM project_config WHERE id = 1`)

	var prefix string
	if err := row.Scan(&prefix); err == nil {
		return prefix, nil
	} else if err != sql.ErrNoRows {
		return "", err
	}

	inferred, err := inferPrefixFromIssues(ctx, db)
	if err != nil {
		return "", err
	}
	if inferred == "" {
		inferred, err = DefaultPrefix()
		if err != nil {
			return "", err
		}
	}

	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO project_config (id, prefix, updated_at) VALUES (1, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET prefix = project_config.prefix, updated_at = project_config.updated_at`,
		inferred,
		NowUTC(),
	); err != nil {
		return "", err
	}

	row = db.QueryRowContext(ctx, `SELECT prefix FROM project_config WHERE id = 1`)
	if err := row.Scan(&prefix); err != nil {
		return "", err
	}

	return prefix, nil
}

func setProjectPrefix(ctx context.Context, db *sql.DB, prefix string) (string, error) {
	normalized, err := NormalizePrefix(prefix)
	if err != nil {
		return "", err
	}

	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO project_config (id, prefix, updated_at) VALUES (1, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET prefix = excluded.prefix, updated_at = excluded.updated_at`,
		normalized,
		NowUTC(),
	); err != nil {
		return "", err
	}

	return normalized, nil
}

func inferPrefixFromIssues(ctx context.Context, db *sql.DB) (string, error) {
	row := db.QueryRowContext(
		ctx,
		`SELECT public_id
		 FROM issues
		 WHERE parent_id IS NULL
		   AND public_id IS NOT NULL
		   AND public_id != ''
		 ORDER BY created_at ASC, id ASC
		 LIMIT 1`,
	)

	var publicID string
	if err := row.Scan(&publicID); err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}

	rootID := publicID
	if dot := strings.IndexByte(rootID, '.'); dot >= 0 {
		rootID = rootID[:dot]
	}

	cut := strings.LastIndex(rootID, "-")
	if cut <= 0 {
		return "", nil
	}

	prefix := rootID[:cut]
	if !prefixPattern.MatchString(prefix) {
		return "", nil
	}

	return prefix, nil
}

func (a *App) ensureProjectPrefix(ctx context.Context) (string, error) {
	return ensureProjectPrefix(ctx, a.db)
}

func (a *App) setProjectPrefix(ctx context.Context, prefix string) (string, error) {
	return setProjectPrefix(ctx, a.db, prefix)
}
