package ait

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

func isHelpRequested(err error) bool {
	return errors.Is(err, flag.ErrHelp)
}

// rejectExtraArgs fails when flag parsing stopped at a positional token, so a
// misordered `flush X --dry-run` cannot silently run with defaults.
func rejectExtraArgs(fs *flag.FlagSet) error {
	if fs.NArg() == 0 {
		return nil
	}
	return &CLIError{Code: "usage", Message: fmt.Sprintf("unexpected argument %q", fs.Arg(0)), ExitCode: 64}
}

func (a *App) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		PrintHelp()
		return nil
	}

	cmd, ok := LookupCommand(args[0])
	if !ok {
		return UnknownCommandError(args[0])
	}
	return cmd.Run(a, ctx, args[1:])
}

func (a *App) runInit(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	prefix := fs.String("prefix", "", "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(args); err != nil {
		if isHelpRequested(err) {
			PrintCommandHelp("init")
			return nil
		}
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if err := rejectExtraArgs(fs); err != nil {
		return err
	}

	explicit := strings.TrimSpace(*prefix) != ""

	var (
		resolved string
		err      error
	)

	if explicit {
		resolved, err = a.setProjectPrefix(ctx, *prefix)
	} else {
		resolved, err = a.ensureProjectPrefix(ctx)
	}
	if err != nil {
		return err
	}

	rekeyed, err := syncPublicIDs(ctx, a.db, resolved, explicit)
	if err != nil {
		return err
	}

	var schemaVersion int
	if err := a.q.QueryRowContext(ctx, `SELECT version FROM schema_version WHERE id = 1`).Scan(&schemaVersion); err != nil {
		return err
	}

	// An unwritable .gitignore shouldn't fail the init itself — the database
	// is already set up by this point. Warn and carry on, as ant does.
	gitignoreUpdated, noGit, gerr := ensureGitignoreForDB(a.dbPath)
	if gerr != nil {
		fmt.Fprintf(os.Stderr, "warning: could not update .gitignore: %v\n", gerr)
	}

	out := map[string]any{
		"prefix":         resolved,
		"db":             a.dbPath,
		"schema_version": schemaVersion,
		"created":        a.created,
		"rekeyed":        rekeyed,
	}
	if gitignoreUpdated {
		out["gitignore_updated"] = true
	}
	if noGit {
		out["note"] = "no .git directory — not adding .ait/ to .gitignore"
	}
	return PrintJSON(out)
}

func (a *App) runConfig(ctx context.Context) error {
	prefix, err := a.ensureProjectPrefix(ctx)
	if err != nil {
		return err
	}

	var version int
	err = a.q.QueryRowContext(ctx, `SELECT version FROM schema_version WHERE id = 1`).Scan(&version)
	if err != nil {
		return err
	}

	return PrintJSON(map[string]any{
		"prefix":         prefix,
		"schema_version": version,
	})
}

func (a *App) runCreate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	title := fs.String("title", "", "")
	description := fs.String("description", "", "")
	issueType := fs.String("type", "task", "")
	parentID := fs.String("parent", "", "")
	priority := fs.String("priority", "P2", "")
	human := fs.Bool("human", false, "")
	long := fs.Bool("long", false, "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(args); err != nil {
		if isHelpRequested(err) {
			PrintCommandHelp("create")
			return nil
		}
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if err := rejectExtraArgs(fs); err != nil {
		return err
	}

	if *human {
		edTitle, edDesc, err := EditIssueMessage("", "")
		if err != nil {
			return err
		}
		*title = edTitle
		*description = edDesc
	}

	if strings.TrimSpace(*title) == "" {
		return &CLIError{Code: "validation", Message: "title is required", ExitCode: 65}
	}
	resolved, err := ResolveDescription(*description)
	if err != nil {
		return err
	}
	*description = resolved
	if err := ValidateIssueType(*issueType); err != nil {
		return err
	}
	if err := ValidatePriority(*priority); err != nil {
		return err
	}
	var parent *string
	var parentInternalID any
	if strings.TrimSpace(*parentID) != "" {
		parent = parentID
		parentIssue, err := a.fetchIssue(ctx, *parent)
		if err != nil {
			return err
		}
		if err := ValidateParentType(*issueType, parentIssue.Type); err != nil {
			return err
		}
		resolvedParentID, err := a.resolveIssueID(ctx, *parent)
		if err != nil {
			return err
		}
		parentInternalID = resolvedParentID
	}

	prefix, err := a.ensureProjectPrefix(ctx)
	if err != nil {
		return err
	}

	var internalID int64
	err = a.withTx(ctx, func(tx *App) error {
		var err error
		internalID, err = tx.insertIssue(ctx, prefix, *issueType, *title, *description, *priority, parentInternalID)
		return err
	})
	if err != nil {
		return err
	}

	created, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}

	if *long {
		return PrintJSON(created)
	}
	return PrintJSON(NewIssueRef(created))
}

