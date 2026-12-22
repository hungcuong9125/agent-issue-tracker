package ait

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"strings"
)

type App struct {
	db      *sql.DB
	q       querier // db, or the open tx inside withTx
	dbPath  string
	created bool // db file (or in-memory db) did not exist before this session opened it
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// withTx runs fn against an App bound to one write transaction (BEGIN
// IMMEDIATE via the DSN). Nested calls reuse the outer transaction.
func (a *App) withTx(ctx context.Context, fn func(tx *App) error) error {
	if _, nested := a.q.(*sql.Tx); nested {
		return fn(a)
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(&App{db: a.db, q: tx, dbPath: a.dbPath, created: a.created}); err != nil {
		return err
	}
	return tx.Commit()
}

// sqliteDSN carries the per-connection pragmas and the immediate tx lock so
// every pooled connection gets them, not just the first.
func sqliteDSN(dbPath string) string {
	sep := "?"
	if strings.Contains(dbPath, "?") {
		sep = "&"
	}
	return dbPath + sep + "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"
}

func Open(ctx context.Context, dbPath string) (*App, error) {
	if dbPath == "" {
		var err error
		dbPath, err = DatabasePath()
		if err != nil {
			return nil, err
		}
	}

	created := false
	if dbPath == ":memory:" {
		// Keep all queries on a single connection so they share the same
		// in-memory database. Safe now that no code path calls a.db while
		// holding an open transaction. An in-memory database is always fresh.
		created = true
	} else {
		// Whether the database file already exists, so init can report
		// whether it bootstrapped a new project or reopened an existing one.
		if _, statErr := os.Stat(dbPath); os.IsNotExist(statErr) {
			created = true
		}

		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, err
		}
	}

	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return nil, err
	}

	if dbPath == ":memory:" {
		db.SetMaxOpenConns(1)
	}

	// Before the first statement that could write, the journal mode included.
	if _, err := currentSchemaVersion(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode = WAL;`); err != nil {
		db.Close()
		return nil, err
	}
	app := &App{db: db, q: db, dbPath: dbPath, created: created}
	if err := app.ensureSchema(ctx); err != nil {
		db.Close()
		return nil, err
	}

	return app, nil
}

// RequireInitialised returns the "uninitialised" error when the database file
// behind dbPath does not exist yet. main calls this before Open for every
// command except init, so a query like `ait list` in a fresh project refuses
// with a pointer to `ait init` instead of silently bootstrapping a database.
// The error contract (code "uninitialised", exit 1, message shape) matches
// ant's, so an agent hopping between the two tools sees the same signal.
// An empty dbPath resolves to the default project location; ":memory:"
// databases are always fresh, so they are exempt.
func RequireInitialised(dbPath string) error {
	if dbPath == ":memory:" {
		return nil
	}
	if dbPath == "" {
		var err error
		dbPath, err = DatabasePath()
		if err != nil {
			return err
		}
	}
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return &CLIError{
			Code:     "uninitialised",
			Message:  fmt.Sprintf("no ait database at %s — run 'ait init' first", dbPath),
			ExitCode: 1,
		}
	} else if err != nil {
		return err
	}
	return nil
}

func (a *App) Close() error {
	if a == nil || a.db == nil {
		return nil
	}
	return a.db.Close()
}

func issueSelectColumns(alias string) string {
	return fmt.Sprintf(
		`%s.public_id, %s.type, %s.title, %s.description, %s.status, parent.public_id, %s.priority, %s.claimed_by, %s.claimed_at, %s.created_at, %s.updated_at, %s.closed_at`,
		alias, alias, alias, alias, alias, alias, alias, alias, alias, alias, alias,
	)
}

func issueRefSelectColumns(alias string) string {
	return fmt.Sprintf(`%s.public_id, %s.title, %s.status, %s.type, %s.priority`, alias, alias, alias, alias, alias)
}

func (a *App) resolveIssueID(ctx context.Context, key string) (int64, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return 0, &CLIError{Code: "validation", Message: "issue id is required", ExitCode: 65}
	}

	var internalID int64
	row := a.q.QueryRowContext(ctx, `SELECT id FROM issues WHERE public_id = ?`, key)
	if err := row.Scan(&internalID); err == nil {
		return internalID, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	row = a.q.QueryRowContext(ctx, `SELECT id FROM issues WHERE legacy_id = ?`, key)
	if err := row.Scan(&internalID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, &CLIError{Code: "not_found", Message: fmt.Sprintf("issue %s not found", key), ExitCode: 66}
		}
		return 0, err
	}

	return internalID, nil
}

func (a *App) fetchIssue(ctx context.Context, key string) (Issue, error) {
	internalID, err := a.resolveIssueID(ctx, key)
	if err != nil {
		return Issue{}, err
	}
	return a.fetchIssueByInternalID(ctx, internalID)
}

func (a *App) fetchIssueByInternalID(ctx context.Context, internalID int64) (Issue, error) {
	row := a.q.QueryRowContext(
		ctx,
		fmt.Sprintf(
			`SELECT %s
			 FROM issues i
			 LEFT JOIN issues parent ON parent.id = i.parent_id
			 WHERE i.id = ?`,
			issueSelectColumns("i"),
		),
		internalID,
	)
	iss, err := scanIssue(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Issue{}, &CLIError{Code: "not_found", Message: fmt.Sprintf("issue %d not found", internalID), ExitCode: 66}
		}
		return Issue{}, err
	}
	return iss, nil
}

func (a *App) fetchIssueRef(ctx context.Context, key string) (IssueRef, error) {
	internalID, err := a.resolveIssueID(ctx, key)
	if err != nil {
		return IssueRef{}, err
	}
	return a.fetchIssueRefByInternalID(ctx, internalID)
}

func (a *App) fetchIssueRefByInternalID(ctx context.Context, internalID int64) (IssueRef, error) {
	row := a.q.QueryRowContext(
		ctx,
		fmt.Sprintf(`SELECT %s FROM issues i WHERE i.id = ?`, issueRefSelectColumns("i")),
		internalID,
	)
	var ref IssueRef
	if err := row.Scan(&ref.ID, &ref.Title, &ref.Status, &ref.Type, &ref.Priority); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return IssueRef{}, &CLIError{Code: "not_found", Message: fmt.Sprintf("issue %d not found", internalID), ExitCode: 66}
		}
		return IssueRef{}, err
	}
	return ref, nil
}

func (a *App) fetchChildren(ctx context.Context, parentID int64) ([]Issue, error) {
	return a.queryIssues(
		ctx,
		fmt.Sprintf(
			`SELECT %s
			 FROM issues i
			 LEFT JOIN issues parent ON parent.id = i.parent_id
			 WHERE i.parent_id = ?
			 ORDER BY i.created_at ASC, i.id ASC`,
			issueSelectColumns("i"),
		),
		parentID,
	)
}

func (a *App) fetchBlockers(ctx context.Context, id int64) ([]IssueRef, error) {
	rows, err := a.q.QueryContext(
		ctx,
		fmt.Sprintf(
			`SELECT %s
		 FROM issue_dependencies d
		 JOIN issues i ON i.id = d.blocker_id
		 WHERE d.blocked_id = ?
		 ORDER BY i.created_at ASC, i.id ASC`,
			issueRefSelectColumns("i"),
		),
		id,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanIssueRefs(rows)
}

func (a *App) fetchBlocks(ctx context.Context, id int64) ([]IssueRef, error) {
	rows, err := a.q.QueryContext(
		ctx,
		fmt.Sprintf(
			`SELECT %s
		 FROM issue_dependencies d
		 JOIN issues i ON i.id = d.blocked_id
		 WHERE d.blocker_id = ?
		 ORDER BY i.created_at ASC, i.id ASC`,
			issueRefSelectColumns("i"),
		),
		id,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanIssueRefs(rows)
}

func (a *App) fetchNotes(ctx context.Context, issueID int64) ([]Note, error) {
	rows, err := a.q.QueryContext(
		ctx,
		`SELECT n.id, i.public_id, n.body, n.created_at
		 FROM issue_notes n
		 JOIN issues i ON i.id = n.issue_id
		 WHERE n.issue_id = ?
		 ORDER BY n.created_at ASC, n.id ASC`,
		issueID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Note, 0)
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.ID, &n.IssueID, &n.Body, &n.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, n)
	}
	return items, rows.Err()
}

func (a *App) queryIssues(ctx context.Context, query string, params ...any) ([]Issue, error) {
	rows, err := a.q.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Issue, 0)
	for rows.Next() {
		iss, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, iss)
	}
	return items, rows.Err()
}

func (a *App) queryIssueRefs(ctx context.Context, query string, params ...any) ([]IssueRef, error) {
	rows, err := a.q.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanIssueRefs(rows)
}

func (a *App) readyIssues(ctx context.Context, typeFilter string) ([]Issue, error) {
	query := fmt.Sprintf(
		`SELECT %s
		 FROM issues i
		 LEFT JOIN issues parent ON parent.id = i.parent_id
		 WHERE i.status IN (?, ?)
		   AND NOT EXISTS (
		     SELECT 1
		     FROM issue_dependencies d
		     JOIN issues blockers ON blockers.id = d.blocker_id
		     WHERE d.blocked_id = i.id
		       AND blockers.status != ?
		   )
		   AND NOT EXISTS (
		     SELECT 1
		     FROM issue_dependencies pd
		     JOIN issues pblockers ON pblockers.id = pd.blocker_id
		     WHERE pd.blocked_id = i.parent_id
		       AND pblockers.status != ?
		   )`,
		issueSelectColumns("i"),
	)
	params := []any{StatusOpen, StatusInProgress, StatusClosed, StatusClosed}
	if typeFilter != "" {
		query += ` AND i.type = ?`
		params = append(params, typeFilter)
	}
	query += ` ORDER BY i.priority ASC, i.created_at ASC, i.id ASC`
	return a.queryIssues(ctx, query, params...)
}

func (a *App) readyIssueRefs(ctx context.Context, typeFilter string) ([]IssueRef, error) {
	query := fmt.Sprintf(
		`SELECT %s
		 FROM issues i
		 WHERE i.status IN (?, ?)
		   AND NOT EXISTS (
		     SELECT 1
		     FROM issue_dependencies d
		     JOIN issues blockers ON blockers.id = d.blocker_id
		     WHERE d.blocked_id = i.id
		       AND blockers.status != ?
		   )
		   AND NOT EXISTS (
		     SELECT 1
		     FROM issue_dependencies pd
		     JOIN issues pblockers ON pblockers.id = pd.blocker_id
		     WHERE pd.blocked_id = i.parent_id
		       AND pblockers.status != ?
		   )`,
		issueRefSelectColumns("i"),
	)
	params := []any{StatusOpen, StatusInProgress, StatusClosed, StatusClosed}
	if typeFilter != "" {
		query += ` AND i.type = ?`
		params = append(params, typeFilter)
	}
	query += ` ORDER BY i.priority ASC, i.created_at ASC, i.id ASC`
	return a.queryIssueRefs(ctx, query, params...)
}

func (a *App) fetchAllDescendants(ctx context.Context, parentID int64) ([]Issue, error) {
	children, err := a.fetchChildren(ctx, parentID)
	if err != nil {
		return nil, err
	}
	all := make([]Issue, 0, len(children))
	for _, child := range children {
		all = append(all, child)
		internalID, err := a.resolveIssueID(ctx, child.ID)
		if err != nil {
			return nil, err
		}
		grandchildren, err := a.fetchAllDescendants(ctx, internalID)
		if err != nil {
			return nil, err
		}
		all = append(all, grandchildren...)
	}
	return all, nil
}

func (a *App) isReachable(ctx context.Context, fromID, toID int64) (bool, error) {
	visited := map[int64]bool{fromID: true}
	queue := []int64{fromID}

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]

		rows, err := a.q.QueryContext(ctx,
			`SELECT blocker_id FROM issue_dependencies WHERE blocked_id = ?`, current)
		if err != nil {
			return false, err
		}

		for rows.Next() {
			var blockerID int64
			if err := rows.Scan(&blockerID); err != nil {
				rows.Close()
				return false, err
			}
			if blockerID == toID {
				rows.Close()
				return true, nil
			}
			if !visited[blockerID] {
				visited[blockerID] = true
				queue = append(queue, blockerID)
			}
		}
		if err := rows.Close(); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (a *App) buildDependencyTree(ctx context.Context, ref IssueRef, seen map[string]bool) (DependencyTree, error) {
	if seen[ref.ID] {
		return DependencyTree{
			Issue:  ref,
			Cycles: []string{ref.ID},
		}, nil
	}

	nextSeen := make(map[string]bool, len(seen)+1)
	for k, v := range seen {
		nextSeen[k] = v
	}
	nextSeen[ref.ID] = true

	internalID, err := a.resolveIssueID(ctx, ref.ID)
	if err != nil {
		return DependencyTree{}, err
	}

	blockers, err := a.fetchBlockers(ctx, internalID)
	if err != nil {
		return DependencyTree{}, err
	}

	tree := DependencyTree{Issue: ref, Blockers: make([]DependencyTree, 0)}
	for _, blocker := range blockers {
		child, err := a.buildDependencyTree(ctx, blocker, nextSeen)
		if err != nil {
			return DependencyTree{}, err
		}
		tree.Blockers = append(tree.Blockers, child)
	}
	return tree, nil
}

func DatabasePath() (string, error) {
	root, err := ProjectRoot()
	if err != nil {
		return "", err
	}

	return filepath.Join(root, ".ait", "ait.db"), nil
}

func (a *App) ensureSchema(ctx context.Context) error {
	legacy, err := usesLegacyIssueSchema(ctx, a.db)
	if err != nil {
		return err
	}
	if legacy {
		if err := migrateLegacySchema(ctx, a.db); err != nil {
			return err
		}
	}

	if err := runMigrations(ctx, a.db); err != nil {
		return err
	}

	prefix, err := a.ensureProjectPrefix(ctx)
	if err != nil {
		return err
	}

	// Only a database with unnumbered issues needs the write lock here.
	var missing bool
	if err := a.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM issues WHERE public_id IS NULL OR public_id = '')`,
	).Scan(&missing); err != nil || !missing {
		return err
	}
	return a.withTx(ctx, func(tx *App) error {
		_, err := tx.assignMissingPublicIDs(ctx, prefix)
		return err
	})
}

