package cli_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

func baseRefRepo(t *testing.T, files map[string]string) string {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}
	root := testfs.TempDir(t)
	src := filepath.Join(root, "src")
	writeTree(t, src, files)
	gitInit(t, src)
	gitRun(t, src, "add", "--all")
	gitRun(t, src, "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "c1")
	dst := filepath.Join(root, "clone")
	gitRun(t, root, "clone", "--quiet", src, dst)

	return dst
}

func TestBaseRefThatNamesNoCommitStopsTheResolvingCommands(t *testing.T) {
	t.Parallel()

	const flagText = `invalid value "nope" for --base-ref: it names no commit in this clone`
	const fixtureConfig = "template:\n  fixtures:\n    - path: fixtures/mr.yml\n"
	const profileConfig = "profiles:\n  ci:\n    base_ref: nope\n"
	tests := []struct {
		name   string
		why    string
		config string
		args   []string
		code   int
		want   []string
		absent []string
	}{
		{name: "list, flag", why: "a flag that names no commit is a usage error before phase 1", args: []string{"list", "--base-ref", "nope"},
			code: 3, want: []string{`invalid value "nope" for --base-ref: it names no commit in this clone`}},
		{name: "lint, flag", why: "lint resolves, so it checks the flag too", args: []string{"lint", "--base-ref", "nope"},
			code: 3, want: []string{`invalid value "nope" for --base-ref: it names no commit in this clone`}},
		{name: "run, flag", why: "run stops before it starts anything", args: []string{"run", "--base-ref", "nope"},
			code: 3, want: []string{`invalid value "nope" for --base-ref: it names no commit in this clone`}},
		{name: "list, profile", why: "the base_ref of a profile is judged the same way", config: profileConfig,
			args: []string{"list", "--profile", "ci"}, code: 3,
			want: []string{`base_ref "nope" of profile "ci" names no commit in this clone`}},
		{name: "check, fixture", why: "the base_ref of a fixture names the fixture file", config: fixtureConfig,
			args: []string{"check"}, code: 3,
			want: []string{`base_ref "nope" of fixture fixtures/mr.yml names no commit in this clone`}},
		{name: "dump merged, flag", why: "dump resolves too", args: []string{"dump", "--form", "merged", "--base-ref", "nope"},
			code: 3, want: []string{flagText}},
		{name: "tree, flag", why: "tree resolves", args: []string{"tree", "--base-ref", "nope"}, code: 3, want: []string{flagText}},
		{name: "vars, flag", why: "vars resolves", args: []string{"vars", "--base-ref", "nope"}, code: 3, want: []string{flagText}},
		{name: "show, flag", why: "show resolves", args: []string{"show", "build", "--base-ref", "nope"}, code: 3, want: []string{flagText}},
		{name: "graph, flag", why: "graph resolves", args: []string{"graph", "--format", "dot", "--base-ref", "nope"}, code: 3, want: []string{flagText}},
		{name: "no git asked", why: "under --no-git there is no clone to judge by", args: []string{"list", "--no-git", "--base-ref", "nope"}, code: 0,
			absent: []string{"names no commit"}},
		{name: "control: a branch of the clone", why: "the same command with a real branch passes", args: []string{"list", "--base-ref", "main"}, code: 0,
			absent: []string{"names no commit"}},
		{name: "control: changes of the profile make the base unused", why: "a profile that lists the changed paths is never compared",
			config: "profiles:\n  ci:\n    base_ref: nope\n    changes: []\n", args: []string{"list", "--profile", "ci"}, code: 0,
			absent: []string{"names no commit"}},
		{name: "control: --changed makes the flag unused", why: "listed paths leave nothing to compare", args: []string{"list", "--base-ref", "nope", "--changed", "a.txt"}, code: 0,
			absent: []string{"names no commit"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": okConfig, "fixtures/mr.yml": okConfig}
			config := tc.config
			if strings.Contains(config, "fixtures:") {
				config += "      base_ref: nope\n"
			}
			if config != "" {
				files[".glci/config.yml"] = config
			}
			dir := baseRefRepo(t, files)

			got := runCLI(t, append([]string{tc.args[0], "-C", dir}, tc.args[1:]...))
			if got.code != tc.code {
				t.Errorf("exit code = %d, want %d\nstdout: %q\nstderr: %q\nwhy: %s", got.code, tc.code, got.stdout, got.stderr, tc.why)
			}
			for _, w := range tc.want {
				if !strings.Contains(got.stderr, w) {
					t.Errorf("stderr = %q, want it to contain %q\nwhy: %s", got.stderr, w, tc.why)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(got.stderr+got.stdout, a) {
					t.Errorf("output holds %q, want none\nstdout: %q\nstderr: %q\nwhy: %s", a, got.stdout, got.stderr, tc.why)
				}
			}
		})
	}
}

func TestBaseRefOfAFixtureOutranksTheFlag(t *testing.T) {
	t.Parallel()

	const config = "template:\n  fixtures:\n    - path: fixtures/mr.yml\n      base_ref: main\n"
	dir := baseRefRepo(t, map[string]string{".gitlab-ci.yml": okConfig, "fixtures/mr.yml": okConfig, ".glci/config.yml": config})

	got := runCLI(t, []string{"check", "-C", dir, "--base-ref", "nope"})
	if strings.Contains(got.stderr+got.stdout, "names no commit") {
		t.Errorf("the displaced flag was judged\nstdout: %q\nstderr: %q", got.stdout, got.stderr)
	}
	if got.code != 0 {
		t.Errorf("exit code = %d, want 0\nstdout: %q\nstderr: %q", got.code, got.stdout, got.stderr)
	}
}

func TestCheckReportsEveryBadBaseRefAtOnce(t *testing.T) {
	t.Parallel()

	const config = "template:\n  fixtures:\n    - path: fixtures/a.yml\n      base_ref: nope-a\n    - path: fixtures/b.yml\n      base_ref: nope-b\n"
	dir := baseRefRepo(t, map[string]string{
		".gitlab-ci.yml": okConfig, "fixtures/a.yml": okConfig, "fixtures/b.yml": okConfig, ".glci/config.yml": config,
	})

	got := runCLI(t, []string{"check", "-C", dir})
	if got.code != 3 {
		t.Errorf("exit code = %d, want 3\nstderr: %q", got.code, got.stderr)
	}
	for _, w := range []string{
		`base_ref "nope-a" of fixture fixtures/a.yml names no commit in this clone`,
		`base_ref "nope-b" of fixture fixtures/b.yml names no commit in this clone`,
	} {
		if !strings.Contains(got.stderr, w) {
			t.Errorf("stderr = %q, want it to contain %q", got.stderr, w)
		}
	}
}

func TestMatrixReportsEveryBadProfileBaseRefOnce(t *testing.T) {
	t.Parallel()

	const config = "profiles:\n  a:\n    base_ref: nope\n  b:\n    base_ref: nope-b\n  c:\n    base_ref: nope-c\n    changes: []\n"
	dir := baseRefRepo(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": config})

	got := runCLI(t, []string{"matrix", "-C", dir})
	if got.code != 3 {
		t.Errorf("exit code = %d, want 3\nstdout: %q\nstderr: %q", got.code, got.stdout, got.stderr)
	}
	for _, w := range []string{
		`base_ref "nope" of profile "a" names no commit in this clone`,
		`base_ref "nope-b" of profile "b" names no commit in this clone`,
	} {
		if n := strings.Count(got.stderr, w); n != 1 {
			t.Errorf("stderr holds %q %d times, want 1\nstderr: %q", w, n, got.stderr)
		}
	}
	if strings.Contains(got.stderr, `profile "c"`) {
		t.Errorf("profile c lists changes, so its base_ref is never used, yet stderr names it: %q", got.stderr)
	}
}