// insertIssue inserts the row and assigns its public_id. A child takes one
// past the highest existing sibling suffix, so deleted siblings never collide.
func (a *App) insertIssue(ctx context.Context, prefix, issueType, title, description, priority string, parentInternalID any) (int64, error) {
	now := NowUTC()
	result, err := a.q.ExecContext(
		ctx,
		`INSERT INTO issues (public_id, type, title, description, status, parent_id, priority, created_at, updated_at, closed_at)
		 VALUES (NULL, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
		issueType,
		strings.TrimSpace(title),
		strings.TrimSpace(description),
		StatusOpen,
		parentInternalID,
		priority,
		now,
		now,
	)
	if err != nil {
		return 0, err
	}

	internalID, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}

	var publicID string
	if parentInternalID == nil {
		publicID, err = RootPublicID(prefix, internalID)
		if err != nil {
			return 0, err
		}
	} else {
		var parentPublicID string
		if err := a.q.QueryRowContext(ctx, `SELECT public_id FROM issues WHERE id = ?`, parentInternalID).Scan(&parentPublicID); err != nil {
			return 0, err
		}
		next, err := a.nextChildSuffix(ctx, parentInternalID, parentPublicID)
		if err != nil {
			return 0, err
		}
		publicID = fmt.Sprintf("%s.%d", parentPublicID, next)
	}

	if _, err := a.q.ExecContext(ctx, `UPDATE issues SET public_id = ? WHERE id = ?`, publicID, internalID); err != nil {
		return 0, err
	}
	return internalID, nil
}

func (a *App) nextChildSuffix(ctx context.Context, parentInternalID any, parentPublicID string) (int, error) {
	rows, err := a.q.QueryContext(ctx, `SELECT public_id FROM issues WHERE parent_id = ? AND public_id IS NOT NULL`, parentInternalID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	highest := 0
	for rows.Next() {
		var publicID string
		if err := rows.Scan(&publicID); err != nil {
			return 0, err
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(publicID, parentPublicID+".")); err == nil && n > highest {
			highest = n
		}
	}
	return highest + 1, rows.Err()
}

func (a *App) runShow(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("show")
		return nil
	}
	if len(args) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait show <id>", ExitCode: 64}
	}

	internalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}

	iss, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	children, err := a.fetchChildren(ctx, internalID)
	if err != nil {
		return err
	}
	blockers, err := a.fetchBlockers(ctx, internalID)
	if err != nil {
		return err
	}
	blocks, err := a.fetchBlocks(ctx, internalID)
	if err != nil {
		return err
	}
	notes, err := a.fetchNotes(ctx, internalID)
	if err != nil {
		return err
	}

	return PrintJSON(ShowResponse{
		Issue:    iss,
		Children: children,
		Blockers: blockers,
		Blocks:   blocks,
		Notes:    notes,
	})
}

const (
	sortOldest = "oldest"
	sortNewest = "newest"
)

func issueOrderBy(sortOrder string) (string, error) {
	switch sortOrder {
	case sortOldest:
		return "i.created_at ASC, i.id ASC", nil
	case sortNewest:
		return "i.created_at DESC, i.id DESC", nil
	default:
		return "", &CLIError{Code: "usage", Message: "--sort must be one of: oldest, newest", ExitCode: 64}
	}
}

func (a *App) runList(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	includeAll := fs.Bool("all", false, "")
	parentID := fs.String("parent", "", "")
	status := fs.String("status", "", "")
	issueType := fs.String("type", "", "")
	priority := fs.String("priority", "", "")
	long := fs.Bool("long", false, "")
	human := fs.Bool("human", false, "")
	tree := fs.Bool("tree", false, "")
	sortOrder := fs.String("sort", sortOldest, "")
	limit := fs.Int("limit", 0, "")
	offset := fs.Int("offset", 0, "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(args); err != nil {
		if isHelpRequested(err) {
			PrintCommandHelp("list")
			return nil
		}
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if err := rejectExtraArgs(fs); err != nil {
		return err
	}

	// Detect whether --limit was passed at all: limit=0 is the zero value, so
	// an explicit --limit 0 must be distinguished from an omitted flag. When
	// --limit is omitted entirely the queries run without LIMIT/OFFSET and the
	// JSON response keeps its original shape (no total_count/has_more keys).
	limitRequested := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "limit" {
			limitRequested = true
		}
	})
	if limitRequested && *limit <= 0 {
		return &CLIError{Code: "usage", Message: "--limit must be a positive integer", ExitCode: 64}
	}
	if *offset < 0 {
		return &CLIError{Code: "usage", Message: "--offset must be a non-negative integer", ExitCode: 64}
	}
	if !limitRequested && *offset != 0 {
		return &CLIError{Code: "usage", Message: "--offset requires --limit", ExitCode: 64}
	}
	// Pagination applies to --human because it renders a flat ordered list,
	// but not to --tree: a partial page breaks parent/child hierarchy
	// rendering (children can appear without their parents), so the
	// combination is rejected outright.
	if *tree && (limitRequested || *offset != 0) {
		return &CLIError{Code: "usage", Message: "--limit/--offset are not supported with --tree: tree rendering requires the full hierarchy", ExitCode: 64}
	}

	appendPagination := func(query string) (string, []any) {
		if !limitRequested {
			return query, nil
		}
		return query + ` LIMIT ? OFFSET ?`, []any{*limit, *offset}
	}
	if *human && *tree {
		return &CLIError{Code: "usage", Message: "--human and --tree are mutually exclusive", ExitCode: 64}
	}
	orderBy, err := issueOrderBy(*sortOrder)
	if err != nil {
		return err
	}
	if *status != "" {
		if err := ValidateStatus(*status); err != nil {
			return err
		}
	}
	if *issueType != "" {
		if err := ValidateIssueType(*issueType); err != nil {
			return err
		}
	}
	if *priority != "" {
		if err := ValidatePriority(*priority); err != nil {
			return err
		}
	}

	var clauses []string
	var params []any

	if !*includeAll && *status == "" {
		clauses = append(clauses, "i.status != ? AND i.status != ?")
		params = append(params, StatusClosed, StatusCancelled)
	}
	if *parentID != "" {
		resolvedParentID, err := a.resolveIssueID(ctx, *parentID)
		if err != nil {
			return err
		}
		clauses = append(clauses, "i.parent_id = ?")
		params = append(params, resolvedParentID)
	}
	if *status != "" {
		clauses = append(clauses, "i.status = ?")
		params = append(params, *status)
	}
	if *issueType != "" {
		clauses = append(clauses, "i.type = ?")
		params = append(params, *issueType)
	}
	if *priority != "" {
		clauses = append(clauses, "i.priority = ?")
		params = append(params, *priority)
	}

	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}

	// hidden_count is only meaningful when the default filter is active —
	// when the caller has not passed --all and has not asked for an explicit
	// --status. It tells the caller "there are N issues you are not seeing
	// behind --all", which avoids the empty-looking response trap where a
	// project full of closed issues looks empty at first glance.
	defaultFilterActive := !*includeAll && *status == ""

	if *human || *tree {
		query := fmt.Sprintf(
			`SELECT %s FROM issues i LEFT JOIN issues parent ON parent.id = i.parent_id%s ORDER BY %s`,
			issueSelectColumns("i"), where, orderBy,
		)
		query, paginationParams := appendPagination(query)
		items, err := a.queryIssues(ctx, query, append(params, paginationParams...)...)
		if err != nil {
			return err
		}
		if *human {
			fmt.Print(FormatHumanList(items))
		} else {
			fmt.Print(FormatTreeList(items))
		}
		return nil
	}

	hiddenCount := 0
	if defaultFilterActive {
		count, err := a.countHiddenIssues(ctx, *parentID, *issueType, *priority)
		if err != nil {
			return err
		}
		hiddenCount = count
	}

	// total_count is only computed when the caller paginates: it counts every
	// row matching the filter clauses, ignoring LIMIT/OFFSET, so the caller
	// can derive has_more and page counts without a second query.
	totalCount := 0
	if limitRequested {
		countQuery := "SELECT COUNT(*) FROM issues i" + where
		if err := a.q.QueryRowContext(ctx, countQuery, params...).Scan(&totalCount); err != nil {
			return err
		}
	}

	if *long {
		query := fmt.Sprintf(
			`SELECT %s FROM issues i LEFT JOIN issues parent ON parent.id = i.parent_id%s ORDER BY %s`,
			issueSelectColumns("i"), where, orderBy,
		)
		query, paginationParams := appendPagination(query)
		items, err := a.queryIssues(ctx, query, append(params, paginationParams...)...)
		if err != nil {
			return err
		}
		response := map[string]any{"issues": items}
		if defaultFilterActive {
			response["hidden_count"] = hiddenCount
		}
		if limitRequested {
			response["total_count"] = totalCount
			response["has_more"] = *offset+len(items) < totalCount
		}
		return PrintJSON(response)
	}

	query := fmt.Sprintf(
		`SELECT %s FROM issues i%s ORDER BY %s`,
		issueRefSelectColumns("i"), where, orderBy,
	)
	query, paginationParams := appendPagination(query)
	items, err := a.queryIssueRefs(ctx, query, append(params, paginationParams...)...)
	if err != nil {
		return err
	}
	response := map[string]any{"issues": items}
	if defaultFilterActive {
		response["hidden_count"] = hiddenCount
	}
	if limitRequested {
		response["total_count"] = totalCount
		response["has_more"] = *offset+len(items) < totalCount
	}
	return PrintJSON(response)
}

// countHiddenIssues returns the number of closed/cancelled issues that match
// the same parent/type/priority filters as the surrounding list call. Only
// invoked when the default status filter is active, so the caller can
// surface "you are not seeing N issues" in the response.
func (a *App) countHiddenIssues(ctx context.Context, parentID, issueType, priority string) (int, error) {
	clauses := []string{"(i.status = ? OR i.status = ?)"}
	params := []any{StatusClosed, StatusCancelled}

	if parentID != "" {
		resolvedParentID, err := a.resolveIssueID(ctx, parentID)
		if err != nil {
			return 0, err
		}
		clauses = append(clauses, "i.parent_id = ?")
		params = append(params, resolvedParentID)
	}
	if issueType != "" {
		clauses = append(clauses, "i.type = ?")
		params = append(params, issueType)
	}
	if priority != "" {
		clauses = append(clauses, "i.priority = ?")
		params = append(params, priority)
	}

	query := "SELECT COUNT(*) FROM issues i WHERE " + strings.Join(clauses, " AND ")
	var count int
	if err := a.q.QueryRowContext(ctx, query, params...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (a *App) runStatus(ctx context.Context) error {
	row := a.q.QueryRowContext(
		ctx,
		`SELECT
		 COUNT(*) AS total,
		 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS open_count,
		 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS in_progress_count,
		 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS closed_count,
		 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS cancelled_count
		 FROM issues`,
		StatusOpen,
		StatusInProgress,
		StatusClosed,
		StatusCancelled,
	)

	var total, openCount, inProgressCount, closedCount, cancelledCount int
	if err := row.Scan(&total, &openCount, &inProgressCount, &closedCount, &cancelledCount); err != nil {
		return err
	}

	readyItems, err := a.readyIssueRefs(ctx, "")
	if err != nil {
		return err
	}

	return PrintJSON(map[string]any{
		"counts": map[string]int{
			"total":       total,
			"open":        openCount,
			"in_progress": inProgressCount,
			"closed":      closedCount,
			"cancelled":   cancelledCount,
			"ready":       len(readyItems),
		},
	})
}

func (a *App) runSearch(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("search")
		return nil
	}

	// The query is a positional argument, so Go's flag package would stop
	// parsing at it ("ait search auth --limit 2"). Pre-scan for the known
	// pagination and sort flags ourselves so they work on either side of the query,
	// while anything else (including tokens starting with "-") stays a
	// positional keyword, preserving the old behavior.
	var flagArgs []string
	var positional []string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--limit" || args[i] == "--offset" || args[i] == "--sort":
			if i+1 >= len(args) {
				return &CLIError{Code: "usage", Message: fmt.Sprintf("missing value for %s", args[i]), ExitCode: 64}
			}
			flagArgs = append(flagArgs, args[i], args[i+1])
			i++
		case strings.HasPrefix(args[i], "--limit=") || strings.HasPrefix(args[i], "--offset=") || strings.HasPrefix(args[i], "--sort="):
			flagArgs = append(flagArgs, args[i])
		default:
			positional = append(positional, args[i])
		}
	}

	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	limit := fs.Int("limit", 0, "")
	offset := fs.Int("offset", 0, "")
	sortOrder := fs.String("sort", sortOldest, "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(flagArgs); err != nil {
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if len(positional) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait search <keyword>", ExitCode: 64}
	}

	// Same pagination contract as list: --limit opts into pagination (and the
	// total_count/has_more response fields), --offset requires --limit, and
	// omitting both preserves the original unpaginated behavior.
	limitRequested := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "limit" {
			limitRequested = true
		}
	})
	if limitRequested && *limit <= 0 {
		return &CLIError{Code: "usage", Message: "--limit must be a positive integer", ExitCode: 64}
	}
	if *offset < 0 {
		return &CLIError{Code: "usage", Message: "--offset must be a non-negative integer", ExitCode: 64}
	}
	if !limitRequested && *offset != 0 {
		return &CLIError{Code: "usage", Message: "--offset requires --limit", ExitCode: 64}
	}
	orderBy, err := issueOrderBy(*sortOrder)
	if err != nil {
		return err
	}
	needle := "%" + positional[0] + "%"

	query := fmt.Sprintf(
		`SELECT %s
		 FROM issues i
		 LEFT JOIN issues parent ON parent.id = i.parent_id
		 WHERE i.title LIKE ? COLLATE NOCASE OR i.description LIKE ? COLLATE NOCASE
		 ORDER BY `+orderBy,
		issueSelectColumns("i"),
	)
	params := []any{needle, needle}
	if limitRequested {
		query += ` LIMIT ? OFFSET ?`
		params = append(params, *limit, *offset)
	}

	items, err := a.queryIssues(ctx, query, params...)
	if err != nil {
		return err
	}

	response := map[string]any{"issues": items}
	if limitRequested {
		var totalCount int
		if err := a.q.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM issues i WHERE i.title LIKE ? COLLATE NOCASE OR i.description LIKE ? COLLATE NOCASE`,
			needle,
			needle,
		).Scan(&totalCount); err != nil {
			return err
		}
		response["total_count"] = totalCount
		response["has_more"] = *offset+len(items) < totalCount
	}
	return PrintJSON(response)
}

