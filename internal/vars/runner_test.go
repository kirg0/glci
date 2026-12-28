package vars_test

import (
	"os"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const runnerFlagsFile = "../../testdata/vars/runner_flags.yaml"

var fiveOverrides = []string{
	"CI_DISPOSABLE_ENVIRONMENT",
	"CI_RUNNER_EXECUTABLE_ARCH",
	"CI_RUNNER_REVISION",
	"CI_RUNNER_VERSION",
	"RUNNER_TEMP_PROJECT_DIR",
}

func wantFeatureFlags(t *testing.T) []vars.FeatureFlag {
	t.Helper()

	src, err := os.ReadFile(runnerFlagsFile)
	if err != nil {
		t.Fatalf("read %s: %v", runnerFlagsFile, err)
	}
	var doc struct {
		True  []string `yaml:"true_by_default"`
		False []string `yaml:"false_by_default"`
	}
	dec, err := yamlutil.Decode(runnerFlagsFile, src, &doc)
	if err != nil {
		t.Fatalf("decode %s: %v", runnerFlagsFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", runnerFlagsFile, u.Msg)
	}
	if len(doc.True) != 13 || len(doc.False) != 37 {
		t.Fatalf("%s holds %d true and %d false flags, want 13 and 37", runnerFlagsFile, len(doc.True), len(doc.False))
	}
	out := make([]vars.FeatureFlag, 0, 50)
	for _, n := range doc.True {
		out = append(out, vars.FeatureFlag{Name: n, Default: true})
	}
	for _, n := range doc.False {
		out = append(out, vars.FeatureFlag{Name: n})
	}
	slices.SortFunc(out, func(a, b vars.FeatureFlag) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}

		return 0
	})

	return out
}

func TestRunnerFeatureFlagsFollowThePinnedRunner(t *testing.T) {
	t.Parallel()

	want := wantFeatureFlags(t)
	if diff := cmp.Diff(want, vars.FeatureFlags()); diff != "" {
		t.Errorf("FeatureFlags (-want +got):\n%s", diff)
	}
	for _, f := range want {
		if _, found := slices.BinarySearch(vars.Names(), f.Name); found {
			t.Errorf("%s is a row of the predefined table too: the page of predefined variables has no feature flag", f.Name)
		}
	}
}

func TestRunnerNames(t *testing.T) {
	t.Parallel()

	if diff := cmp.Diff(fiveOverrides, vars.RunnerOverrides()); diff != "" {
		t.Errorf("RunnerOverrides (-want +got):\n%s", diff)
	}
	var want []string
	for _, f := range wantFeatureFlags(t) {
		want = append(want, f.Name)
	}
	want = append(want, "RUNNER_TEMP_PROJECT_DIR")
	slices.Sort(want)
	if diff := cmp.Diff(want, vars.RunnerNames()); diff != "" {
		t.Errorf("RunnerNames (-want +got):\n%s", diff)
	}
}

func TestProjectDir(t *testing.T) {
	t.Parallel()

	profile := vars.Profile{Source: "push", Ref: "main"}
	inCI := env(map[string]string{"GITLAB_CI": "true", "CI_PROJECT_DIR": "/zzz/from-env", "CI_PROJECT_PATH": "zzz/other"})
	outside := env(map[string]string{"CI_PROJECT_DIR": "/zzz/from-env"})
	tests := []struct {
		name  string
		facts vars.Facts
		want  string
		why   string
	}{
		{"nothing known", vars.Facts{Profile: profile}, "", "no mount path and no project path"},
		{"the mount", vars.Facts{Profile: profile, ProjectDir: "/zzz/mount"}, "/zzz/mount", "the mount path inside the container"},
		{"the environment inside CI", vars.Facts{Profile: profile, ProjectDir: "/zzz/mount", Env: inCI}, "/zzz/from-env", "GITLAB_CI=true takes the environment of the job"},
		{"the environment outside CI", vars.Facts{Profile: profile, Env: outside}, "", "outside CI the environment is no source"},
		{
			"the project path", vars.Facts{Profile: profile, Env: env(map[string]string{"GITLAB_CI": "true", "CI_PROJECT_PATH": "zzz/grp/proj"})},
			"/builds/zzz/grp/proj", "/builds/<CI_PROJECT_PATH>",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := vars.ProjectDir(tc.facts); got != tc.want {
				t.Errorf("ProjectDir = %q, want %q (%s)", got, tc.want, tc.why)
			}
		})
	}
}
