package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const profilesFixture = "../../testdata/profiles/unset"

var profilesFixtureFiles = []string{".gitlab-ci.yml", ".glci/config.yml"}

func profilesRepo(t *testing.T) string {
	t.Helper()

	files := map[string]string{}
	for _, rel := range profilesFixtureFiles {
		src, err := os.ReadFile(filepath.Join(filepath.FromSlash(profilesFixture), filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading the fixture: %v", err)
		}
		files[rel] = string(src)
	}
	dir := testfs.TempDir(t)
	writeTree(t, dir, files)

	return dir
}

type listedJobs struct {
	profile string
	jobs    []string
}

func listedUnder(t *testing.T, dir string, args []string) (listedJobs, cliRun) {
	t.Helper()

	got := runCLI(t, append([]string{"list", "-C", dir, "--no-git", "--output", "json"}, args...))
	var out listedJobs
	for line := range strings.Lines(got.stdout) {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Profile string `json:"profile"`
				Jobs    []struct {
					Name     string `json:"name"`
					Included bool   `json:"included"`
				} `json:"jobs"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("stdout line %q is not an event: %v", line, err)
		}
		switch ev.Event {
		case "run_started":
			out.profile = ev.Data.Profile
		case "pipeline_resolved":
			for _, j := range ev.Data.Jobs {
				if j.Included {
					out.jobs = append(out.jobs, j.Name)
				}
			}
		}
	}

	return out, got
}

func TestProfileByNameDecidesTheJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want listedJobs
		why  string
	}{
		{name: "no --profile", want: listedJobs{profile: "default", jobs: []string{"build"}},
			why: "control: FOO is a global variable and CI_COMMIT_BRANCH is not unset"},
		{name: "--profile default, not defined, is the implicit profile",
			args: []string{"--profile", "default"}, want: listedJobs{profile: "default", jobs: []string{"build"}},
			why: "ADR-0250 D1: the same run as without --profile"},
		{name: "mr-to-main unsets, sets and inherits",
			args: []string{"--profile", "mr-to-main"},
			want: listedJobs{profile: "mr-to-main",
				jobs: []string{"build", "deploy-prod", "job-foo-hidden", "workflow-saw", "from-base"}},
			why: "ADR-0250 D3: the unset FOO is null in phase 9 and phase 11, over the global and the job definition; " +
				"DEPLOY_ENV of the profile beats its parent's; FROM_BASE comes through extends (ADR-0244)"},
		{name: "--var lifts the unset",
			args: []string{"--profile", "mr-to-main", "--var", "FOO=x"},
			want: listedJobs{profile: "mr-to-main", jobs: []string{"build", "from-base"}},
			why:  "ADR-0250 D3 and SPEC §11.1: --var is level 1, above the profile"},
		{name: "--var over a profile variable",
			args: []string{"--profile", "mr-to-main", "--var", "DEPLOY_ENV=staging"},
			want: listedJobs{profile: "mr-to-main", jobs: []string{"build", "job-foo-hidden", "workflow-saw", "from-base"}},
			why:  "ADR-0250 D3 and SPEC §11.1: profile variables are level 3"},
		{name: "unset of a predefined the source defines",
			args: []string{"--profile", "main-without-branch"},
			want: listedJobs{profile: "main-without-branch", jobs: []string{"build", "branchless-main", "from-base"}},
			why:  "SPEC §7.1: unset is a manual removal over §11.4; push on main defines CI_COMMIT_BRANCH"},
		{name: "the parent without the unset",
			args: []string{"--profile", "base"},
			want: listedJobs{profile: "base", jobs: []string{"build", "from-base"}},
			why:  "control of the row above: the same ref, CI_COMMIT_BRANCH defined"},
		{name: "the profile's ref over --ref",
			args: []string{"--profile", "main-without-branch", "--ref", "release"},
			want: listedJobs{profile: "main-without-branch", jobs: []string{"build", "branchless-main", "from-base"}},
			why:  "SPEC §11.4: profile ref -> --ref; ADR-0183 D2"},
		{name: "--ref decides when the profile states no ref",
			args: []string{"--profile", "flags-only", "--ref", "release"},
			want: listedJobs{profile: "flags-only", jobs: []string{"build", "on-release-ref"}},
			why:  "ADR-0250 D2: a field left out leaves the flag"},
		{name: "the profile's ref over --ref refs/tags/",
			args: []string{"--profile", "base", "--ref", "refs/tags/v1"},
			want: listedJobs{profile: "base", jobs: []string{"build", "from-base"}},
			why:  "ADR-0250 D2: the ref of the profile is a branch, the tag of --ref goes with --ref"},
		{name: "an unstated tag keeps --ref refs/tags/",
			args: []string{"--profile", "flags-only", "--ref", "refs/tags/v1"},
			want: listedJobs{profile: "flags-only", jobs: []string{"build", "on-tag"}},
			why:  "ADR-0250 D2: tag is three-valued, nil does not override --ref refs/tags/x"},
		{name: "a profile value alone does not lift a global",
			args: []string{"--profile", "flags-only"},
			want: listedJobs{profile: "flags-only", jobs: []string{"build"}},
			why:  "control: DEPLOY_ENV is prod, FOO still defined"},
		{name: "a trigger profile without the unset",
			args: []string{"--profile", "triggered"},
			want: listedJobs{profile: "triggered", jobs: []string{"build", "on-trigger"}},
			why:  "control of the row below: testdata/presence/trigger.json defines CI_PIPELINE_TRIGGERED"},
		{name: "unset of a predefined the trigger column defines",
			args: []string{"--profile", "triggered-untriggered"},
			want: listedJobs{profile: "triggered-untriggered", jobs: []string{"build"}},
			why:  "ADR-0250 D3: unset is a manual removal over the matrix of SPEC §11.4, on a measured source"},
		{name: "--var lifts the unset of a predefined",
			args: []string{"--profile", "triggered-untriggered", "--var", "CI_PIPELINE_TRIGGERED=x"},
			want: listedJobs{profile: "triggered-untriggered", jobs: []string{"build", "on-trigger"}},
			why:  "ADR-0250 D3 and SPEC §11.1: --var is level 1, above the profile's unset of a predefined"},
		{name: "an unmeasured source without the unset",
			args: []string{"--profile", "registry"},
			want: listedJobs{profile: "registry", jobs: []string{"build"}},
			why:  "control of the row below: the push column stands in for container_registry_push and defines CI_COMMIT_BRANCH"},
		{name: "unset of a predefined on an unmeasured source",
			args: []string{"--profile", "registry-without-branch"},
			want: listedJobs{profile: "registry-without-branch", jobs: []string{"build", "branchless-main", "registry-branchless"}},
			why:  "ADR-0250 D3: the unset applies over the stand-in column as over a measured one"},
		{name: "unset of a name the matrix leaves undefined",
			args: []string{"--profile", "push-without-mr"},
			want: listedJobs{profile: "push-without-mr", jobs: []string{"build"}},
			why:  "ADR-0250 D3: CI_MERGE_REQUEST_IID is not defined under push; the unset is no error and the jobs are those of push on main"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := profilesRepo(t)
			got, run := listedUnder(t, dir, tt.args)
			if run.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr: %q)\nwhy: %s", run.code, run.stderr, tt.why)
			}
			if diff := cmp.Diff(tt.want, got, cmp.AllowUnexported(listedJobs{})); diff != "" {
				t.Errorf("list %q (-want +got):\n%s\nwhy: %s", tt.args, diff, tt.why)
			}
		})
	}
}

func TestProfileVarFileLiftsTheUnset(t *testing.T) {
	t.Parallel()

	dir := profilesRepo(t)
	writeFile(t, filepath.Join(dir, "vars.env"), "FOO=file\n")

	control, run := listedUnder(t, dir, []string{"--profile", "mr-to-main"})
	if run.code != 0 || !slices.Contains(control.jobs, "deploy-prod") {
		t.Fatalf("without --var-file: code %d, jobs %v; want 0 and deploy-prod (stderr: %q)", run.code, control.jobs, run.stderr)
	}
	got, run := listedUnder(t, dir, []string{"--profile", "mr-to-main", "--var-file", "vars.env"})
	if run.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", run.code, run.stderr)
	}
	if want := []string{"build", "from-base"}; !slices.Equal(got.jobs, want) {
		t.Errorf("jobs = %v, want %v: --var-file is level 2, above the profile's unset (ADR-0250 D3)", got.jobs, want)
	}
}

var tableColumns = regexp.MustCompile(` {2,}`)

func TestVarsPrintsWhatTheProfileUnsets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want map[string][]string
		why  string
	}{
		{name: "mr-to-main",
			args: []string{"--profile", "mr-to-main"},
			want: map[string][]string{
				"CI_COMMIT_BRANCH": {"CI_COMMIT_BRANCH", "<not defined>", "profile mr-to-main"},
				"FOO":              {"FOO", "<not defined>", "profile mr-to-main"},
				"DEPLOY_ENV":       {"DEPLOY_ENV", "prod", "profile (profile mr-to-main)"},
				"FROM_BASE":        {"FROM_BASE", "kept", "profile (profile mr-to-main)"},
			},
			why: "SPEC §7.1: an unset variable is printed, not dropped silently"},
		{name: "--var over the unset",
			args: []string{"--profile", "mr-to-main", "--var", "FOO=x"},
			want: map[string][]string{
				"CI_COMMIT_BRANCH": {"CI_COMMIT_BRANCH", "<not defined>", "profile mr-to-main"},
				"FOO":              {"FOO", "x", "--var"},
			},
			why: "ADR-0250 D3: --var lifts the unset"},
		{name: "no --profile",
			args: nil,
			want: map[string][]string{
				"FOO": {"FOO", "global", "global (.gitlab-ci.yml)"},
			},
			why: "control: the same FOO without the profile"},
		{name: "triggered-untriggered",
			args: []string{"--profile", "triggered-untriggered"},
			want: map[string][]string{
				"CI_PIPELINE_TRIGGERED": {"CI_PIPELINE_TRIGGERED", "<not defined>", "profile triggered-untriggered"},
			},
			why: "ADR-0250 D3: the unset of a predefined the trigger column defines"},
		{name: "--var over the unset of a predefined",
			args: []string{"--profile", "triggered-untriggered", "--var", "CI_PIPELINE_TRIGGERED=x"},
			want: map[string][]string{
				"CI_PIPELINE_TRIGGERED": {"CI_PIPELINE_TRIGGERED", "x", "--var"},
			},
			why: "ADR-0250 D3: --var lifts the unset"},
		{name: "registry-without-branch",
			args: []string{"--profile", "registry-without-branch"},
			want: map[string][]string{
				"CI_COMMIT_BRANCH": {"CI_COMMIT_BRANCH", "<not defined>", "profile registry-without-branch"},
			},
			why: "ADR-0250 D3: the unset applies on an unmeasured source too"},
		{name: "push-without-mr",
			args: []string{"--profile", "push-without-mr"},
			want: map[string][]string{
				"CI_MERGE_REQUEST_IID": {"CI_MERGE_REQUEST_IID", "<not defined>", "profile push-without-mr"},
			},
			why: "ADR-0250 D3: an unset of a name push leaves undefined is printed as the profile's, not refused"},
	}

	t.Log(`expectation from SPEC §7.1, not from an oracle: "CI_COMMIT_BRANCH  <not defined>  profile mr-to-main"`)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := profilesRepo(t)
			got := runCLI(t, append([]string{"vars", "-C", dir, "--no-git"}, tt.args...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
			}
			rows := map[string][]string{}
			for line := range strings.Lines(got.stdout) {
				fields := tableColumns.Split(strings.TrimRight(line, "\n"), -1)
				if _, asked := tt.want[fields[0]]; asked {
					if _, twice := rows[fields[0]]; twice {
						t.Errorf("%s is printed twice", fields[0])
					}
					rows[fields[0]] = fields
				}
			}
			if diff := cmp.Diff(tt.want, rows); diff != "" {
				t.Errorf("vars rows (-want +got):\n%s\nstdout:\n%s\nwhy: %s", diff, got.stdout, tt.why)
			}
		})
	}
}

func TestUndefinedProfileIsAnEnvironmentError(t *testing.T) {
	t.Parallel()

	commands := [][]string{{"lint"}, {"list"}, {"vars"}, {"check"}, {"dump", "--form", "merged"}, {"dump", "--form", "typed"}}
	for _, command := range commands {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			t.Parallel()

			if !slices.Contains(commandCodes(t, command[0]), 3) {
				t.Fatalf("SPEC §4.6 does not allow %s code 3", command[0])
			}
			dir := profilesRepo(t)
			got := runCLI(t, append(append([]string{}, command...), "-C", dir, "--no-git", "--profile", "nope"))

			if got.code != 3 {
				t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
			}
			if want := "glci: profile \"nope\" is not defined in .glci/config.yml\n"; !strings.HasPrefix(got.stderr, want) {
				t.Errorf("stderr = %q, want it to start with %q", got.stderr, want)
			}
			for _, job := range []string{"build", "deploy-prod", "from-base"} {
				if strings.Contains(got.stdout, job) {
					t.Errorf("stdout = %q names job %s, want no run under an undefined profile", got.stdout, job)
				}
			}
		})
	}
}

func TestBrokenProfileReportsItsOwnErrorOnly(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\n",
		".glci/config.yml": "profiles:\n  ok:\n    source: push\n  broken:\n    extends: absent\n",
	})
	got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--profile", "broken"})

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
	}
	if want := `profile "broken" extends "absent", which is not defined`; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to mention %q", got.stderr, want)
	}
	if strings.Contains(got.stderr, "is not defined in .glci/config.yml") {
		t.Errorf("stderr = %q, want no \"not defined\" for a profile the file defines (ADR-0250 D1)", got.stderr)
	}
}
