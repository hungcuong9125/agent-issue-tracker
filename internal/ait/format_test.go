package ait

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func idPtr(s string) *string { return &s }

// --- truncateTitle: UTF-8 / grapheme-cluster safety ---

func TestTruncateTitleGraphemeClusterCases(t *testing.T) {
	nfdE := "e\u0301"                                      // e + COMBINING ACUTE ACCENT (NFD)
	heart := "\u2764\uFE0F"                                // HEAVY BLACK HEART + VARIATION SELECTOR-16
	family := "\U0001F468\u200D\U0001F469\u200D\U0001F467" // ZWJ family sequence
	rocket := "\U0001F680"

	cases := []struct {
		name  string
		title string
		max   int
		want  string
	}{
		{"empty", "", 45, ""},
		{"ascii_short", "short title", 45, "short title"},
		{"ascii_exactly_max", strings.Repeat("a", 45), 45, strings.Repeat("a", 45)},
		{"ascii_over_max", strings.Repeat("a", 46), 45, strings.Repeat("a", 44) + "…"},
		{"vietnamese_nfc_under_max", "Đồng bộ hoá dữ liệu", 45, "Đồng bộ hoá dữ liệu"},
		{"vietnamese_nfc_over_max", strings.Repeat("ế", 60), 45, strings.Repeat("ế", 44) + "…"},
		{"vietnamese_nfd_over_max", strings.Repeat(nfdE, 60), 45, strings.Repeat(nfdE, 44) + "…"},
		{"vietnamese_nfd_exactly_max", strings.Repeat(nfdE, 45), 45, strings.Repeat(nfdE, 45)},
		{"emoji_4byte_over_max", strings.Repeat(rocket, 60), 45, strings.Repeat(rocket, 44) + "…"},
		{"emoji_4byte_exactly_max", strings.Repeat(rocket, 45), 45, strings.Repeat(rocket, 45)},
		{"variation_selector_over_max", strings.Repeat(heart, 60), 45, strings.Repeat(heart, 44) + "…"},
		{"zwj_family_under_max", strings.Repeat(family, 20), 45, strings.Repeat(family, 20)},
		{"zwj_family_over_max", strings.Repeat(family, 20), 5, strings.Repeat(family, 4) + "…"},
		{"zwj_family_max_one", strings.Repeat(family, 3), 1, "…"},
		{"max_zero", "anything at all", 0, ""},
		{"max_negative", "anything at all", -7, ""},
		{"invalid_utf8_short", "caf\xe9 latte", 45, "caf\uFFFD latte"},
		{"invalid_utf8_truncated", strings.Repeat(rocket, 60) + "\xff", 45, strings.Repeat(rocket, 44) + "…"},
		{"truncated_split_sequence", "abc\xe2\x9c", 45, "abc\uFFFD"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateTitle(tc.title, tc.max)
			if got != tc.want {
				t.Fatalf("truncateTitle(%q, %d) = %q, want %q", tc.title, tc.max, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("truncateTitle(%q, %d) returned invalid UTF-8: %q", tc.title, tc.max, got)
			}
			if utf8.ValidString(tc.title) && tc.max >= 1 {
				body := strings.TrimSuffix(got, "…")
				if !strings.HasPrefix(tc.title, body) {
					t.Fatalf("truncateTitle(%q, %d) = %q is not a prefix of the input", tc.title, tc.max, got)
				}
			}
		})
	}
}