func dependencyAlreadyExists(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "unique")
}

func usesLegacyIssueSchema(ctx context.Context, db querier) (bool, error) {
	if !tableExists(ctx, db, "issues") {
		return false, nil
	}

	rows, err := db.QueryContext(ctx, `PRAGMA table_info(issues)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	var hasPublicID bool
	var usesTextID bool

	for rows.Next() {
		var (
			cid        int
			name       string
			columnType string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultVal, &pk); err != nil {
			return false, err
		}
		if name == "public_id" {
			hasPublicID = true
		}
		if name == "id" && strings.EqualFold(columnType, "TEXT") {
			usesTextID = true
		}
	}

	if err := rows.Err(); err != nil {
		return false, err
	}

	return usesTextID && !hasPublicID, nil
}

func tableExists(ctx context.Context, db querier, name string) bool {
	row := db.QueryRowContext(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?`, name)
	var found int
	return row.Scan(&found) == nil
}

func migrateLegacySchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Another process may have converted the database while we waited for the
	// lock; converting twice would overwrite legacy_id with integer ids.
	if legacy, err := usesLegacyIssueSchema(ctx, tx); err != nil || !legacy {
		return err
	}

	statements := []string{
		`CREATE TABLE issues_v2 (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			legacy_id TEXT UNIQUE,
			public_id TEXT UNIQUE,
			type TEXT NOT NULL CHECK (type IN ('task', 'epic', 'initiative')),
			title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL CHECK (status IN ('open', 'in_progress', 'closed', 'cancelled')),
			parent_id INTEGER NULL,
			priority TEXT NOT NULL DEFAULT 'P2' CHECK (priority IN ('P0', 'P1', 'P2', 'P3', 'P4')),
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			closed_at TEXT NULL,
			FOREIGN KEY (parent_id) REFERENCES issues_v2(id)
		);`,
		`CREATE TABLE issue_dependencies_v2 (
			blocked_id INTEGER NOT NULL,
			blocker_id INTEGER NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (blocked_id, blocker_id),
			FOREIGN KEY (blocked_id) REFERENCES issues_v2(id) ON DELETE CASCADE,
			FOREIGN KEY (blocker_id) REFERENCES issues_v2(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE issue_notes_v2 (
			id TEXT PRIMARY KEY,
			issue_id INTEGER NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			FOREIGN KEY (issue_id) REFERENCES issues_v2(id) ON DELETE CASCADE
		);`,
	}

	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}

	type pendingParent struct {
		internalID int64
		legacyID   string
	}

	legacyToInternal := make(map[string]int64)
	parentUpdates := make([]pendingParent, 0)

	rows, err := tx.QueryContext(
		ctx,
		`SELECT id, type, title, description, status, parent_id, priority, created_at, updated_at, closed_at
		 FROM issues
		 ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return err
	}

	for rows.Next() {
		var (
			legacyID    string
			issueType   string
			title       string
			description string
			status      string
			parentID    sql.NullString
			priority    string
			createdAt   string
			updatedAt   string
			closedAt    sql.NullString
		)
		if err := rows.Scan(&legacyID, &issueType, &title, &description, &status, &parentID, &priority, &createdAt, &updatedAt, &closedAt); err != nil {
			rows.Close()
			return err
		}

		result, err := tx.ExecContext(
			ctx,
			`INSERT INTO issues_v2 (legacy_id, public_id, type, title, description, status, parent_id, priority, created_at, updated_at, closed_at)
			 VALUES (?, NULL, ?, ?, ?, ?, NULL, ?, ?, ?, ?)`,
			legacyID,
			issueType,
			title,
			description,
			status,
			priority,
			createdAt,
			updatedAt,
			closedAt,
		)
		if err != nil {
			rows.Close()
			return err
		}

		internalID, err := result.LastInsertId()
		if err != nil {
			rows.Close()
			return err
		}

		legacyToInternal[legacyID] = internalID
		if parentID.Valid {
			parentUpdates = append(parentUpdates, pendingParent{internalID: internalID, legacyID: parentID.String})
		}
	}

	if err := rows.Close(); err != nil {
		return err
	}

	for _, update := range parentUpdates {
		parentInternalID, ok := legacyToInternal[update.legacyID]
		if !ok {
			return fmt.Errorf("legacy parent %s was not found during migration", update.legacyID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE issues_v2 SET parent_id = ? WHERE id = ?`, parentInternalID, update.internalID); err != nil {
			return err
		}
	}

	dependencyRows, err := tx.QueryContext(ctx, `SELECT blocked_id, blocker_id, created_at FROM issue_dependencies`)
	if err != nil {
		return err
	}
	for dependencyRows.Next() {
		var blockedLegacyID, blockerLegacyID, createdAt string
		if err := dependencyRows.Scan(&blockedLegacyID, &blockerLegacyID, &createdAt); err != nil {
			dependencyRows.Close()
			return err
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO issue_dependencies_v2 (blocked_id, blocker_id, created_at) VALUES (?, ?, ?)`,
			legacyToInternal[blockedLegacyID],
			legacyToInternal[blockerLegacyID],
			createdAt,
		); err != nil {
			dependencyRows.Close()
			return err
		}
	}
	if err := dependencyRows.Close(); err != nil {
		return err
	}

	noteRows, err := tx.QueryContext(ctx, `SELECT id, issue_id, body, created_at FROM issue_notes`)
	if err != nil {
		return err
	}
	for noteRows.Next() {
		var noteID, legacyIssueID, body, createdAt string
		if err := noteRows.Scan(&noteID, &legacyIssueID, &body, &createdAt); err != nil {
			noteRows.Close()
			return err
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO issue_notes_v2 (id, issue_id, body, created_at) VALUES (?, ?, ?, ?)`,
			noteID,
			legacyToInternal[legacyIssueID],
			body,
			createdAt,
		); err != nil {
			noteRows.Close()
			return err
		}
	}
	if err := noteRows.Close(); err != nil {
		return err
	}

	cleanupStatements := []string{
		`DROP TABLE issue_notes;`,
		`DROP TABLE issue_dependencies;`,
		`DROP TABLE issues;`,
		`ALTER TABLE issues_v2 RENAME TO issues;`,
		`ALTER TABLE issue_dependencies_v2 RENAME TO issue_dependencies;`,
		`ALTER TABLE issue_notes_v2 RENAME TO issue_notes;`,
		reserveLegacyUpgradeTable,
	}

	for _, stmt := range cleanupStatements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// FlushResult is the JSON response returned by the flush command.
