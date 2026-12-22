package ait

import (
	"os"
	"os/exec"
	"strings"
)

const editorCreateHelp = `# Enter issue details. First line is the title, everything after
# a blank line is the description. Lines starting with # are ignored.
# Save and close the editor to create the issue; leave it empty to abort.
`

const editorUpdateHelp = `# Edit issue details. First line is the title, everything after
# a blank line is the description. These help lines are removed on save;
# every other line is kept, including lines starting with #.
# Save and close the editor to apply the changes; leave it empty to abort.
`

// EditIssueMessage opens $EDITOR (falling back to vi) with a template and
// parses the result into a title and description, similar to git commit.
// If initialTitle/initialDescription are non-empty they are pre-populated for
// the user to edit.
func EditIssueMessage(initialTitle, initialDescription string) (title, description string, err error) {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}

	tmp, err := os.CreateTemp("", "ait-edit-*.md")
	if err != nil {
		return "", "", &CLIError{Code: "io", Message: "cannot create temp file: " + err.Error(), ExitCode: 73}
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	var body strings.Builder
	creating := initialTitle == "" && initialDescription == ""
	if creating {
		body.WriteString("\n")
		body.WriteString(editorCreateHelp)
	} else {
		body.WriteString(initialTitle)
		body.WriteString("\n\n")
		body.WriteString(initialDescription)
		if initialDescription != "" {
			body.WriteString("\n")
		}
		body.WriteString("\n")
		body.WriteString(editorUpdateHelp)
	}

	if _, err := tmp.WriteString(body.String()); err != nil {
		tmp.Close()
		return "", "", &CLIError{Code: "io", Message: "cannot write temp file: " + err.Error(), ExitCode: 73}
	}
	tmp.Close()

	cmd := exec.Command(editor, tmpPath)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return "", "", &CLIError{Code: "io", Message: "editor exited with error: " + err.Error(), ExitCode: 1}
	}

	data, err := os.ReadFile(tmpPath)
	if err != nil {
		return "", "", &CLIError{Code: "io", Message: "cannot read temp file: " + err.Error(), ExitCode: 73}
	}

	if creating {
		return parseEditorMessage(string(data))
	}
	return parseEditorUpdate(string(data), initialTitle, initialDescription)
}

// parseEditorUpdate reads back an edited issue. A field the user did not touch
// is returned exactly as stored, surrounding whitespace included.
func parseEditorUpdate(raw, initialTitle, initialDescription string) (title, description string, err error) {
	raw = stripUpdateHelp(raw)

	title = initialTitle
	rest, untouched := strings.CutPrefix(raw, initialTitle+"\n")
	if !untouched {
		var first string
		first, rest, _ = strings.Cut(strings.TrimSpace(raw), "\n")
		if first = strings.TrimSpace(first); first == "" {
			return "", "", &CLIError{Code: "validation", Message: "aborted: empty title", ExitCode: 1}
		}
		if first != strings.TrimSpace(initialTitle) {
			title = first
		}
	}

	description = strings.TrimSpace(rest)
	if description == strings.TrimSpace(initialDescription) {
		description = initialDescription
	}
	return title, description, nil
}

// stripUpdateHelp removes the last occurrence of each help line. The template
// puts the help last, so a description quoting the help keeps its own copy.
func stripUpdateHelp(raw string) string {
	help := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(editorUpdateHelp), "\n") {
		help[line] = true
	}

	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); help[line] {
			delete(help, line)
			lines = append(lines[:i], lines[i+1:]...)
		}
	}
	return strings.Join(lines, "\n")
}

// parseEditorMessage extracts a title and description from editor output.
// The first non-comment, non-blank line is the title. Everything after the
// next blank line (skipping comments) is the description.
func parseEditorMessage(raw string) (title, description string, err error) {
	var titleLine string
	var descLines []string
	pastTitle := false
	pastBlank := false

	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}

		if !pastTitle {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				titleLine = trimmed
				pastTitle = true
			}
			continue
		}

		if !pastBlank {
			if strings.TrimSpace(line) == "" {
				pastBlank = true
			}
			continue
		}

		descLines = append(descLines, line)
	}

	if titleLine == "" {
		return "", "", &CLIError{Code: "validation", Message: "aborted: empty title", ExitCode: 1}
	}

	return titleLine, strings.TrimSpace(strings.Join(descLines, "\n")), nil
}