func (a *App) runUpdate(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return &CLIError{Code: "usage", Message: "usage: ait update <id> [flags]", ExitCode: 64}
	}
	if args[0] == "--help" || args[0] == "-h" {
		PrintCommandHelp("update")
		return nil
	}
	id := args[0]
	internalID, err := a.resolveIssueID(ctx, id)
	if err != nil {
		return err
	}

	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	title := fs.String("title", "", "")
	description := fs.String("description", "", "")
	status := fs.String("status", "", "")
	parentID := fs.String("parent", "", "")
	priority := fs.String("priority", "", "")
	claimAgent := fs.String("claim", "", "")
	human := fs.Bool("human", false, "")
	long := fs.Bool("long", false, "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(args[1:]); err != nil {
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if err := rejectExtraArgs(fs); err != nil {
		return err
	}

	// Detect whether --claim was passed at all, so that --claim with an empty
	// value can be rejected (matching the `claim` command) rather than silently
	// ignored.
	claimRequested, titleRequested, descriptionRequested := false, false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "claim":
			claimRequested = true
		case "title":
			titleRequested = true
		case "description":
			descriptionRequested = true
		}
	})

	if *human && (titleRequested || descriptionRequested) {
		return &CLIError{Code: "usage", Message: "--human cannot be combined with --title or --description", ExitCode: 64}
	}
	if titleRequested && strings.TrimSpace(*title) == "" {
		return &CLIError{Code: "validation", Message: "title is required", ExitCode: 65}
	}

	if *description != "" {
		resolved, err := ResolveDescription(*description)
		if err != nil {
			return err
		}
		*description = resolved
	}

	current, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}

	if *human {
		edTitle, edDesc, err := EditIssueMessage(current.Title, current.Description)
		if err != nil {
			return err
		}
		if edTitle != strings.TrimSpace(current.Title) {
			*title = edTitle
		}
		if edDesc != strings.TrimSpace(current.Description) {
			*description = edDesc
		}
	}
	if *status != "" {
		if err := ValidateStatus(*status); err != nil {
			return err
		}
		if err := ValidateTransition(current.Status, *status); err != nil {
			return err
		}
	}
	if *priority != "" {
		if err := ValidatePriority(*priority); err != nil {
			return err
		}
	}
	if *parentID != "" {
		if current.Type == "initiative" {
			return &CLIError{Code: "validation", Message: "initiatives cannot have a parent", ExitCode: 65}
		}
		return &CLIError{Code: "validation", Message: "changing parent is not supported once hierarchical ids are enabled", ExitCode: 65}
	}

	var sets []string
	var params []any

	if *title != "" {
		sets = append(sets, "title = ?")
		params = append(params, strings.TrimSpace(*title))
	}
	if *description != "" {
		sets = append(sets, "description = ?")
		params = append(params, strings.TrimSpace(*description))
	}
	if *status != "" {
		sets = append(sets, "status = ?")
		params = append(params, *status)
		if *status == StatusClosed {
			sets = append(sets, "closed_at = ?")
			params = append(params, NowUTC())
		} else {
			sets = append(sets, "closed_at = NULL")
		}
	}
	if *priority != "" {
		sets = append(sets, "priority = ?")
		params = append(params, *priority)
	}
	if claimRequested {
		agentName := strings.TrimSpace(*claimAgent)
		if agentName == "" {
			return &CLIError{Code: "validation", Message: "agent name is required", ExitCode: 65}
		}
		if current.ClaimedBy != nil {
			return &CLIError{
				Code:     "conflict",
				Message:  fmt.Sprintf("issue %s is already claimed by %s", current.ID, *current.ClaimedBy),
				ExitCode: 65,
			}
		}
		sets = append(sets, "claimed_by = ?", "claimed_at = ?")
		params = append(params, agentName, NowUTC())
	}
	if len(sets) == 0 {
		return &CLIError{Code: "validation", Message: "no fields were provided to update", ExitCode: 65}
	}

	sets = append(sets, "updated_at = ?")
	params = append(params, NowUTC(), internalID)

	query := "UPDATE issues SET " + strings.Join(sets, ", ") + " WHERE id = ?"
	if claimRequested {
		query += " AND claimed_by IS NULL"
	}
	result, err := a.q.ExecContext(ctx, query, params...)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		if claimRequested {
			return a.claimConflict(ctx, internalID)
		}
		return &CLIError{Code: "not_found", Message: fmt.Sprintf("issue %s not found", id), ExitCode: 66}
	}

	updated, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}

	if *long {
		return PrintJSON(updated)
	}
	return PrintJSON(NewIssueRef(updated))
}