type FlushResult struct {
	DryRun  bool       `json:"dry_run"`
	Flushed []IssueRef `json:"flushed"`
	Skipped []IssueRef `json:"skipped"`
}

type flushableTree struct {
	rootInternalID int64
	rootRef        IssueRef
	descendants    []Issue
}

// flushTerminalIssues deletes all root-level closed/cancelled issues
// whose entire descendant tree is also closed/cancelled. Children are
// removed via ON DELETE CASCADE. Issues with live descendants are skipped.
// Before deleting, it records the flushed issues in flush_history.
func (a *App) flushTerminalIssues(ctx context.Context, dryRun bool, summary string) (FlushResult, error) {
	if dryRun {
		return a.flushTerminalIssuesIn(ctx, true, summary)
	}
	var result FlushResult
	err := a.withTx(ctx, func(tx *App) error {
		var err error
		result, err = tx.flushTerminalIssuesIn(ctx, false, summary)
		return err
	})
	if err != nil {
		return FlushResult{}, err
	}
	return result, nil
}

// flushTerminalIssuesIn selects, records and deletes on a.q; a live flush
// runs it inside one transaction so history and deletes commit together.
func (a *App) flushTerminalIssuesIn(ctx context.Context, dryRun bool, summary string) (FlushResult, error) {
	// Find closed/cancelled root issues (no parent).
	roots, err := a.queryIssueRefs(ctx,
		fmt.Sprintf(
			`SELECT %s FROM issues i WHERE i.status IN (?, ?) AND i.parent_id IS NULL ORDER BY i.created_at ASC, i.id ASC`,
			issueRefSelectColumns("i"),
		),
		StatusClosed, StatusCancelled,
	)
	if err != nil {
		return FlushResult{}, err
	}

	result := FlushResult{
		DryRun:  dryRun,
		Flushed: make([]IssueRef, 0),
		Skipped: make([]IssueRef, 0),
	}

	var trees []flushableTree

	for _, root := range roots {
		internalID, err := a.resolveIssueID(ctx, root.ID)
		if err != nil {
			return FlushResult{}, err
		}

		allTerminal, err := a.allDescendantsTerminal(ctx, internalID)
		if err != nil {
			return FlushResult{}, err
		}
		if !allTerminal {
			result.Skipped = append(result.Skipped, root)
			continue
		}

		descendants, err := a.fetchAllDescendants(ctx, internalID)
		if err != nil {
			return FlushResult{}, err
		}

		result.Flushed = append(result.Flushed, root)
		for _, d := range descendants {
			result.Flushed = append(result.Flushed, IssueRef{
				ID: d.ID, Title: d.Title, Status: d.Status, Type: d.Type, Priority: d.Priority,
			})
		}

		trees = append(trees, flushableTree{
			rootInternalID: internalID,
			rootRef:        root,
			descendants:    descendants,
		})
	}

	if dryRun || len(trees) == 0 {
		return result, nil
	}

	// Record history before deleting.
	if err := a.recordFlushHistory(ctx, summary, trees); err != nil {
		return FlushResult{}, err
	}

	// Delete trees bottom-up.
	for _, tree := range trees {
		for i := len(tree.descendants) - 1; i >= 0; i-- {
			descID, err := a.resolveIssueID(ctx, tree.descendants[i].ID)
			if err != nil {
				return FlushResult{}, err
			}
			if _, err := a.q.ExecContext(ctx, `DELETE FROM issues WHERE id = ?`, descID); err != nil {
				return FlushResult{}, err
			}
		}
		if _, err := a.q.ExecContext(ctx, `DELETE FROM issues WHERE id = ?`, tree.rootInternalID); err != nil {
			return FlushResult{}, err
		}
	}

	return result, nil
}

