package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const savedDeployConfig = "variables:\n  DEPLOY:\n    default: \"yes\"\n"

const deployRulesCI = "j:\n  script: [make]\n  rules:\n    - if: $DEPLOY == \"yes\"\n"

func variablesArgs(command, dir string, extra ...string) []string {
	args := append([]string{command, "-C", dir}, listProfile...)

	return append(args, extra...)
}

func variablesListedJobs(stdout string) []string {
	var out []string
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && !strings.HasPrefix(line, "glci:") {
			out = append(out, fields[1])
		}
	}

	return out
}

func TestSavedVariableDefaultReachesRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		files map[string]string
		extra []string
		want  []string
	}{
		{
			name:  "default from config.yml satisfies rules:if",
			why:   "tail 297: variables.<name>.default is a saved level of the rules store",
			files: map[string]string{".gitlab-ci.yml": deployRulesCI, ".glci/config.yml": savedDeployConfig},
			want:  []string{"j"},
		},
		{
			name:  "control without the default",
			why:   "the same job with no config.yml is not included",
			files: map[string]string{".gitlab-ci.yml": deployRulesCI},
			want:  nil,
		},
		{
			name:  "--var over the default",
			why:   "SPEC §11.1: --var is above the saved level",
			files: map[string]string{".gitlab-ci.yml": deployRulesCI, ".glci/config.yml": savedDeployConfig},
			extra: []string{"--var", "DEPLOY=no"},
			want:  nil,
		},
		{
			name: "default expands include:local",
			why:  "include:local expands over the same collection, so DIR from config.yml resolves",
			files: map[string]string{
				".gitlab-ci.yml":   "include:\n  - local: $DIR/x.yml\n",
				"inc/x.yml":        "from_inc:\n  script: [make]\n",
				".glci/config.yml": "variables:\n  DIR:\n    default: inc\n",
			},
			want: []string{"from_inc"},
		},
		{
			name: "control: include:local without the default",
			why:  "without DIR the path does not resolve to inc/x.yml and the job is not there",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: $DIR/x.yml\n",
				"inc/x.yml":      "from_inc:\n  script: [make]\n",
			},
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, tc.files)
			got := runCLI(t, variablesArgs("list", dir, tc.extra...))
			if diff := cmp.Diff(tc.want, variablesListedJobs(got.stdout)); diff != "" {
				t.Errorf("why: %s\nlisted jobs (-want +got):\n%s\nstdout: %s\nstderr: %s", tc.why, diff, got.stdout, got.stderr)
			}
			again := runCLI(t, variablesArgs("list", dir, tc.extra...))
			if diff := cmp.Diff(got, again, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("two runs differ (-first +second):\n%s", diff)
			}
		})
	}
}

func TestSavedVariableDefaultReachesShow(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": deployRulesCI, ".glci/config.yml": savedDeployConfig})
	got := runCLI(t, variablesArgs("show", dir, "j"))
	if got.code != 0 || !strings.Contains(got.stdout, "status: ") || strings.Contains(got.stdout, "job not created") {
		t.Errorf("show j: code %d, stdout:\n%s\nstderr: %s\nwant the job created by the default of DEPLOY", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stdout, `DEPLOY="yes"`) {
		t.Errorf("show j does not print DEPLOY=\"yes\" among the variables the rule read:\n%s", got.stdout)
	}

	control := treeDir(t, map[string]string{".gitlab-ci.yml": deployRulesCI})
	off := runCLI(t, variablesArgs("show", control, "j"))
	if !strings.Contains(off.stdout, "job not created") {
		t.Errorf("control without config.yml: the job is created:\n%s", off.stdout)
	}
}

const cycleVarsCI = "j:\n  script: [make]\n  variables:\n    A: $B\n    B: $A\n"

func TestVarExpandFailsAnIncludedJobWithACycle(t *testing.T) {
	t.Parallel()

	const want = "var.expand: j: circular variable reference detected: [\"A\", \"B\"]"

	tests := []struct {
		name    string
		command string
		extra   []string
	}{
		{"list", "list", nil},
		{"run", "run", []string{"--skip-checks", "env.disk,reg.auth,reg.ratelimit"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": cycleVarsCI})
			got := runCLI(t, variablesArgs(tc.command, dir, tc.extra...))
			if got.code != 2 {
				t.Errorf("exit code = %d, want 2\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, want) {
				t.Errorf("stderr lacks %q:\n%s", want, got.stderr)
			}
			if n := strings.Count(got.stderr, "var.expand"); n != 1 {
				t.Errorf("stderr names var.expand %d times, want once:\n%s", n, got.stderr)
			}
		})
	}

	t.Run("a job that rules cut off", func(t *testing.T) {
		t.Parallel()

		const cut = cycleVarsCI + "  rules:\n    - when: never\n"
		dir := treeDir(t, map[string]string{".gitlab-ci.yml": cut + "other:\n  script: [make]\n"})
		got := runCLI(t, variablesArgs("list", dir))
		if got.code != 0 || strings.Contains(got.stderr, "var.expand") {
			t.Errorf("exit code = %d, stderr %q, want 0 and no var.expand: the cycle is in a job that is not included", got.code, got.stderr)
		}
		if diff := cmp.Diff([]string{"other"}, variablesListedJobs(got.stdout)); diff != "" {
			t.Errorf("listed jobs (-want +got):\n%s", diff)
		}
	})

	closed := []struct {
		name string
		ci   string
	}{
		{"root and job variables", "variables:\n  A: $B\nj:\n  script: [make]\n  variables:\n    B: $A\n"},
		{"a rule variable that would break the cycle", "variables:\n  A: $B\nj:\n  script: [make]\n  variables:\n    B: $A\n  rules:\n    - variables:\n        B: x\n"},
	}
	for _, tc := range closed {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.ci})
			got := runCLI(t, variablesArgs("list", dir))
			if got.code != 2 {
				t.Errorf("exit code = %d, want 2\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, "var.expand: j: circular variable reference detected: [\"B\", \"A\"]") {
				t.Errorf("stderr lacks the circular reference of B, A:\n%s", got.stderr)
			}
			if n := strings.Count(got.stderr, "var.expand"); n != 1 {
				t.Errorf("stderr names var.expand %d times, want once:\n%s", n, got.stderr)
			}
		})
	}

	t.Run("rules variables", func(t *testing.T) {
		t.Parallel()

		const ci = "j:\n  script: [make]\n  variables:\n    A: $B\n  rules:\n    - when: always\n      variables:\n        B: $A\n"
		got := runCLI(t, variablesArgs("list", treeDir(t, map[string]string{".gitlab-ci.yml": ci})))
		if got.code != 0 || strings.Contains(got.stderr, "var.expand") {
			t.Errorf("exit code = %d, stderr %q, want 0 and no var.expand: GitLab looks for a cycle without rules:variables", got.code, got.stderr)
		}
		if diff := cmp.Diff([]string{"j"}, variablesListedJobs(got.stdout)); diff != "" {
			t.Errorf("listed jobs (-want +got):\n%s", diff)
		}
	})

	t.Run("check", func(t *testing.T) {
		t.Parallel()

		dir := treeDir(t, map[string]string{".gitlab-ci.yml": cycleVarsCI})
		got := runCLI(t, checkArgs(dir))
		if got.code != 2 {
			t.Errorf("exit code = %d, want 2\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
		}
		if !slices.ContainsFunc(strings.Split(got.stdout, "\n"), func(l string) bool { return strings.Contains(l, "var.expand") }) {
			t.Errorf("stdout shows no row of var.expand:\n%s", got.stdout)
		}
	})
}