// runStatusChange validates, attaches noteBody (if any) and writes the new
// status in one transaction, so a rejected or failed change leaves no note.
func (a *App) runStatusChange(ctx context.Context, args []string, nextStatus, noteBody string) error {
	long, args := extractLongFlag(args)
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp(CommandNameForStatus(nextStatus))
		return nil
	}
	if len(args) != 1 {
		return &CLIError{Code: "usage", Message: fmt.Sprintf("usage: ait %s <id>", CommandNameForStatus(nextStatus)), ExitCode: 64}
	}
	internalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}
	err = a.withTx(ctx, func(tx *App) error {
		current, err := tx.fetchIssueByInternalID(ctx, internalID)
		if err != nil {
			return err
		}
		if err := ValidateTransition(current.Status, nextStatus); err != nil {
			return err
		}
		if noteBody != "" {
			if _, _, err := tx.addNote(ctx, internalID, noteBody); err != nil {
				return err
			}
		}

		closedAt := any(nil)
		if nextStatus == StatusClosed {
			closedAt = NowUTC()
		}
		_, err = tx.q.ExecContext(
			ctx,
			`UPDATE issues SET status = ?, updated_at = ?, closed_at = ? WHERE id = ?`,
			nextStatus,
			NowUTC(),
			closedAt,
			internalID,
		)
		return err
	})
	if err != nil {
		return err
	}

	updated, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	if long {
		return PrintJSON(updated)
	}
	return PrintJSON(NewIssueRef(updated))
}

