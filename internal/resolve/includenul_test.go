package resolve_test

import (
	"testing"

	"github.com/kirg0/glci/internal/errs"
)

func TestIncludeOfAFileWithNULs(t *testing.T) {
	t.Parallel()

	const src = "include:\n  - local: nul.yml\ntest:\n  script: echo\n"
	tests := []struct {
		name, body, code, says, hint string
		at                           errs.Position
	}{
		{
			name: "NULs alone", body: "\x00\x00\x00", code: "inc.local", at: errs.At(rootFile, 2, 5),
			says: `local file "nul.yml" is empty`, hint: "GitLab refuses the pipeline: Local file `nul.yml` is empty!",
		},
		{
			name: "NULs among blanks", body: " \n\x00\t\n", code: "inc.local", at: errs.At(rootFile, 2, 5),
			says: `local file "nul.yml" is empty`, hint: "GitLab refuses the pipeline: Local file `nul.yml` is empty!",
		},
		{
			name: "a NUL before the content", body: "\x00a:\n  script: echo\n", code: "cfg.yaml", at: errs.At("nul.yml", 1, 1),
			says: "YAML syntax error: control characters are not allowed",
		},
		{
			name: "a NUL inside the content", body: "a:\n  script: \x00echo\n", code: "cfg.yaml", at: errs.At("nul.yml", 2, 11),
			says: "YAML syntax error: control characters are not allowed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := run(t, repo(t, map[string]string{"nul.yml": tt.body}), src)
			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want one %s", messages(diags), codesOf(diags), tt.code)
			}
			got := diags.Errs[0]
			if got.Code != tt.code || got.Msg != tt.says || got.Pos != tt.at {
				t.Errorf("got %s %s %q, want %s %s %q", got.Code, got.Pos, got.Msg, tt.code, tt.at, tt.says)
			}
			if tt.hint != "" && got.Hint != tt.hint {
				t.Errorf("hint = %q, want %q", got.Hint, tt.hint)
			}
		})
	}
}
