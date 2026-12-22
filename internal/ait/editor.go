package ait

import (
	"os"
	"os/exec"
	"strings"
)

const editorCreateHelp = `# Enter issue details. First line is the title, everything after
# a blank line is the description. These help lines are removed on save;
# every other line is kept, including lines starting with #.
# Save and close the editor to create the issue; leave it empty to abort.
`

const editorUpdateHelp = `# Edit issue details. First line is the title, everything after
# a blank line is the description. These help lines are removed on save;
# every other line is kept, including lines starting with #.
# Save and close the editor to apply the changes; leave it empty to abort.
`

// EditIssueMessage opens $EDITOR (falling back to vi) with a template and
// parses the result into a title and description.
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
	help := editorUpdateHelp
	if initialTitle == "" && initialDescription == "" {
		help = editorCreateHelp
		body.WriteString("\n")
	} else {
		body.WriteString(initialTitle)
		body.WriteString("\n\n")
		body.WriteString(initialDescription)
		if initialDescription != "" {
			body.WriteString("\n")
		}
		body.WriteString("\n")
	}
	body.WriteString(help)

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

	return parseEditorMessage(string(data), help, initialTitle, initialDescription)
}

// parseEditorMessage reads back an edited issue: the first line that is not
// blank is the title, everything after it the description. A field the user did
// not touch is returned exactly as given, surrounding whitespace included.
func parseEditorMessage(raw, help, initialTitle, initialDescription string) (title, description string, err error) {
	raw = stripHelp(raw, help)

	title = initialTitle
	rest, untouched := strings.CutPrefix(raw, initialTitle+"\n")
	if !untouched || (initialTitle == "" && initialDescription == "") {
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

// stripHelp removes the last occurrence of each help line. The template puts
// the help last, so a description quoting the help keeps its own copy.
func stripHelp(raw, help string) string {
	pending := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(help), "\n") {
		pending[line] = true
	}

	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); pending[line] {
			delete(pending, line)
			lines = append(lines[:i], lines[i+1:]...)
		}
	}
	return strings.Join(lines, "\n")
}