func TestTruncateTitleBreaksNonEmojiZWJSequences(t *testing.T) {
	// ZWJ only joins emoji: plain text glued with U+200D must not collapse into
	// one cluster, or any title could dodge the max by interleaving ZWJs.
	title := strings.Repeat("a\u200D", 60)
	got := truncateTitle(title, 45)

	if got == title {
		t.Fatalf("non-emoji ZWJ sequence bypassed the max: got the whole %d-rune title", utf8.RuneCountInString(got))
	}
	if want := strings.Repeat("a\u200D", 44) + "…"; got != want {
		t.Fatalf("truncateTitle(non-emoji ZWJ, 45) = %q, want %q", got, want)
	}

	// The same guard holds for Vietnamese letters and for interleaved text.
	for _, tc := range []struct {
		name  string
		title string
	}{
		{"vietnamese", strings.Repeat("ế\u200D", 60)},
		{"mixed", strings.Repeat("ab\u200D", 60)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateTitle(tc.title, 45)
			if !utf8.ValidString(got) {
				t.Fatalf("expected valid UTF-8, got %q", got)
			}
			if !strings.HasSuffix(got, "…") {
				t.Fatalf("expected the title to be truncated, got %q", got)
			}
			if n := utf8.RuneCountInString(got); n > 45*2+1 {
				t.Fatalf("expected at most 45 clusters plus the ellipsis, got %d runes in %q", n, got)
			}
		})
	}

	// A ZWJ that joins emoji still binds its cluster together.
	family := "\U0001F468\u200D\U0001F469\u200D\U0001F467"
	if got, want := truncateTitle(strings.Repeat(family, 3), 2), family+"…"; got != want {
		t.Fatalf("emoji ZWJ sequence lost its clusters: got %q, want %q", got, want)
	}
	// A ZWJ followed by plain text ends the emoji cluster instead of swallowing
	// it, so the truncated output never gains runes from a dangling joiner.
	if got, want := truncateTitle("\U0001F468\u200Dabc", 2), "\U0001F468\u200D…"; got != want {
		t.Fatalf("truncateTitle(%q, 2) = %q, want %q", "\U0001F468\u200Dabc", got, want)
	}
}

func TestTruncateTitleKeepsFlagPairsTogether(t *testing.T) {
	flag := "\U0001F1FB\U0001F1F3" // 🇻🇳 = two regional indicators, one cluster

	cases := []struct {
		name  string
		title string
		max   int
		want  string
	}{
		{"pairs_over_max", strings.Repeat(flag, 60), 45, strings.Repeat(flag, 44) + "…"},
		{"pairs_under_max", strings.Repeat(flag, 20), 45, strings.Repeat(flag, 20)},
		{"pairs_exactly_max", strings.Repeat(flag, 45), 45, strings.Repeat(flag, 45)},
		{"pairs_max_one", strings.Repeat(flag, 2), 1, "…"},
		{"pairs_cut_on_a_pair_boundary", strings.Repeat(flag, 3), 2, flag + "…"},
		{"even_indicator_run_pairs_up", strings.Repeat("\U0001F1FB", 60), 45, strings.Repeat("\U0001F1FB", 60)},
		{"odd_indicator_run_truncates_on_a_pair_boundary", strings.Repeat("\U0001F1FB", 91), 45, strings.Repeat("\U0001F1FB", 88) + "…"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateTitle(tc.title, tc.max)
			if got != tc.want {
				t.Fatalf("truncateTitle(%q, %d) = %q, want %q", tc.title, tc.max, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("truncateTitle(%q, %d) returned invalid UTF-8: %q", tc.title, tc.max, got)
			}
		})
	}

	// A pair must never be split in half at the truncation point.
	got := truncateTitle(strings.Repeat(flag, 60), 45)
	if strings.HasSuffix(strings.TrimSuffix(got, "…"), "\U0001F1FB") {
		t.Fatalf("truncation split a flag pair: %q", got)
	}
}

func TestTruncateTitleKeepsCombiningMarksAttached(t *testing.T) {
	title := strings.Repeat("e\u0301", 60)
	got := truncateTitle(title, 45)

	if !utf8.ValidString(got) {
		t.Fatalf("expected valid UTF-8, got %q", got)
	}
	if n := strings.Count(got, "e"); n != 44 {
		t.Fatalf("expected 44 base runes kept, got %d in %q", n, got)
	}
	if n := strings.Count(got, "\u0301"); n != 44 {
		t.Fatalf("expected 44 combining marks kept (none orphaned), got %d in %q", n, got)
	}
	if !strings.HasSuffix(got, "\u0301…") {
		t.Fatalf("expected truncation after a complete cluster, got %q", got)
	}
}

