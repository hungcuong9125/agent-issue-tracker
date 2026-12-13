package ait

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// truncateTitle keeps the first max grapheme clusters of s, with an ellipsis
// when it cuts; invalid UTF-8 becomes U+FFFD so the output is always valid.
func truncateTitle(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}

	starts := graphemeClusterStarts(s)
	if len(starts) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return s[:starts[max-1]] + "…"
}

// graphemeClusterStarts returns the byte offset of every grapheme cluster in s.
// It implements the UAX #29 rules that matter for titles (combining marks,
// variation selectors, emoji modifiers, ZWJ sequences, regional indicators).
func graphemeClusterStarts(s string) []int {
	starts := make([]int, 0, len(s))
	var prev rune
	var prevIsZWJ bool
	regionalIndicators := 0

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if i == 0 || breaksBefore(prev, r, prevIsZWJ, regionalIndicators) {
			starts = append(starts, i)
		}

		switch {
		case r == '\u200D':
			prevIsZWJ = true
		case isRegionalIndicator(r) && isRegionalIndicator(prev):
			prevIsZWJ = false
			regionalIndicators++
		case isRegionalIndicator(r):
			prevIsZWJ = false
			regionalIndicators = 1
		default:
			prevIsZWJ = false
			regionalIndicators = 0
		}

		prev = r
		i += size
	}

	return starts
}

// breaksBefore reports whether a grapheme cluster boundary falls between prev
// and next. regionalIndicators counts the run of regional indicators ending at
// prev (0 when prev is not one).
func breaksBefore(prev, next rune, prevIsZWJ bool, regionalIndicators int) bool {
	switch {
	case prevIsZWJ, next == '\u200D', isGraphemeExtend(next):
		return false
	case prev == '\r' && next == '\n':
		return false
	case isRegionalIndicator(prev) && isRegionalIndicator(next) && regionalIndicators%2 == 1:
		return false
	}
	return true
}

// isGraphemeExtend reports whether r attaches to the preceding cluster.
func isGraphemeExtend(r rune) bool {
	if unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) {
		return true
	}
	switch {
	case r == '\u200C': // zero-width non-joiner
		return true
	case r >= 0xFE00 && r <= 0xFE0F: // variation selectors
		return true
	case r >= 0x1F3FB && r <= 0x1F3FF: // emoji skin-tone modifiers
		return true
	case r >= 0xE0020 && r <= 0xE007F: // emoji tag sequences
		return true
	case r >= 0xE0100 && r <= 0xE01EF: // variation selectors supplement
		return true
	}
	return false
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

type groupedIssues struct {
	roots            []Issue
	childrenByParent map[string][]Issue
}

func groupIssues(issues []Issue) groupedIssues {
	g := groupedIssues{childrenByParent: make(map[string][]Issue, len(issues))}

	matched := make(map[string]bool, len(issues))
	for _, iss := range issues {
		matched[iss.ID] = true
	}

	for _, iss := range issues {
		// An issue whose parent was filtered out or lies on another page is
		// promoted to a display root so its matching descendants stay visible;
		// no non-matching ancestor is added.
		if iss.ParentID == nil || !matched[*iss.ParentID] {
			g.roots = append(g.roots, iss)
			continue
		}
		g.childrenByParent[*iss.ParentID] = append(g.childrenByParent[*iss.ParentID], iss)
	}

	// Sort roots: initiatives first, then epics, then tasks
	initiatives := make([]Issue, 0)
	epics := make([]Issue, 0)
	tasks := make([]Issue, 0)
	for _, r := range g.roots {
		switch r.Type {
		case "initiative":
			initiatives = append(initiatives, r)
		case "epic":
			epics = append(epics, r)
		default:
			tasks = append(tasks, r)
		}
	}
	g.roots = append(append(initiatives, epics...), tasks...)
	return g
}

// childSuffix extracts the ".N" suffix from a child's ID relative to its parent.
func childSuffix(childID, parentID string) string {
	if strings.HasPrefix(childID, parentID) {
		return childID[len(parentID):]
	}
	return childID
}

// FormatHumanList renders a compact tabular view with epics and grouped children.
func FormatHumanList(issues []Issue) string {
	if len(issues) == 0 {
		return ""
	}

	g := groupIssues(issues)
	var b strings.Builder

	for i, root := range g.roots {
		if i > 0 {
			b.WriteString("\n")
		}

		typeLabel := ""
		switch root.Type {
		case "initiative":
			typeLabel = "init"
		case "epic":
			typeLabel = "epic"
		}

		b.WriteString(fmt.Sprintf("%-11s  %-45s  %-4s  %-2s  %s\n",
			root.ID,
			truncateTitle(root.Title, 45),
			typeLabel,
			root.Priority,
			root.Status,
		))

		writeHumanChildren(&b, g, root.ID, root.ID, 1)
	}

	return b.String()
}

