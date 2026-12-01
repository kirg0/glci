package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for rel, src := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", rel, err)
		}
		writeFile(t, path, src)
	}
}

func TestVariableFlagsAreHonoured(t *testing.T) {
	t.Parallel()

	flagSets := []struct {
		name string
		args []string
	}{
		{"--var", []string{"--var", "A=1"}},
		{"--var-file", []string{"--var-file", "vars.env"}},
		{"--no-git", []string{"--no-git"}},
		{"--strict-vars", []string{"--strict-vars"}},
		{"--host-env", []string{"--host-env"}},
		{"all five", []string{"--var", "A=1", "--var-file", "vars.env", "--no-git", "--strict-vars", "--host-env"}},
	}
	commands := []struct {
		name string
		args []string
	}{
		{"lint", []string{"lint"}},
		{"dump", []string{"dump", "--form", "merged"}},
	}

	for _, c := range commands {
		for _, fs := range flagSets {
			t.Run(c.name+" "+fs.name, func(t *testing.T) {
				t.Parallel()

				dir := testfs.TempDir(t)
				writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig, "vars.env": "A=from-file\n"})

				args := append(append(append([]string{}, c.args...), "-C", dir), fs.args...)
				got := runCLI(t, args)

				if strings.Contains(got.stderr, "is not implemented") {
					t.Errorf("stderr = %q, want no refusal: the flag is honoured", got.stderr)
				}
				if got.code != 0 {
					t.Errorf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
				}
			})
		}
	}
}

const includeByVar = "include:\n  - local: /ci/$TARGET.yml\n"

func TestLintVariableFlagsReachTheInclude(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		args      []string
		code      int
		stderrHas string
	}{
		{name: "no variable: the unknown name is empty and the file is missing", code: 2, stderrHas: "inc.local"},
		{name: "--var names the file", args: []string{"--var", "TARGET=x"}, code: 0},
		{name: "the last --var wins", args: []string{"--var", "TARGET=nosuch", "--var", "TARGET=x"}, code: 0},
		{name: "--var-file in dotenv form", args: []string{"--var-file", "x.env"}, code: 0},
		{name: "--var-file in YAML form", args: []string{"--var-file", "x.yml"}, code: 0},
		{name: "the last --var-file wins", args: []string{"--var-file", "nosuch.env", "--var-file", "x.env"}, code: 0},
		{name: "an earlier --var-file loses", args: []string{"--var-file", "x.env", "--var-file", "nosuch.env"},
			code: 2, stderrHas: "inc.local"},
		{name: "--var beats --var-file", args: []string{"--var-file", "x.env", "--var", "TARGET=nosuch"},
			code: 2, stderrHas: "inc.local"},
		{name: "--strict-vars makes the unknown name an error", args: []string{"--strict-vars"},
			code: 2, stderrHas: "var.undefined"},
		{name: "--strict-vars is satisfied by --var", args: []string{"--strict-vars", "--var", "TARGET=x"}, code: 0},
		{name: "a --var-file that is not there", args: []string{"--var", "TARGET=x", "--var-file", "missing.env"},
			code: 3, stderrHas: "cfg.file"},
		{name: "a --var-file outside the project root", args: []string{"--var", "TARGET=x", "--var-file", "../outside.env"},
			code: 2, stderrHas: "cfg.file"},
		{name: "a --var-file with a bad name", args: []string{"--var", "TARGET=x", "--var-file", "badname.env"},
			code: 2, stderrHas: "cfg.varname"},
		{name: "a YAML --var-file with a null key", args: []string{"--var", "TARGET=x", "--var-file", "nullkey.yml"},
			code: 2, stderrHas: `cfg.varname: invalid variable name "~"`},
		{name: "a malformed --var is a usage error", args: []string{"--var", "1TARGET=x"},
			code: 3, stderrHas: `invalid value "1TARGET=x" for --var`},
		{name: "a --var without equals is a usage error", args: []string{"--var", "TARGET"},
			code: 3, stderrHas: `invalid value "TARGET" for --var`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, map[string]string{
				".gitlab-ci.yml": includeByVar,
				"ci/x.yml":       "from-x:\n  script: make x\n",
				"x.env":          "TARGET=x\n",
				"x.yml":          "TARGET: x\n",
				"nosuch.env":     "TARGET=nosuch\n",
				"badname.env":    "1BAD=x\n",
				"nullkey.yml":    "~: x\n",
			})

			got := runCLI(t, append([]string{"lint", "-C", dir}, tt.args...))

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
			}
			if tt.stderrHas != "" && !strings.Contains(got.stderr, tt.stderrHas) {
				t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
			}
			if tt.code == 0 && got.stderr != "" {
				t.Errorf("stderr = %q, want nothing", got.stderr)
			}
		})
	}
}

func TestDumpReadsTheVariableFlags(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml": includeByVar,
		"ci/x.yml":       "from-x:\n  script: make x\n",
	})

	got := runCLI(t, []string{"dump", "--form", "merged", "-C", dir, "--var", "TARGET=x"})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout, "from-x:") {
		t.Errorf("stdout = %q, want the job of ci/x.yml", got.stdout)
	}

	bad := runCLI(t, []string{"dump", "--form", "merged", "-C", dir, "--var", "=x"})
	if bad.code != 3 {
		t.Errorf("dump --var =x: exit code = %d, want 3 (stderr: %q)", bad.code, bad.stderr)
	}
}

// A single leading slash names the repository root, SPEC §24.6, so off Windows a path outside is spelled with two
func hostAbsolute(p string) string {
	if filepath.VolumeName(p) != "" {
		return p
	}

	return "/" + p
}

func flagAbsolute(p string) string {
	return filepath.ToSlash(strings.TrimPrefix(p, filepath.VolumeName(p)))
}
