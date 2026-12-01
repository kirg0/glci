package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestErrorEventPosPresentIffTheFileIsKnown(t *testing.T) {
	t.Parallel()

	const src = "stages: [build]\nbuild:\n  stage: build\n  needs: [nowhere]\n  script: [make]\n"

	tests := []struct {
		name string
		why  string
		args func(root string) []string
		code int
		id   string
		pos  string
	}{
		{
			name: "control: a diagnostic on a line of the file",
			why:  "SPEC §16.1, ADR-0222: a known position is printed with its line and column",
			args: func(root string) []string {
				return []string{"lint", "--no-git", "--output", "json", "-C", root}
			},
			code: 2,
			id:   "cfg.needs",
			pos:  `{"file":".gitlab-ci.yml","line":2,"col":1}`,
		},
		{
			name: "a diagnostic about the whole file",
			why:  "SPEC §16.1, ADR-0222: the file is known and the line is not, so line and col are 0 and pos stays",
			args: func(root string) []string {
				return []string{"lint", "--no-git", "--output", "json", "-f", "nope.yml", "-C", root}
			},
			code: 3,
			id:   "cfg.file",
			pos:  `{"file":"nope.yml","line":0,"col":0}`,
		},
		{
			name: "a diagnostic without a file",
			why:  "SPEC §16.1, ADR-0222: no file, no pos key",
			args: func(root string) []string {
				return []string{"lint", "--no-git", "--output", "json", "-C", filepath.Join(root, "missing")}
			},
			code: 3,
			id:   "cfg.file",
			pos:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte(src), 0o600); err != nil {
				t.Fatalf("writing the fixture: %v", err)
			}

			got := runCLI(t, tt.args(root))

			if got.code != tt.code {
				t.Errorf("why: %s\nexit code = %d, want %d (stdout %q, stderr %q)", tt.why, got.code, tt.code, got.stdout, got.stderr)
			}
			var found int
			for _, line := range strings.Split(strings.TrimSpace(got.stdout), "\n") {
				var env struct {
					Event string                     `json:"event"`
					Data  map[string]json.RawMessage `json:"data"`
				}
				if err := json.Unmarshal([]byte(line), &env); err != nil {
					t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
				}
				if env.Event != "error" {
					continue
				}
				found++
				if code := string(env.Data["code"]); code != `"`+tt.id+`"` {
					t.Errorf("why: %s\ncode = %s, want %q", tt.why, code, tt.id)
				}
				pos, has := env.Data["pos"]
				switch {
				case tt.pos == "" && has:
					t.Errorf("why: %s\npos = %s, want no pos key", tt.why, pos)
				case tt.pos != "" && !has:
					t.Errorf("why: %s\nno pos key, want %s", tt.why, tt.pos)
				case string(pos) != tt.pos && has:
					t.Errorf("why: %s\npos = %s, want %s", tt.why, pos, tt.pos)
				}
			}
			if found != 1 {
				t.Errorf("why: %s\nthe stream holds %d error events, want 1:\n%s", tt.why, found, got.stdout)
			}
		})
	}
}