// --- groupIssues: orphan promotion ---

func TestGroupIssuesPromotesIssuesWithFilteredParent(t *testing.T) {
	initiative := Issue{ID: "PROJ-1", Type: "initiative", Title: "Vision", Status: StatusOpen, Priority: "P2"}
	epic := Issue{ID: "PROJ-2", Type: "epic", Title: "Epic", Status: StatusOpen, Priority: "P2", ParentID: idPtr("PROJ-1")}
	task := Issue{ID: "PROJ-2.1", Type: "task", Title: "Task", Status: StatusOpen, Priority: "P2", ParentID: idPtr("PROJ-2")}
	// Parent PROJ-9 is not part of the matched set: this issue must be promoted.
	orphan := Issue{ID: "PROJ-9.1", Type: "task", Title: "Orphan", Status: StatusOpen, Priority: "P1", ParentID: idPtr("PROJ-9")}
	orphanChild := Issue{ID: "PROJ-9.1.1", Type: "task", Title: "Orphan child", Status: StatusOpen, Priority: "P1", ParentID: idPtr("PROJ-9.1")}

	g := groupIssues([]Issue{initiative, epic, task, orphan, orphanChild})

	if len(g.roots) != 2 {
		t.Fatalf("expected 2 roots (initiative + promoted orphan), got %d: %+v", len(g.roots), g.roots)
	}
	if g.roots[0].ID != "PROJ-1" || g.roots[1].ID != "PROJ-9.1" {
		t.Fatalf("unexpected root order: %s, %s", g.roots[0].ID, g.roots[1].ID)
	}
	if ids := idsOf(g.childrenByParent["PROJ-1"]); len(ids) != 1 || ids[0] != "PROJ-2" {
		t.Fatalf("expected epic nested under initiative, got %v", ids)
	}
	if ids := idsOf(g.childrenByParent["PROJ-2"]); len(ids) != 1 || ids[0] != "PROJ-2.1" {
		t.Fatalf("expected task nested under epic, got %v", ids)
	}
	if ids := idsOf(g.childrenByParent["PROJ-9.1"]); len(ids) != 1 || ids[0] != "PROJ-9.1.1" {
		t.Fatalf("expected matching descendant to stay nested under the promoted root, got %v", ids)
	}
}

func TestGroupIssuesDoesNotPromoteReachableIssues(t *testing.T) {
	root := Issue{ID: "PROJ-1", Type: "epic", Title: "Epic", Status: StatusOpen, Priority: "P2"}
	child := Issue{ID: "PROJ-1.1", Type: "task", Title: "Child", Status: StatusOpen, Priority: "P2", ParentID: idPtr("PROJ-1")}
	grandchild := Issue{ID: "PROJ-1.1.1", Type: "task", Title: "Grandchild", Status: StatusOpen, Priority: "P2", ParentID: idPtr("PROJ-1.1")}

	g := groupIssues([]Issue{root, child, grandchild})
	if ids := idsOf(g.roots); len(ids) != 1 || ids[0] != "PROJ-1" {
		t.Fatalf("expected only the real root, got %v", ids)
	}
}

func idsOf(issues []Issue) []string {
	out := make([]string, len(issues))
	for i, iss := range issues {
		out[i] = iss.ID
	}
	return out
}

// --- FormatTreeList / FormatHumanList: every matched issue is rendered ---

