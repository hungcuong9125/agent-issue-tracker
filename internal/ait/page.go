package ait

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
)

// page holds the --sort, --limit and --offset flags of list and search. Fork
// addition, kept out of app.go so upstream merges stay small.
type page struct {
	sort   string
	limit  int
	offset int
	paged  bool // --limit was given
}

func (p *page) register(fs *flag.FlagSet) {
	fs.StringVar(&p.sort, "sort", "oldest", "")
	fs.IntVar(&p.limit, "limit", 0, "")
	fs.IntVar(&p.offset, "offset", 0, "")
}

// check validates the flags once fs has been parsed.
func (p *page) check(fs *flag.FlagSet) error {
	fs.Visit(func(f *flag.Flag) {
		p.paged = p.paged || f.Name == "limit"
	})
	message := ""
	switch {
	case p.paged && p.limit <= 0:
		message = "--limit must be a positive integer"
	case p.offset < 0:
		message = "--offset must be a non-negative integer"
	case !p.paged && p.offset != 0:
		message = "--offset requires --limit"
	case p.sort != "oldest" && p.sort != "newest":
		message = "--sort must be one of: oldest, newest"
	default:
		return nil
	}
	return &CLIError{Code: "usage", Message: message, ExitCode: 64}
}

// clause is the end of a query over issues i. Timestamps have one-second
// resolution, so the id decides ties; without it pages could overlap.
func (p *page) clause() string {
	direction := "ASC"
	if p.sort == "newest" {
		direction = "DESC"
	}
	clause := fmt.Sprintf(" ORDER BY i.created_at %s, i.id %s", direction, direction)
	if p.paged {
		clause += fmt.Sprintf(" LIMIT %d OFFSET %d", p.limit, p.offset)
	}
	return clause
}

// addTotals adds total_count and has_more to a paged response. An unpaged one
// keeps its original shape.
func (p *page) addTotals(ctx context.Context, a *App, response map[string]any, shown int, where string, params []any) error {
	if !p.paged {
		return nil
	}
	var total int
	if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM issues i"+where, params...).Scan(&total); err != nil {
		return err
	}
	response["total_count"] = total
	response["has_more"] = p.offset+shown < total
	return nil
}

// takePageFlags pulls the page flags out of search's arguments, on either side
// of the keyword. Everything else, including words starting with "-", is left
// for the caller.
func takePageFlags(args []string) (p page, rest []string, err error) {
	var flags []string
	for i := 0; i < len(args); i++ {
		name, _, hasValue := strings.Cut(args[i], "=")
		if name != "--sort" && name != "--limit" && name != "--offset" {
			rest = append(rest, args[i])
			continue
		}
		flags = append(flags, args[i])
		if !hasValue && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}

	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	p.register(fs)
	if err := fs.Parse(flags); err != nil {
		return p, nil, &CLIError{Code: "usage", Message: err.Error(), ExitCode: 64}
	}
	return p, rest, p.check(fs)
}