// extractLongFlag pulls --long out of a positional argument slice and returns
// the remaining args. Used by commands whose flags are positional (close,
// cancel, reopen, claim, unclaim, dep add, dep remove, note add) so the
// --long flag can sit anywhere on the command line.
func extractLongFlag(args []string) (bool, []string) {
	long := false
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--long" {
			long = true
			continue
		}
		out = append(out, arg)
	}
	return long, out
}

func (a *App) runClaim(ctx context.Context, args []string) error {
	long, args := extractLongFlag(args)
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("claim")
		return nil
	}
	if len(args) != 2 {
		return &CLIError{Code: "usage", Message: "usage: ait claim <id> <agent-name>", ExitCode: 64}
	}
	internalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}
	agentName := strings.TrimSpace(args[1])
	if agentName == "" {
		return &CLIError{Code: "validation", Message: "agent name is required", ExitCode: 65}
	}

	current, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	if current.ClaimedBy != nil {
		return &CLIError{
			Code:     "conflict",
			Message:  fmt.Sprintf("issue %s is already claimed by %s", current.ID, *current.ClaimedBy),
			ExitCode: 65,
		}
	}

	now := NowUTC()
	result, err := a.q.ExecContext(ctx,
		`UPDATE issues SET claimed_by = ?, claimed_at = ?, updated_at = ? WHERE id = ? AND claimed_by IS NULL`,
		agentName, now, now, internalID,
	)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return a.claimConflict(ctx, internalID)
	}

	updated, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	if long {
		return PrintJSON(updated)
	}
	return PrintJSON(NewIssueRef(updated))
}

// claimConflict reports why a guarded claim UPDATE matched no row.
func (a *App) claimConflict(ctx context.Context, internalID int64) error {
	current, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	claimedBy := ""
	if current.ClaimedBy != nil {
		claimedBy = *current.ClaimedBy
	}
	return &CLIError{
		Code:     "conflict",
		Message:  fmt.Sprintf("issue %s is already claimed by %s", current.ID, claimedBy),
		ExitCode: 65,
	}
}

func (a *App) runUnclaim(ctx context.Context, args []string) error {
	long, args := extractLongFlag(args)
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("unclaim")
		return nil
	}
	if len(args) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait unclaim <id>", ExitCode: 64}
	}
	internalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}

	now := NowUTC()
	_, err = a.q.ExecContext(ctx,
		`UPDATE issues SET claimed_by = NULL, claimed_at = NULL, updated_at = ? WHERE id = ?`,
		now, internalID,
	)
	if err != nil {
		return err
	}

	updated, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	if long {
		return PrintJSON(updated)
	}
	return PrintJSON(NewIssueRef(updated))
}

func (a *App) runClose(ctx context.Context, args []string) error {
	// Extract --cascade, --note, --reason and --long from anywhere in the args
	// since flag.Parse stops at the first non-flag argument and the ID is
	// positional. --reason is kept as an alias for --note for backwards
	// compatibility.
	cascade := false
	long := false
	var note string
	var filtered []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" || arg == "-h" {
			PrintCommandHelp("close")
			return nil
		}
		if arg == "--cascade" {
			cascade = true
		} else if arg == "--long" {
			long = true
		} else if (arg == "--note" || arg == "--reason") && i+1 < len(args) {
			note = args[i+1]
			i++
		} else if strings.HasPrefix(arg, "--note=") {
			note = strings.TrimPrefix(arg, "--note=")
		} else if strings.HasPrefix(arg, "--reason=") {
			note = strings.TrimPrefix(arg, "--reason=")
		} else {
			filtered = append(filtered, arg)
		}
	}

	if len(filtered) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait close <id> [--cascade] [--note <text>] [--long]", ExitCode: 64}
	}

	// --note (or the --reason alias) is attached in the same transaction as the
	// close, via addNote so the command emits a single JSON document.
	noteBody := ""
	if strings.TrimSpace(note) != "" {
		noteBody = "Closed: " + note
	}

	if cascade {
		return a.runCascadeClose(ctx, filtered[0], long, noteBody)
	}
	statusArgs := filtered
	if long {
		statusArgs = append(statusArgs, "--long")
	}
	return a.runStatusChange(ctx, statusArgs, StatusClosed, noteBody)
}