func displayFixture() []Issue {
	root := Issue{ID: "PROJ-a", Type: "initiative", Title: "Vision", Status: StatusOpen, Priority: "P2"}
	epic := Issue{ID: "PROJ-a.1", Type: "epic", Title: "Epic", Status: StatusOpen, Priority: "P2", ParentID: idPtr("PROJ-a")}
	taskA := Issue{ID: "PROJ-a.1.1", Type: "task", Title: "Task A", Status: StatusOpen, Priority: "P2", ParentID: idPtr("PROJ-a.1")}
	taskB := Issue{ID: "PROJ-a.1.2", Type: "task", Title: "Task B", Status: StatusInProgress, Priority: "P2", ParentID: idPtr("PROJ-a.1")}
	// Parent of this task (PROJ-x) is filtered out of the matched set.
	orphanTask := Issue{ID: "PROJ-x.1", Type: "task", Title: "Orphan task", Status: StatusOpen, Priority: "P1", ParentID: idPtr("PROJ-x")}
	orphanChild := Issue{ID: "PROJ-x.1.1", Type: "task", Title: "Orphan child", Status: StatusOpen, Priority: "P3", ParentID: idPtr("PROJ-x.1")}
	return []Issue{root, epic, taskA, taskB, orphanTask, orphanChild}
}

func TestFormatTreeListRendersEveryIssueOnce(t *testing.T) {
	issues := displayFixture()
	out := FormatTreeList(issues)

	if !utf8.ValidString(out) {
		t.Fatalf("expected valid UTF-8 tree output, got %q", out)
	}
	for _, iss := range issues {
		if n := strings.Count(out, iss.ID+"  "); n != 1 {
			t.Fatalf("expected %s exactly once in tree output, got %d:\n%s", iss.ID, n, out)
		}
	}
	if !strings.Contains(out, "PROJ-x.1  Orphan task  (task, P1, open)") {
		t.Fatalf("expected the promoted orphan task at root level:\n%s", out)
	}
	if !strings.Contains(out, "└── PROJ-x.1.1  Orphan child  (P3, open)") {
		t.Fatalf("expected the matching descendant nested under the promoted root:\n%s", out)
	}
}

func TestFormatHumanListRendersEveryIssueOnce(t *testing.T) {
	issues := displayFixture()
	out := FormatHumanList(issues)

	if !utf8.ValidString(out) {
		t.Fatalf("expected valid UTF-8 human output, got %q", out)
	}
	ids := humanIDsFromOutput(out)
	if len(ids) != len(issues) {
		t.Fatalf("expected %d rendered ids, got %d:\n%s", len(issues), len(ids), out)
	}
	seen := map[string]int{}
	for _, id := range ids {
		seen[id]++
	}
	for _, iss := range issues {
		if seen[iss.ID] != 1 {
			t.Fatalf("expected %s exactly once in human output, got %d:\n%s", iss.ID, seen[iss.ID], out)
		}
	}
}

func TestFormatHumanListDeepHierarchyIndent(t *testing.T) {
	var issues []Issue
	prevID := ""
	for depth := 0; depth < 12; depth++ {
		id := "PROJ-r"
		for i := 0; i < depth; i++ {
			id += ".1"
		}
		iss := Issue{ID: id, Type: "task", Title: "level cluster", Status: StatusOpen, Priority: "P2"}
		if prevID != "" {
			iss.ParentID = idPtr(prevID)
		}
		issues = append(issues, iss)
		prevID = id
	}

	out := FormatHumanList(issues)
	if !utf8.ValidString(out) {
		t.Fatalf("expected valid UTF-8 output, got %q", out)
	}
	if got, want := len(humanIDsFromOutput(out)), len(issues); got != want {
		t.Fatalf("expected %d rendered ids, got %d:\n%s", want, got, out)
	}

	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != len(issues) {
		t.Fatalf("expected %d lines, got %d:\n%s", len(issues), len(lines), out)
	}
	for depth, line := range lines {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent != 2*depth {
			t.Fatalf("depth %d: expected %d spaces of indent, got %d in %q", depth, 2*depth, indent, line)
		}
		if !strings.Contains(line, "level cluster") {
			t.Fatalf("depth %d: expected the title in %q", depth, line)
		}
	}
}

// --- output parser used by the assertions above ---

func humanIDsFromOutput(out string) []string {
	var ids []string
	root := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if strings.HasPrefix(line, " ") {
			ids = append(ids, root+fields[0])
			continue
		}
		root = fields[0]
		ids = append(ids, root)
	}
	return ids
}