func writeHumanChildren(b *strings.Builder, g groupedIssues, parentID, rootID string, depth int) {
	children := g.childrenByParent[parentID]
	indent := strings.Repeat("  ", depth)
	// Keep the suffix column width positive: 11-2*depth goes non-positive from
	// depth 6 on, and a negative width hands fmt a nonsensical column.
	suffixWidth := 11 - 2*depth
	if suffixWidth < 1 {
		suffixWidth = 1
	}
	for _, child := range children {
		suffix := childSuffix(child.ID, rootID)
		b.WriteString(fmt.Sprintf("%s%-*s  %-45s        %-2s  %s\n",
			indent,
			suffixWidth,
			suffix,
			truncateTitle(child.Title, 45),
			child.Priority,
			child.Status,
		))
		writeHumanChildren(b, g, child.ID, rootID, depth+1)
	}
}

// FormatTreeList renders a parent-child hierarchy using tree connectors.
func FormatTreeList(issues []Issue) string {
	if len(issues) == 0 {
		return ""
	}

	g := groupIssues(issues)
	var b strings.Builder

	for _, root := range g.roots {
		b.WriteString(fmt.Sprintf("%s  %s  (%s, %s, %s)\n",
			root.ID,
			truncateTitle(root.Title, 45),
			root.Type,
			root.Priority,
			root.Status,
		))

		writeTreeChildren(&b, g, root.ID, "")
	}

	return b.String()
}

func writeTreeChildren(b *strings.Builder, g groupedIssues, parentID, prefix string) {
	children := g.childrenByParent[parentID]
	for j, child := range children {
		isLast := j == len(children)-1
		connector := "├── "
		if isLast {
			connector = "└── "
		}
		b.WriteString(fmt.Sprintf("%s%s%s  %s  (%s, %s)\n",
			prefix,
			connector,
			child.ID,
			truncateTitle(child.Title, 45),
			child.Priority,
			child.Status,
		))
		childPrefix := prefix + "│   "
		if isLast {
			childPrefix = prefix + "    "
		}
		writeTreeChildren(b, g, child.ID, childPrefix)
	}
}

func statusCheckbox(status string) string {
	switch status {
	case StatusClosed:
		return "[x]"
	case StatusCancelled:
		return "[-]"
	default:
		return "[ ]"
	}
}

// FormatMarkdownExport renders a Markdown briefing for an issue and its descendants.
func FormatMarkdownExport(root Issue, children []Issue, notesMap map[string][]Note, blockersMap map[string][]IssueRef) string {
	var b strings.Builder

	// Header
	b.WriteString(fmt.Sprintf("# %s (`%s`) — %s\n", root.Title, root.ID, root.Priority))
	if root.Description != "" {
		b.WriteString("\n")
		b.WriteString(root.Description)
		b.WriteString("\n")
	}

	// Root notes
	if notes, ok := notesMap[root.ID]; ok && len(notes) > 0 {
		b.WriteString("\n**Notes:**\n")
		for _, n := range notes {
			date := n.CreatedAt[:10]
			b.WriteString(fmt.Sprintf("- %s: %s\n", date, n.Body))
		}
	}

	// Root dependencies
	if blockers, ok := blockersMap[root.ID]; ok && len(blockers) > 0 {
		ids := make([]string, len(blockers))
		for i, bl := range blockers {
			ids[i] = "`" + bl.ID + "`"
		}
		b.WriteString(fmt.Sprintf("\n**Dependencies:** blocked by %s\n", strings.Join(ids, ", ")))
	}

	// Sort children by priority then creation order (stable sort preserves creation order)
	sorted := make([]Issue, len(children))
	copy(sorted, children)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Priority < sorted[j].Priority
	})

	if len(sorted) > 0 {
		childLabel := "Tasks"
		if root.Type == "initiative" {
			childLabel = "Epics"
		}
		b.WriteString(fmt.Sprintf("\n## %s\n\n", childLabel))
		for _, child := range sorted {
			checkbox := statusCheckbox(child.Status)
			b.WriteString(fmt.Sprintf("- %s **%s** (`%s`) — %s\n", checkbox, child.Title, child.ID, child.Priority))

			if child.Description != "" {
				b.WriteString("\n")
				b.WriteString(fmt.Sprintf("  %s\n", child.Description))
			}

			if blockers, ok := blockersMap[child.ID]; ok && len(blockers) > 0 {
				ids := make([]string, len(blockers))
				for i, bl := range blockers {
					ids[i] = "`" + bl.ID + "`"
				}
				b.WriteString(fmt.Sprintf("\n  **Dependencies:** blocked by %s\n", strings.Join(ids, ", ")))
			}

			if notes, ok := notesMap[child.ID]; ok && len(notes) > 0 {
				b.WriteString("\n  **Notes:**\n")
				for _, n := range notes {
					date := n.CreatedAt[:10]
					b.WriteString(fmt.Sprintf("  - %s: %s\n", date, n.Body))
				}
			}
		}
	}

	// Summary
	total := len(sorted)
	if total > 0 {
		var open, closed, cancelled int
		for _, child := range sorted {
			switch child.Status {
			case StatusClosed:
				closed++
			case StatusCancelled:
				cancelled++
			default:
				open++
			}
		}
		b.WriteString(fmt.Sprintf("\n## Summary\n\n- Total: %d | Open: %d | Closed: %d | Cancelled: %d\n", total, open, closed, cancelled))
	}

	return b.String()
}
