package cli_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/testfs"
)

const bombTimeout = time.Minute

const roomyBombConfig = "version: 1\ngitlab:\n  limits:\n    max_yaml_size_bytes: 1099511627776\n"

func bombLaughs(levels, fan int) string {
	var b strings.Builder
	b.WriteString("a0: &a0 [" + strings.TrimSuffix(strings.Repeat("x, ", fan), ", ") + "]\n")
	for i := 1; i < levels; i++ {
		prev := fmt.Sprintf("*a%d", i-1)
		fmt.Fprintf(&b, "a%d: &a%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(prev+", ", fan), ", "))
	}

	return b.String()
}

func bombReferences(levels, fan int) string {
	var b strings.Builder
	b.WriteString(".t0:\n  script: [x]\n")
	for i := 1; i < levels; i++ {
		refs := strings.TrimSuffix(strings.Repeat(fmt.Sprintf("!reference [.t%d, script], ", i-1), fan), ", ")
		fmt.Fprintf(&b, ".t%d:\n  script: [%s]\n", i, refs)
	}
	refs := strings.TrimSuffix(strings.Repeat(fmt.Sprintf("!reference [.t%d, script], ", levels-1), fan), ", ")
	fmt.Fprintf(&b, "job:\n  script: [%s]\n", refs)

	return b.String()
}

func bombLint(t *testing.T, dir string) (int, string) {
	t.Helper()

	type result struct {
		code     int
		out      string
		panicked any
	}
	done := make(chan result, 1)
	go func() {
		var res result
		defer func() {
			res.panicked = recover()
			done <- res
		}()
		var out, errOut strings.Builder
		root := cli.NewRootCommand()
		root.SetArgs([]string{
			"lint", "-C", dir, "--no-git", "--offline", "--output", "plain", "--non-interactive",
			"--gitlab-version", "18.11",
		})
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetContext(context.Background())
		res.code = cli.Report(&errOut, root.Execute())
		res.out = out.String() + errOut.String()
	}()

	select {
	case res := <-done:
		if res.panicked != nil {
			t.Fatalf("lint panicked: %v", res.panicked)
		}

		return res.code, res.out
	case <-time.After(bombTimeout):
		t.Fatalf("lint did not finish in %s", bombTimeout)

		return 0, ""
	}
}

func TestLintRefusesBombsWithoutExhaustingTheMachine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files map[string]string
		id    string
		text  string
		not   string
	}{
		{
			name:  "laughs of 9 levels with 10 aliases in the root file at the default limits",
			files: map[string]string{".gitlab-ci.yml": bombLaughs(9, 10)},
			id:    "cfg.yaml",
			text:  "The parsed YAML is too big",
			not:   "budget exhausted",
		},
		{
			name: "laughs of 9 levels with 10 aliases in the root file under a raised size limit",
			files: map[string]string{
				".gitlab-ci.yml":   bombLaughs(9, 10),
				".glci/config.yml": roomyBombConfig,
			},
			id:   "cfg.yaml",
			text: "anchor expansion node budget exhausted",
		},
		{
			name: "the same laughs in an included local file at the default limits",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: bomb.yml\njob:\n  script: [x]\n",
				"bomb.yml":       bombLaughs(9, 10),
			},
			id:   "cfg.yaml",
			text: "The parsed YAML is too big",
			not:  "budget exhausted",
		},
		{
			name: "the same laughs in an included local file under a raised size limit",
			files: map[string]string{
				".gitlab-ci.yml":   "include:\n  - local: bomb.yml\njob:\n  script: [x]\n",
				"bomb.yml":         bombLaughs(9, 10),
				".glci/config.yml": roomyBombConfig,
			},
			id:   "cfg.yaml",
			text: "anchor expansion node budget exhausted",
		},
		{
			name:  "100000 opening flow brackets",
			files: map[string]string{".gitlab-ci.yml": strings.Repeat("[", 100_000) + "\n"},
			id:    "cfg.yaml",
			text:  "the YAML nests deeper than 1000 levels",
		},
		{
			name:  "100000 compact sequence entries",
			files: map[string]string{".gitlab-ci.yml": strings.Repeat("- ", 100_000) + "x\n"},
			id:    "cfg.yaml",
			text:  "the YAML nests deeper than 1000 levels",
		},
		{
			name:  "a fan of !reference of 9 levels with 10 references",
			files: map[string]string{".gitlab-ci.yml": bombReferences(9, 10)},
			id:    "cfg.reference",
			text:  "!reference expansion node budget exhausted",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := testfs.TempDir(t)
			for name, body := range tt.files {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o777); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			started := time.Now()
			code, out := bombLint(t, dir)
			t.Logf("lint took %s", time.Since(started))

			if code != 2 {
				t.Errorf("lint code = %d, want 2; output:\n%.2000s", code, out)
			}
			if !strings.Contains(out, tt.id) {
				t.Errorf("lint output has no %s:\n%.2000s", tt.id, out)
			}
			if !strings.Contains(out, tt.text) {
				t.Errorf("lint output has no %q:\n%.2000s", tt.text, out)
			}
			if tt.not != "" && strings.Contains(out, tt.not) {
				t.Errorf("lint output has %q:\n%.2000s", tt.not, out)
			}
		})
	}
}