func (a *App) runCascadeClose(ctx context.Context, key string, long bool, noteBody string) error {
	internalID, err := a.resolveIssueID(ctx, key)
	if err != nil {
		return err
	}

	now := NowUTC()
	closedRefs := make([]IssueRef, 0)
	closedFull := make([]Issue, 0)

	var closeTree func(a *App, id int64) error
	closeTree = func(a *App, id int64) error {
		issue, err := a.fetchIssueByInternalID(ctx, id)
		if err != nil {
			return err
		}

		// Only close issues that are open or in_progress.
		if issue.Status == StatusOpen || issue.Status == StatusInProgress {
			if _, err := a.q.ExecContext(ctx,
				`UPDATE issues SET status = ?, updated_at = ?, closed_at = ? WHERE id = ?`,
				StatusClosed, now, now, id,
			); err != nil {
				return err
			}
			issue.Status = StatusClosed
			issue.UpdatedAt = now
			nowStr := now
			issue.ClosedAt = &nowStr
			closedRefs = append(closedRefs, NewIssueRef(issue))
			closedFull = append(closedFull, issue)
		}

		// Recurse into children.
		rows, err := a.q.QueryContext(ctx, `SELECT id FROM issues WHERE parent_id = ?`, id)
		if err != nil {
			return err
		}
		var childIDs []int64
		for rows.Next() {
			var childID int64
			if err := rows.Scan(&childID); err != nil {
				rows.Close()
				return err
			}
			childIDs = append(childIDs, childID)
		}
		if err := rows.Close(); err != nil {
			return err
		}

		for _, childID := range childIDs {
			if err := closeTree(a, childID); err != nil {
				return err
			}
		}
		return nil
	}

	err = a.withTx(ctx, func(tx *App) error {
		if noteBody != "" {
			if _, _, err := tx.addNote(ctx, internalID, noteBody); err != nil {
				return err
			}
		}
		return closeTree(tx, internalID)
	})
	if err != nil {
		return err
	}

	if long {
		return PrintJSON(map[string]any{"closed": closedFull})
	}
	return PrintJSON(map[string]any{"closed": closedRefs})
}

func (a *App) runCancel(ctx context.Context, args []string) error {
	// Extract --note, --reason and --long from anywhere in the args since
	// flag.Parse stops at the first non-flag argument and the ID is positional.
	// This mirrors the surface of `close`: --reason is kept as an alias for
	// --note.
	long := false
	var note string
	var filtered []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" || arg == "-h" {
			PrintCommandHelp("cancel")
			return nil
		}
		if arg == "--long" {
			long = true
		} else if (arg == "--note" || arg == "--reason") && i+1 < len(args) {
			note = args[i+1]
			i++
		} else if strings.HasPrefix(arg, "--note=") {
			note = strings.TrimPrefix(arg, "--note=")
		} else if strings.HasPrefix(arg, "--reason=") {
			note = strings.TrimPrefix(arg, "--reason=")
		} else {
			filtered = append(filtered, arg)
		}
	}

	if len(filtered) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait cancel <id> [--note <text>] [--long]", ExitCode: 64}
	}

	noteBody := ""
	if strings.TrimSpace(note) != "" {
		noteBody = "Cancelled: " + note
	}

	statusArgs := filtered
	if long {
		statusArgs = append(statusArgs, "--long")
	}
	return a.runStatusChange(ctx, statusArgs, StatusCancelled, noteBody)
}

// runDelete permanently removes an issue. Deletion is irreversible and is not
// recorded anywhere, so it is guarded behind --force; an issue with children
// is refused unless --cascade is also given.
func (a *App) runDelete(ctx context.Context, args []string) error {
	force := false
	cascade := false
	positional := make([]string, 0, len(args))
	for _, arg := range args {
		switch arg {
		case "--help", "-h":
			PrintCommandHelp("delete")
			return nil
		case "--force":
			force = true
		case "--cascade":
			cascade = true
		default:
			positional = append(positional, arg)
		}
	}

	if len(positional) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait delete <id> --force [--cascade]", ExitCode: 64}
	}

	internalID, err := a.resolveIssueID(ctx, positional[0])
	if err != nil {
		return err
	}

	if !force {
		return &CLIError{
			Code:     "confirmation",
			Message:  "delete is permanent and unrecorded; it removes the issue along with its notes and dependency links. Re-run with --force to confirm.",
			ExitCode: 65,
		}
	}

	result, err := a.deleteIssueTree(ctx, internalID, cascade)
	if err != nil {
		return err
	}
	return PrintJSON(result)
}

func (a *App) runReopen(ctx context.Context, args []string) error {
	long, args := extractLongFlag(args)
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("reopen")
		return nil
	}
	if len(args) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait reopen <id>", ExitCode: 64}
	}
	internalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}
	current, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	if err := ValidateTransition(current.Status, StatusOpen); err != nil {
		return err
	}

	_, err = a.q.ExecContext(
		ctx,
		`UPDATE issues SET status = ?, updated_at = ?, closed_at = NULL WHERE id = ?`,
		StatusOpen,
		NowUTC(),
		internalID,
	)
	if err != nil {
		return err
	}

	updated, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	if long {
		return PrintJSON(updated)
	}
	return PrintJSON(NewIssueRef(updated))
}

func (a *App) runReady(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ready", flag.ContinueOnError)
	long := fs.Bool("long", false, "")
	issueType := fs.String("type", "", "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(args); err != nil {
		if isHelpRequested(err) {
			PrintCommandHelp("ready")
			return nil
		}
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if err := rejectExtraArgs(fs); err != nil {
		return err
	}
	if *issueType != "" {
		if err := ValidateIssueType(*issueType); err != nil {
			return err
		}
	}

	if *long {
		items, err := a.readyIssues(ctx, *issueType)
		if err != nil {
			return err
		}
		return PrintJSON(map[string]any{"issues": items})
	}

	items, err := a.readyIssueRefs(ctx, *issueType)
	if err != nil {
		return err
	}
	return PrintJSON(map[string]any{"issues": items})
}

func (a *App) runDependency(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("dep")
		return nil
	}
	if len(args) == 0 {
		return &CLIError{Code: "usage", Message: "usage: ait dep <add|remove|list|tree> ...", ExitCode: 64}
	}

	switch args[0] {
	case "add":
		return a.runDepAdd(ctx, args[1:])
	case "remove":
		return a.runDepRemove(ctx, args[1:])
	case "list":
		return a.runDepList(ctx, args[1:])
	case "tree":
		return a.runDepTree(ctx, args[1:])
	default:
		return &CLIError{Code: "usage", Message: fmt.Sprintf("unknown dep subcommand %q", args[0]), ExitCode: 64}
	}
}

