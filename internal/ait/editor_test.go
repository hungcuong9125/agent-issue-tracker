package ait

import "testing"

func TestParseEditorMessage(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		title   string
		desc    string
		wantErr bool
	}{
		{
			name:  "title only",
			input: "Fix the login bug\n",
			title: "Fix the login bug",
			desc:  "",
		},
		{
			name:  "title and description",
			input: "Fix the login bug\n\nUsers were getting 500 errors on submit.\nThis was due to a nil session.",
			title: "Fix the login bug",
			desc:  "Users were getting 500 errors on submit.\nThis was due to a nil session.",
		},
		{
			name:  "lines starting with # kept",
			input: "Fix the login bug\n\nSome description\n# This is a heading\n\n" + editorCreateHelp,
			title: "Fix the login bug",
			desc:  "Some description\n# This is a heading",
		},
		{
			name:  "leading blank lines ignored",
			input: "\n\n  \nFix the login bug\n",
			title: "Fix the login bug",
			desc:  "",
		},
		{
			name:    "untouched template aborts",
			input:   "\n" + editorCreateHelp,
			wantErr: true,
		},
		{
			name:  "title starting with #",
			input: "# 42 is broken\n#\n",
			title: "# 42 is broken",
			desc:  "#",
		},
		{
			name:    "all blank aborts",
			input:   "\n  \n\n",
			wantErr: true,
		},
		{
			name:  "template content parsed correctly",
			input: "\n" + editorCreateHelp + "Add caching layer\n\nRedis-based caching for API responses",
			title: "Add caching layer",
			desc:  "Redis-based caching for API responses",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			title, desc, err := parseEditorMessage(tt.input, editorCreateHelp, "", "")
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if title != tt.title {
				t.Errorf("title = %q, want %q", title, tt.title)
			}
			if desc != tt.desc {
				t.Errorf("desc = %q, want %q", desc, tt.desc)
			}
		})
	}
}
