package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
)

const acceptanceComponentDir = "../../testdata/component/acceptance"

var acceptanceCheckArgs = []string{
	"-f", "templates/*.yml", "--fixtures", "fixtures/*.yml",
	"--check-baseline", "ci-baseline.json", "--non-interactive", "--fail-on", "warn", "--output", "plain",
	"--skip-checks", "env.disk",
}

func acceptanceComponent(t *testing.T) string {
	t.Helper()

	dir := testfs.TempDir(t)
	if err := os.CopyFS(dir, os.DirFS(filepath.FromSlash(acceptanceComponentDir))); err != nil {
		t.Fatalf("copying the acceptance component: %v", err)
	}

	return dir
}

func editFile(t *testing.T, path, old, replacement string) {
	t.Helper()

	text := readFileText(t, path)
	if strings.Count(text, old) != 1 {
		t.Fatalf("%s holds %q %d times, want once", path, old, strings.Count(text, old))
	}
	if err := os.WriteFile(path, []byte(strings.Replace(text, old, replacement, 1)), 0o600); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

func TestAcceptanceComponentCheck(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		edit  func(t *testing.T, dir string)
		code  int
		want  string
		times int
	}{
		{
			name: "as committed",
			why:  "the component, its fixtures and its baseline agree: every section passes at --fail-on warn",
			edit: func(*testing.T, string) {},
			code: 0,
			want: "glci: success",
		},
		{
			name: "a job without script",
			why:  "cfg.script blocks in the template section and at every fixture, each time at the template line",
			edit: func(t *testing.T, dir string) {
				editFile(t, filepath.Join(dir, "templates", "go-build.yml"), "  stage: build\n  script:\n    - go build ./...\n", "  stage: build\n")
			},
			code:  2,
			want:  "templates/go-build.yml:18:1: cfg.script",
			times: 3,
		},
		{
			name: "a lost needs edge",
			why:  "a valid edit that changes the composition at the consumer differs from ci-baseline.json, SPEC §4.5",
			edit: func(t *testing.T, dir string) {
				editFile(t, filepath.Join(dir, "templates", "go-build.yml"), "needs: [build]", "needs: []")
			},
			code: 6,
			want: `- needs "build" of "test"`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := acceptanceComponent(t)
			tc.edit(t, dir)
			got := runCLI(t, append([]string{"check", "-C", dir, "--no-git", "--as-template"}, acceptanceCheckArgs...))
			times := strings.Count(got.stdout+got.stderr, tc.want)
			if got.code != tc.code || times == 0 || tc.times > 0 && times != tc.times {
				t.Errorf("why: %s\ncheck exits %d, want %d with %q (%d times)\nstdout: %s\nstderr: %s", tc.why, got.code, tc.code, tc.want, times, got.stdout, got.stderr)
			}
		})
	}
}

func TestAcceptanceComponentBaselineIsWrittenNotHandmade(t *testing.T) {
	t.Parallel()

	dir := acceptanceComponent(t)
	got := runCLI(t, []string{
		"baseline", "write", "-C", dir, "--no-git", "--as-template",
		"-f", "templates/*.yml", "--fixtures", "fixtures/*.yml", "--to", "rewritten.json",
	})
	if got.code != 0 {
		t.Fatalf("baseline write exits %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
	}
	stamp := func(text string) string {
		lines := strings.Split(text, "\n")
		for i, l := range lines {
			if strings.Contains(l, `"generated_by":`) {
				lines[i] = `  "generated_by": "glci <version>",`
			}
		}

		return strings.Join(lines, "\n")
	}
	rewritten := stamp(readFileText(t, filepath.Join(dir, "rewritten.json")))
	committed := stamp(readFileText(t, filepath.Join(dir, "ci-baseline.json")))
	if diff := cmp.Diff(committed, rewritten); diff != "" {
		t.Errorf("ci-baseline.json is not what baseline write produces; regenerate it with the same -f and --fixtures (-committed +rewritten):\n%s", diff)
	}
}

const documentedComponent = "spec:\n  inputs:\n    stage:\n      description: the stage\n      default: test\n---\nbuild:\n  stage: $[[ inputs.stage ]]\n  script: [make]\n"

func writeComponentTree(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := testfs.TempDir(t)
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}

	return dir
}

func componentResultOf(t *testing.T, stdout, id string) (status, severity string) {
	t.Helper()

	for line := range strings.SplitSeq(stdout, "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				ID       string `json:"id"`
				Status   string `json:"status"`
				Severity string `json:"severity"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil || ev.Event != "check_result" || ev.Data.ID != id {
			continue
		}

		return ev.Data.Status, ev.Data.Severity
	}
	t.Fatalf("the stream holds no check_result of %s:\n%s", id, stdout)

	return "", ""
}

func TestComponentLayoutWarnsAndTheThresholdDecidesTheCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		failOn string
		code   int
	}{
		{"block", 0},
		{"warn", 4},
	}
	for _, tc := range tests {
		t.Run("fail-on "+tc.failOn, func(t *testing.T) {
			t.Parallel()

			dir := writeComponentTree(t, map[string]string{
				"README.md":                "# component\n",
				"templates/build.yml":      documentedComponent,
				"templates/lib/helper.yml": ".helper:\n  script: [make]\n",
			})
			got := runCLI(t, []string{
				"check", "-C", dir, "--no-git", "--as-template", "-f", "templates/build.yml",
				"--non-interactive", "--output", "json", "--fail-on", tc.failOn, "--skip-checks", "env.disk",
			})

			if status, severity := componentResultOf(t, got.stdout, "comp.layout"); status != "warn" || severity != "block" {
				t.Errorf("comp.layout = %s/%s, want warn/block: a directory with YAML and no template.yml only warns", status, severity)
			}
			if got.code != tc.code {
				t.Errorf("check --fail-on %s exits %d, want %d\nstdout: %s\nstderr: %s", tc.failOn, got.code, tc.code, got.stdout, got.stderr)
			}
		})
	}
}

func TestComponentNameWithADotFollowsTheTargetVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		version string
		status  string
		code    int
	}{
		{"18.11", "fail", 4},
		{"19.2", "pass", 0},
	}
	for _, tc := range tests {
		t.Run("--gitlab-version "+tc.version, func(t *testing.T) {
			t.Parallel()

			dir := writeComponentTree(t, map[string]string{
				"README.md":         "# component\n",
				"templates/a.b.yml": documentedComponent,
			})
			got := runCLI(t, []string{
				"check", "-C", dir, "--no-git", "--as-template", "-f", "templates/a.b.yml", "--gitlab-version", tc.version,
				"--non-interactive", "--output", "json", "--skip-checks", "env.disk",
			})

			if status, _ := componentResultOf(t, got.stdout, "comp.layout"); status != tc.status {
				t.Errorf("comp.layout = %s, want %s", status, tc.status)
			}
			if got.code != tc.code {
				t.Errorf("check exits %d, want %d\nstdout: %s\nstderr: %s", got.code, tc.code, got.stdout, got.stderr)
			}
		})
	}
}