// DeleteResult is the JSON response returned by the delete command.
type DeleteResult struct {
	Deleted []IssueRef `json:"deleted"`
}

// deleteIssueTree permanently removes an issue and, when cascade is set, its
// entire descendant subtree. Deletion runs bottom-up so the parent_id foreign
// key (which has no ON DELETE action) is never violated; notes and dependency
// links are removed by their own ON DELETE CASCADE. Unlike flush, this records
// nothing — delete is the deliberate "this should never have existed" escape
// hatch, not housekeeping of completed work.
func (a *App) deleteIssueTree(ctx context.Context, internalID int64, cascade bool) (DeleteResult, error) {
	var result DeleteResult
	err := a.withTx(ctx, func(tx *App) error {
		var err error
		result, err = tx.deleteIssueTreeIn(ctx, internalID, cascade)
		return err
	})
	if err != nil {
		return DeleteResult{}, err
	}
	return result, nil
}

func (a *App) deleteIssueTreeIn(ctx context.Context, internalID int64, cascade bool) (DeleteResult, error) {
	result := DeleteResult{Deleted: make([]IssueRef, 0)}

	root, err := a.fetchIssueRefByInternalID(ctx, internalID)
	if err != nil {
		return DeleteResult{}, err
	}

	// fetchAllDescendants returns nodes parent-before-child (pre-order).
	descendants, err := a.fetchAllDescendants(ctx, internalID)
	if err != nil {
		return DeleteResult{}, err
	}

	if len(descendants) > 0 && !cascade {
		return DeleteResult{}, &CLIError{
			Code:     "validation",
			Message:  fmt.Sprintf("issue %s has %d descendant issue(s); pass --cascade to delete the whole subtree", root.ID, len(descendants)),
			ExitCode: 65,
		}
	}

	// Resolve descendant internal IDs up front, then delete deepest-first so a
	// parent is never removed while a child still references it.
	descIDs := make([]int64, 0, len(descendants))
	for _, d := range descendants {
		descID, err := a.resolveIssueID(ctx, d.ID)
		if err != nil {
			return DeleteResult{}, err
		}
		descIDs = append(descIDs, descID)
	}

	for i := len(descIDs) - 1; i >= 0; i-- {
		if _, err := a.q.ExecContext(ctx, `DELETE FROM issues WHERE id = ?`, descIDs[i]); err != nil {
			return DeleteResult{}, err
		}
	}
	if _, err := a.q.ExecContext(ctx, `DELETE FROM issues WHERE id = ?`, internalID); err != nil {
		return DeleteResult{}, err
	}

	result.Deleted = append(result.Deleted, root)
	for _, d := range descendants {
		result.Deleted = append(result.Deleted, IssueRef{
			ID: d.ID, Title: d.Title, Status: d.Status, Type: d.Type, Priority: d.Priority,
		})
	}
	return result, nil
}

