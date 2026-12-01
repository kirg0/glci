package cli_test

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func resolvingCommandLines(dir string, extra ...string) map[string][]string {
	lines := map[string][]string{
		"lint":  {"lint", "-C", dir},
		"dump":  {"dump", "-C", dir},
		"list":  {"list", "-C", dir, "--source", "push", "--ref", "main"},
		"show":  {"show", "build", "-C", dir, "--source", "push", "--ref", "main"},
		"tree":  {"tree", "-C", dir, "--source", "push", "--ref", "main"},
		"graph": {"graph", "-C", dir, "--source", "push", "--ref", "main", "--format", "dot"},
	}
	for name, args := range lines {
		lines[name] = append(args, extra...)
	}

	return lines
}

func TestOwnConfigurationExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		configYml string
		none      bool
		flags     []string
		code      int
		stderrHas string
	}{
		{name: "no .glci directory", none: true, flags: []string{"--gitlab-version", pinnedVersion}, code: 0},
		{name: "a valid config.yml", configYml: "version: 1\n", flags: []string{"--gitlab-version", pinnedVersion}, code: 0},
		{name: "config.yml that does not parse", configYml: "checks: [skip\n", code: 3, stderrHas: ".glci/config.yml"},
		{name: "config.yml with an unknown key", configYml: "colour: red\n", code: 3, stderrHas: "colour"},
		{name: "config.yml with a value of the wrong type", configYml: "checks:\n  fail_on: sometimes\n", code: 3, stderrHas: "fail_on"},
		{
			name: "a gitlab.version that is not a version", configYml: "version: 1\ngitlab:\n  version: banana\n",
			code: 3, stderrHas: `.glci/config.yml:3:3: gitlab.version "banana"`,
		},
		{
			name: "--gitlab-version outranks a broken gitlab.version", configYml: "gitlab:\n  version: banana\n",
			flags: []string{"--gitlab-version", "17.4"}, code: 0,
		},
	}

	for _, tt := range tests {
		for command, args := range resolvingCommandLines("DIR") {
			t.Run(tt.name+"/"+command, func(t *testing.T) {
				t.Parallel()

				dir := testfs.TempDir(t)
				files := map[string]string{".gitlab-ci.yml": okConfig}
				if !tt.none {
					files[".glci/config.yml"] = tt.configYml
				}
				writeTree(t, dir, files)

				line := append(withDir(args, dir), tt.flags...)
				got := runCLIAsGiven(t, line)

				if got.code != tt.code {
					t.Errorf("exit code = %d, want %d\nstdout: %q\nstderr: %q", got.code, tt.code, got.stdout, got.stderr)
				}
				if tt.stderrHas != "" && !strings.Contains(filepath.ToSlash(got.stderr), tt.stderrHas) {
					t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
				}
				if tt.code == 3 && strings.Contains(got.stderr, "cfg.version") {
					t.Errorf("stderr = %q, want no cfg.version: the run stopped before phase 1", got.stderr)
				}
			})
		}
	}
}

func TestGitLabVersionFlag(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		value     string
		code      int
		stderrHas string
	}{
		{name: "not a version", value: "seventeen", code: 3, stderrHas: `--gitlab-version "seventeen"`},
		{name: "four components", value: "17.1.2.3", code: 3, stderrHas: `--gitlab-version "17.1.2.3"`},
		{name: "an edition suffix", value: "18.0.1-ee", code: 0},
		{name: "major and minor", value: "19.0", code: 0},
	}

	for _, tt := range tests {
		for command, args := range resolvingCommandLines("DIR") {
			t.Run(tt.name+"/"+command, func(t *testing.T) {
				t.Parallel()

				dir := testfs.TempDir(t)
				writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig})

				got := runCLIAsGiven(t, append(withDir(args, dir), "--gitlab-version", tt.value))

				if got.code != tt.code {
					t.Errorf("exit code = %d, want %d\nstdout: %q\nstderr: %q", got.code, tt.code, got.stdout, got.stderr)
				}
				if tt.stderrHas != "" && !strings.Contains(got.stderr, tt.stderrHas) {
					t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
				}
				if strings.Contains(got.stderr, "cfg.version") {
					t.Errorf("stderr = %q, want no cfg.version: the version was stated", got.stderr)
				}
				if strings.Contains(got.stderr, "not implemented") {
					t.Errorf("stderr = %q: the flag is implemented in this release", got.stderr)
				}
			})
		}
	}
}