func (a *App) runDepAdd(ctx context.Context, args []string) error {
	long, args := extractLongFlag(args)
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("dep add")
		return nil
	}
	if len(args) != 2 {
		return &CLIError{Code: "usage", Message: "usage: ait dep add <blocked-id> <blocker-id>", ExitCode: 64}
	}
	blockedID := args[0]
	blockerID := args[1]

	blockedInternalID, err := a.resolveIssueID(ctx, blockedID)
	if err != nil {
		return err
	}
	blockerInternalID, err := a.resolveIssueID(ctx, blockerID)
	if err != nil {
		return err
	}

	if blockedInternalID == blockerInternalID {
		return &CLIError{Code: "validation", Message: "an issue cannot depend on itself", ExitCode: 65}
	}
	// Cycle check and insert share one write transaction so concurrent
	// opposite edges cannot both pass the check.
	err = a.withTx(ctx, func(tx *App) error {
		wouldCycle, err := tx.isReachable(ctx, blockerInternalID, blockedInternalID)
		if err != nil {
			return err
		}
		if wouldCycle {
			return &CLIError{Code: "validation", Message: "adding this dependency would create a cycle", ExitCode: 65}
		}
		_, err = tx.q.ExecContext(
			ctx,
			`INSERT INTO issue_dependencies (blocked_id, blocker_id, created_at) VALUES (?, ?, ?)`,
			blockedInternalID,
			blockerInternalID,
			NowUTC(),
		)
		return err
	})
	if err != nil {
		if dependencyAlreadyExists(err) {
			return &CLIError{Code: "validation", Message: "dependency already exists", ExitCode: 65}
		}
		return err
	}

	if long {
		return a.runDepList(ctx, []string{blockedID})
	}
	return PrintJSON(map[string]any{
		"ok":         true,
		"blocked_id": blockedID,
		"blocker_id": blockerID,
	})
}

func (a *App) runDepRemove(ctx context.Context, args []string) error {
	long, args := extractLongFlag(args)
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("dep remove")
		return nil
	}
	if len(args) != 2 {
		return &CLIError{Code: "usage", Message: "usage: ait dep remove <blocked-id> <blocker-id>", ExitCode: 64}
	}

	blockedInternalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}
	blockerInternalID, err := a.resolveIssueID(ctx, args[1])
	if err != nil {
		return err
	}

	result, err := a.q.ExecContext(
		ctx,
		`DELETE FROM issue_dependencies WHERE blocked_id = ? AND blocker_id = ?`,
		blockedInternalID,
		blockerInternalID,
	)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return &CLIError{Code: "not_found", Message: "dependency not found", ExitCode: 66}
	}

	if long {
		return a.runDepList(ctx, []string{args[0]})
	}
	return PrintJSON(map[string]any{
		"ok":         true,
		"blocked_id": args[0],
		"blocker_id": args[1],
	})
}

func (a *App) runDepList(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("dep list")
		return nil
	}
	if len(args) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait dep list <id>", ExitCode: 64}
	}
	internalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}
	issue, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}

	blockers, err := a.fetchBlockers(ctx, internalID)
	if err != nil {
		return err
	}
	blocks, err := a.fetchBlocks(ctx, internalID)
	if err != nil {
		return err
	}

	return PrintJSON(map[string]any{
		"issue_id": issue.ID,
		"blockers": blockers,
		"blocks":   blocks,
	})
}

func (a *App) runDepTree(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("dep tree")
		return nil
	}
	if len(args) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait dep tree <id>", ExitCode: 64}
	}
	ref, err := a.fetchIssueRef(ctx, args[0])
	if err != nil {
		return err
	}

	tree, err := a.buildDependencyTree(ctx, ref, map[string]bool{})
	if err != nil {
		return err
	}

	return PrintJSON(tree)
}

func (a *App) runNote(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("note")
		return nil
	}
	if len(args) == 0 {
		return &CLIError{Code: "usage", Message: "usage: ait note <add|list> ...", ExitCode: 64}
	}

	switch args[0] {
	case "add":
		return a.runNoteAdd(ctx, args[1:])
	case "list":
		return a.runNoteList(ctx, args[1:])
	default:
		return &CLIError{Code: "usage", Message: fmt.Sprintf("unknown note subcommand %q", args[0]), ExitCode: 64}
	}
}

func (a *App) runNoteAdd(ctx context.Context, args []string) error {
	long, args := extractLongFlag(args)
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("note add")
		return nil
	}
	if len(args) != 2 {
		return &CLIError{Code: "usage", Message: "usage: ait note add <id> <body>", ExitCode: 64}
	}
	internalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}
	issue, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}
	body := strings.TrimSpace(args[1])

	noteID, createdAt, err := a.addNote(ctx, internalID, body)
	if err != nil {
		return err
	}

	if long {
		return PrintJSON(Note{
			ID:        noteID,
			IssueID:   issue.ID,
			Body:      body,
			CreatedAt: createdAt,
		})
	}
	return PrintJSON(map[string]any{
		"ok":       true,
		"issue_id": issue.ID,
		"note_id":  noteID,
	})
}

// addNote inserts a note for the given issue and bumps the issue's updated_at,
// returning the new note's ID and creation timestamp. It does not print
// anything — that is the caller's job. Shared by `note add` and the --note
// paths of close/cancel, which attach a note without emitting a separate JSON
// document of their own.
func (a *App) addNote(ctx context.Context, internalID int64, body string) (string, string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", "", &CLIError{Code: "validation", Message: "note body is required", ExitCode: 65}
	}

	noteID, err := NewID()
	if err != nil {
		return "", "", err
	}
	createdAt := NowUTC()

	err = a.withTx(ctx, func(tx *App) error {
		if _, err := tx.q.ExecContext(
			ctx,
			`INSERT INTO issue_notes (id, issue_id, body, created_at) VALUES (?, ?, ?, ?)`,
			noteID,
			internalID,
			body,
			createdAt,
		); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `UPDATE issues SET updated_at = ? WHERE id = ?`, NowUTC(), internalID)
		return err
	})
	if err != nil {
		return "", "", err
	}

	return noteID, createdAt, nil
}