// closeReason extracts the close reason from an issue's notes, if any.
// Close reasons are stored as notes with a "Closed: " prefix.
func (a *App) closeReason(ctx context.Context, issueID int64) (string, error) {
	var body sql.NullString
	err := a.q.QueryRowContext(ctx,
		`SELECT body FROM issue_notes
		 WHERE issue_id = ? AND body LIKE 'Closed: %'
		 ORDER BY created_at DESC, id DESC LIMIT 1`,
		issueID,
	).Scan(&body)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if body.Valid {
		return strings.TrimPrefix(body.String, "Closed: "), nil
	}
	return "", nil
}

// historyItem holds pre-collected data for a flush history record.
type historyItem struct {
	publicID       string
	issueType      string
	title          string
	priority       string
	parentPublicID *string
	closeReason    string
}

// recordFlushHistory inserts a flush_history row and its items on a.q; the
// caller supplies the transaction so history commits with the deletes.
func (a *App) recordFlushHistory(ctx context.Context, summary string, trees []flushableTree) error {
	// Collect all items and their close reasons before starting the transaction.
	var items []historyItem
	for _, tree := range trees {
		reason, err := a.closeReason(ctx, tree.rootInternalID)
		if err != nil {
			return err
		}
		items = append(items, historyItem{
			publicID:    tree.rootRef.ID,
			issueType:   tree.rootRef.Type,
			title:       tree.rootRef.Title,
			priority:    tree.rootRef.Priority,
			closeReason: reason,
		})
		for _, d := range tree.descendants {
			descID, err := a.resolveIssueID(ctx, d.ID)
			if err != nil {
				return err
			}
			reason, err := a.closeReason(ctx, descID)
			if err != nil {
				return err
			}
			items = append(items, historyItem{
				publicID:       d.ID,
				issueType:      d.Type,
				title:          d.Title,
				priority:       d.Priority,
				parentPublicID: d.ParentID,
				closeReason:    reason,
			})
		}
	}

	res, err := a.q.ExecContext(ctx,
		`INSERT INTO flush_history (summary, flushed_at) VALUES (?, ?)`,
		summary, NowUTC(),
	)
	if err != nil {
		return err
	}
	flushID, err := res.LastInsertId()
	if err != nil {
		return err
	}

	for _, item := range items {
		if _, err := a.q.ExecContext(ctx,
			`INSERT INTO flush_history_items (flush_id, public_id, type, title, priority, parent_public_id, close_reason)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			flushID, item.publicID, item.issueType, item.title, item.priority, item.parentPublicID, item.closeReason,
		); err != nil {
			return err
		}
	}

	return nil
}

// fetchFlushHistory returns flush history entries, newest first.
func (a *App) fetchFlushHistory(ctx context.Context, limit int, since string) ([]FlushHistoryEntry, error) {
	query := `SELECT id, summary, flushed_at FROM flush_history`
	var params []any

	if since != "" {
		query += ` WHERE flushed_at >= ?`
		params = append(params, since)
	}
	query += ` ORDER BY flushed_at DESC, id DESC`

	if limit > 0 {
		query += ` LIMIT ?`
		params = append(params, limit)
	}

	rows, err := a.q.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []FlushHistoryEntry
	for rows.Next() {
		var e FlushHistoryEntry
		if err := rows.Scan(&e.ID, &e.Summary, &e.FlushedAt); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Fetch items for each entry.
	for i := range entries {
		items, err := a.q.QueryContext(ctx,
			`SELECT public_id, type, title, priority, parent_public_id, close_reason
			 FROM flush_history_items WHERE flush_id = ? ORDER BY id ASC`,
			entries[i].ID,
		)
		if err != nil {
			return nil, err
		}
		entries[i].Items = make([]FlushHistoryItem, 0)
		for items.Next() {
			var item FlushHistoryItem
			var parentID sql.NullString
			if err := items.Scan(&item.PublicID, &item.Type, &item.Title, &item.Priority, &parentID, &item.CloseReason); err != nil {
				items.Close()
				return nil, err
			}
			if parentID.Valid {
				item.ParentPublicID = &parentID.String
			}
			entries[i].Items = append(entries[i].Items, item)
		}
		if err := items.Close(); err != nil {
			return nil, err
		}
	}

	if entries == nil {
		entries = make([]FlushHistoryEntry, 0)
	}
	return entries, nil
}

// PurgeResult is the JSON response returned by log purge.
type PurgeResult struct {
	EntriesPurged int  `json:"entries_purged"`
	ItemsRemoved  int  `json:"items_removed"`
	Compact       bool `json:"compact"`
}

// purgeFlushHistory removes old flush history. In compact mode, only items
// are removed (summaries are preserved). In full mode, entries and items
// are both deleted. Exactly one of before/keep should be set.
func (a *App) purgeFlushHistory(ctx context.Context, before string, keep int, full bool) (PurgeResult, error) {
	// Build the WHERE clause to identify entries to purge.
	var whereClause string
	var params []any

	if before != "" && keep > 0 {
		return PurgeResult{}, &CLIError{Code: "validation", Message: "--before and --keep are mutually exclusive", ExitCode: 65}
	}
	if before == "" && keep <= 0 {
		return PurgeResult{}, &CLIError{Code: "validation", Message: "one of --before or --keep is required", ExitCode: 65}
	}

	if before != "" {
		whereClause = `WHERE flushed_at < ?`
		params = append(params, before)
	} else {
		// Keep the last N entries, purge the rest.
		whereClause = `WHERE id NOT IN (SELECT id FROM flush_history ORDER BY flushed_at DESC, id DESC LIMIT ?)`
		params = append(params, keep)
	}

	// Count what we're about to affect.
	var entryCount int
	err := a.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM flush_history `+whereClause, params...,
	).Scan(&entryCount)
	if err != nil {
		return PurgeResult{}, err
	}

	var itemCount int
	err = a.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM flush_history_items WHERE flush_id IN (SELECT id FROM flush_history `+whereClause+`)`, params...,
	).Scan(&itemCount)
	if err != nil {
		return PurgeResult{}, err
	}

	if full {
		// Full purge: delete entries (items cascade).
		if _, err := a.q.ExecContext(ctx,
			`DELETE FROM flush_history `+whereClause, params...,
		); err != nil {
			return PurgeResult{}, err
		}
		return PurgeResult{EntriesPurged: entryCount, ItemsRemoved: itemCount, Compact: false}, nil
	}

	// Compact: delete only items, keep entries.
	if _, err := a.q.ExecContext(ctx,
		`DELETE FROM flush_history_items WHERE flush_id IN (SELECT id FROM flush_history `+whereClause+`)`, params...,
	); err != nil {
		return PurgeResult{}, err
	}
	return PurgeResult{EntriesPurged: 0, ItemsRemoved: itemCount, Compact: true}, nil
}

// allDescendantsTerminal returns true if every descendant of the given
// issue is closed or cancelled.
func (a *App) allDescendantsTerminal(ctx context.Context, parentID int64) (bool, error) {
	rows, err := a.q.QueryContext(ctx, `SELECT id, status FROM issues WHERE parent_id = ?`, parentID)
	if err != nil {
		return false, err
	}
	type child struct {
		id     int64
		status string
	}
	var children []child
	for rows.Next() {
		var c child
		if err := rows.Scan(&c.id, &c.status); err != nil {
			rows.Close()
			return false, err
		}
		children = append(children, c)
	}
	if err := rows.Close(); err != nil {
		return false, err
	}

	for _, c := range children {
		if c.status != StatusClosed && c.status != StatusCancelled {
			return false, nil
		}
		ok, err := a.allDescendantsTerminal(ctx, c.id)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// assignPublicID numbers one issue. A child takes the next suffix its parent
// has never issued; the issue_id_counted trigger records it as issued.
func (a *App) assignPublicID(ctx context.Context, prefix string, id int64, parentID any) error {
	var publicID string
	if parentID == nil {
		var err error
		if publicID, err = RootPublicID(prefix, id); err != nil {
			return err
		}
	} else {
		var parentPublicID string
		var highest int64
		if err := a.q.QueryRowContext(ctx,
			`SELECT public_id, last_child_suffix FROM issues WHERE id = ?`, parentID,
		).Scan(&parentPublicID, &highest); err != nil {
			return err
		}
		publicID = fmt.Sprintf("%s.%d", parentPublicID, highest+1)
	}

	_, err := a.q.ExecContext(ctx, `UPDATE issues SET public_id = ? WHERE id = ?`, publicID, id)
	return err
}

// assignMissingPublicIDs numbers issues that have no public ID, parents before
// children and siblings in creation order, and returns how many it numbered.
// Existing IDs are never touched.
func (a *App) assignMissingPublicIDs(ctx context.Context, prefix string) (int, error) {
	rows, err := a.q.QueryContext(ctx,
		`WITH RECURSIVE tree(id, depth) AS (
			SELECT id, 0 FROM issues WHERE parent_id IS NULL
			UNION ALL
			SELECT c.id, tree.depth + 1 FROM issues c JOIN tree ON c.parent_id = tree.id
		)
		SELECT i.id, i.parent_id
		FROM tree JOIN issues i ON i.id = tree.id
		WHERE i.public_id IS NULL OR i.public_id = ''
		ORDER BY tree.depth ASC, i.created_at ASC, i.id ASC`,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	type unnumbered struct {
		id       int64
		parentID any
	}
	var pending []unnumbered
	for rows.Next() {
		var u unnumbered
		if err := rows.Scan(&u.id, &u.parentID); err != nil {
			return 0, err
		}
		pending = append(pending, u)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()

	for _, u := range pending {
		if err := a.assignPublicID(ctx, prefix, u.id, u.parentID); err != nil {
			return 0, err
		}
	}
	return len(pending), nil
}

// rekey stores a new prefix and moves every issue under it. It is the one place
// that may change assigned IDs, so it lifts the triggers of migration 6 for the
// duration of the caller's transaction, which other processes never observe.
func (a *App) rekey(ctx context.Context, newPrefix string) (prefix string, rekeyed int, err error) {
	rows, err := a.q.QueryContext(ctx, `SELECT name, sql FROM sqlite_master WHERE type = 'trigger' ORDER BY name`)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	var names, definitions []string
	for rows.Next() {
		var name, definition string
		if err := rows.Scan(&name, &definition); err != nil {
			return "", 0, err
		}
		names = append(names, name)
		definitions = append(definitions, definition)
	}
	if err := rows.Err(); err != nil {
		return "", 0, err
	}
	rows.Close()

	for _, name := range names {
		if _, err := a.q.ExecContext(ctx, `DROP TRIGGER "`+name+`"`); err != nil {
			return "", 0, err
		}
	}
	if prefix, err = a.setProjectPrefix(ctx, newPrefix); err != nil {
		return "", 0, err
	}
	if rekeyed, err = a.rekeyPublicIDs(ctx, prefix); err != nil {
		return "", 0, err
	}
	for _, definition := range definitions {
		if _, err := a.q.ExecContext(ctx, definition); err != nil {
			return "", 0, err
		}
	}

	assigned, err := a.assignMissingPublicIDs(ctx, prefix)
	return prefix, rekeyed + assigned, err
}

// rekeyPublicIDs gives every issue its ID under the prefix, keeping the suffix
// path, and returns how many changed. An issue whose ID would clash is left
// without one.
func (a *App) rekeyPublicIDs(ctx context.Context, prefix string) (int, error) {
	rows, err := a.q.QueryContext(ctx,
		`WITH RECURSIVE tree(id, root_id) AS (
			SELECT id, id FROM issues WHERE parent_id IS NULL
			UNION ALL
			SELECT c.id, tree.root_id FROM issues c JOIN tree ON c.parent_id = tree.id
		)
		SELECT i.id, tree.root_id, i.public_id
		FROM tree JOIN issues i ON i.id = tree.id
		WHERE i.public_id != ''
		ORDER BY i.id ASC`,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	type change struct {
		id       int64
		publicID string
	}
	var changes []change
	taken := make(map[string]bool)
	for rows.Next() {
		var id, rootID int64
		var current string
		if err := rows.Scan(&id, &rootID, &current); err != nil {
			return 0, err
		}
		next, err := RootPublicID(prefix, rootID)
		if err != nil {
			return 0, err
		}
		if dot := strings.IndexByte(current, '.'); dot >= 0 {
			next += current[dot:]
		}
		if next == current {
			taken[next] = true
			continue
		}
		changes = append(changes, change{id: id, publicID: next})
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()

	rekeyed := 0
	for _, c := range changes {
		// Siblings left under two prefixes by an older binary can share a
		// suffix; the second one is numbered afresh by the caller.
		var publicID any
		if !taken[c.publicID] {
			taken[c.publicID] = true
			publicID = c.publicID
			rekeyed++
		}
		if _, err := a.q.ExecContext(ctx, `UPDATE issues SET public_id = ? WHERE id = ?`, publicID, c.id); err != nil {
			return 0, err
		}
	}
	return rekeyed, nil
}