func TestGitLabVersionFlagErrorEventHasNoCode(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, okConfig)

	got := runCLIAsGiven(t, []string{"lint", "-f", path, "--output", "json", "--gitlab-version", "seventeen"})

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	var kinds []string
	var errData map[string]any
	for i, line := range lines {
		var ev struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d does not parse as JSON: %v\n%s", i+1, err, line)
		}
		kinds = append(kinds, ev.Event)
		if ev.Event == "error" {
			errData = ev.Data
		}
		if ev.Event == "pipeline_finished" {
			if code, _ := ev.Data["exit_code"].(float64); code != 3 {
				t.Errorf("pipeline_finished exit_code = %v, want 3", ev.Data["exit_code"])
			}
		}
	}
	if want := []string{"run_started", "error", "pipeline_finished"}; strings.Join(kinds, " ") != strings.Join(want, " ") {
		t.Fatalf("events = %v, want %v\n%s", kinds, want, got.stdout)
	}
	code, present := errData["code"]
	if !present || code != "" {
		t.Errorf("error event code = %v (present %v), want an empty string", code, present)
	}
	if _, hasPos := errData["pos"]; hasPos {
		t.Errorf("error event pos = %v, want none", errData["pos"])
	}
	if msg, _ := errData["message"].(string); !strings.Contains(msg, `--gitlab-version "seventeen"`) {
		t.Errorf("error event message = %q, want it to name the flag and its value", msg)
	}
}

func TestTrackedLocalYmlStopsEveryCommand(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}

	const localYml = "default_branch: main\npassword_command: \"printf secret\"\n"

	for _, noGit := range []bool{false, true} {
		var extra []string
		name := "git_asked"
		if noGit {
			extra = []string{"--no-git"}
			name = "no_git"
		}
		for command, args := range resolvingCommandLines("DIR", extra...) {
			t.Run(name+"/"+command, func(t *testing.T) {
				t.Parallel()

				dir := testfs.TempDir(t)
				writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig, ".glci/local.yml": localYml})
				gitInit(t, dir)
				gitRun(t, dir, "add", "-f", "--", ".gitlab-ci.yml", ".glci/local.yml")

				got := runCLI(t, withDir(args, dir))

				if noGit {
					if got.code != 0 {
						t.Errorf("exit code = %d, want 0: under --no-git the file is read, degraded\nstdout: %q\nstderr: %q", got.code, got.stdout, got.stderr)
					}
					at := strconv.Itoa(fixtureLine(t, localYml, "password_command:")) + ":1"
					if want := "glci: .glci/local.yml:" + at + ": password_command is ignored: whether git tracks the file is unknown\n"; !strings.Contains(got.stderr, want) {
						t.Errorf("stderr = %q, want the line %q", got.stderr, want)
					}

					return
				}
				if got.code != 3 {
					t.Errorf("exit code = %d, want 3\nstdout: %q\nstderr: %q", got.code, got.stdout, got.stderr)
				}
				wantRefusalNamesThePathOnce(t, got.stderr)
			})
		}
	}
}

func withDir(args []string, dir string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "DIR" {
			a = dir
		}
		out[i] = a
	}

	return out
}

func gitInit(t *testing.T, dir string) {
	t.Helper()

	gitRun(t, dir, "init", "--initial-branch=main")
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(cmd.Environ(),
		"GIT_CONFIG_GLOBAL="+nothing,
		"GIT_CONFIG_SYSTEM="+nothing,
		"GIT_AUTHOR_NAME=glci test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=glci test", "GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