func (a *App) runNoteList(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("note list")
		return nil
	}
	if len(args) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait note list <id>", ExitCode: 64}
	}
	internalID, err := a.resolveIssueID(ctx, args[0])
	if err != nil {
		return err
	}
	issue, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}

	items, err := a.fetchNotes(ctx, internalID)
	if err != nil {
		return err
	}

	return PrintJSON(map[string]any{"issue_id": issue.ID, "notes": items})
}

func (a *App) runExport(ctx context.Context, args []string) error {
	// Extract --output from anywhere in args since the ID is positional.
	var outputPath string
	var filtered []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			PrintCommandHelp("export")
			return nil
		}
		if args[i] == "--output" && i+1 < len(args) {
			outputPath = args[i+1]
			i++ // skip value
		} else if strings.HasPrefix(args[i], "--output=") {
			outputPath = strings.TrimPrefix(args[i], "--output=")
		} else {
			filtered = append(filtered, args[i])
		}
	}

	if len(filtered) != 1 {
		return &CLIError{Code: "usage", Message: "usage: ait export <id> [--output path.md]", ExitCode: 64}
	}

	internalID, err := a.resolveIssueID(ctx, filtered[0])
	if err != nil {
		return err
	}

	root, err := a.fetchIssueByInternalID(ctx, internalID)
	if err != nil {
		return err
	}

	descendants, err := a.fetchAllDescendants(ctx, internalID)
	if err != nil {
		return err
	}

	// Build notes and blockers maps for root + all descendants
	notesMap := make(map[string][]Note)
	blockersMap := make(map[string][]IssueRef)

	allIssues := append([]Issue{root}, descendants...)
	for _, iss := range allIssues {
		issInternalID, err := a.resolveIssueID(ctx, iss.ID)
		if err != nil {
			return err
		}
		notes, err := a.fetchNotes(ctx, issInternalID)
		if err != nil {
			return err
		}
		if len(notes) > 0 {
			notesMap[iss.ID] = notes
		}
		blockers, err := a.fetchBlockers(ctx, issInternalID)
		if err != nil {
			return err
		}
		if len(blockers) > 0 {
			blockersMap[iss.ID] = blockers
		}
	}

	md := FormatMarkdownExport(root, descendants, notesMap, blockersMap)

	if strings.TrimSpace(outputPath) != "" {
		return os.WriteFile(outputPath, []byte(md), 0o644)
	}

	fmt.Print(md)
	return nil
}

func (a *App) runFlush(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("flush", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "")
	summary := fs.String("summary", "", "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(args); err != nil {
		if isHelpRequested(err) {
			PrintCommandHelp("flush")
			return nil
		}
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if err := rejectExtraArgs(fs); err != nil {
		return err
	}

	result, err := a.flushTerminalIssues(ctx, *dryRun, *summary)
	if err != nil {
		return err
	}

	return PrintJSON(result)
}

func (a *App) runLog(ctx context.Context, args []string) error {
	// Check for subcommands before flag parsing.
	if len(args) > 0 && args[0] == "purge" {
		return a.runLogPurge(ctx, args[1:])
	}
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		PrintCommandHelp("log")
		return nil
	}

	fs := flag.NewFlagSet("log", flag.ContinueOnError)
	last := fs.Int("last", 0, "")
	since := fs.String("since", "", "")
	long := fs.Bool("long", false, "")
	search := fs.String("search", "", "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(args); err != nil {
		if isHelpRequested(err) {
			PrintCommandHelp("log")
			return nil
		}
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if err := rejectExtraArgs(fs); err != nil {
		return err
	}

	entries, err := a.fetchFlushHistory(ctx, *last, *since)
	if err != nil {
		return err
	}

	// Apply search filter if set.
	if strings.TrimSpace(*search) != "" {
		term := strings.ToLower(strings.TrimSpace(*search))
		var filtered []FlushHistoryEntry
		for _, e := range entries {
			var matchingItems []FlushHistoryItem
			for _, item := range e.Items {
				if strings.Contains(strings.ToLower(item.Title), term) ||
					strings.Contains(strings.ToLower(item.CloseReason), term) {
					matchingItems = append(matchingItems, item)
				}
			}
			if len(matchingItems) > 0 {
				e.Items = matchingItems
				filtered = append(filtered, e)
			}
		}
		entries = filtered
	}

	if *long {
		if entries == nil {
			entries = make([]FlushHistoryEntry, 0)
		}
		return PrintJSON(entries)
	}

	// Slim output: root items only (unless searching), with item count.
	summaries := make([]FlushHistoryEntrySummary, 0, len(entries))
	isSearching := strings.TrimSpace(*search) != ""
	for _, e := range entries {
		s := FlushHistoryEntrySummary{
			ID:        e.ID,
			Summary:   e.Summary,
			FlushedAt: e.FlushedAt,
			ItemCount: len(e.Items),
			Items:     make([]FlushHistoryItemRef, 0),
		}
		for _, item := range e.Items {
			if isSearching || item.ParentPublicID == nil {
				s.Items = append(s.Items, FlushHistoryItemRef{
					PublicID: item.PublicID,
					Type:     item.Type,
					Title:    item.Title,
					Priority: item.Priority,
				})
			}
		}
		summaries = append(summaries, s)
	}
	return PrintJSON(summaries)
}

func (a *App) runLogPurge(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("log purge", flag.ContinueOnError)
	before := fs.String("before", "", "")
	keep := fs.Int("keep", 0, "")
	full := fs.Bool("full", false, "")
	fs.SetOutput(io.Discard)

	if err := fs.Parse(args); err != nil {
		if isHelpRequested(err) {
			PrintCommandHelp("log purge")
			return nil
		}
		return &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	if err := rejectExtraArgs(fs); err != nil {
		return err
	}

	result, err := a.purgeFlushHistory(ctx, *before, *keep, *full)
	if err != nil {
		return err
	}

	return PrintJSON(result)
}
