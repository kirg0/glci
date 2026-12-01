package cli_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const runSelectConfig = "stages: [build, test]\nplain:\n  stage: build\n  script: [make]\nbuild:\n  stage: build\n  script: [make]\n  when: manual\ntest:\n  stage: test\n  script: [make]\n  when: manual\n"

func TestRunSelectionFlagErrorsExitWithCode3AndStartNothing(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": runSelectConfig})
	tests := []struct {
		name   string
		args   []string
		stderr string
		why    string
	}{
		{"stage empty", []string{"--stage", ""}, "glci: invalid value \"\" for --stage: a stage name\n", "an explicit empty value is not the default"},
		{"stage undefined", []string{"--stage", "zzz"}, "glci: stage \"zzz\" is not defined in the pipeline\n", "ADR-0317 D4"},
		{"stage without a selected job", []string{"--stage", "test", "plain"}, "glci: no selected jobs in stage \"test\"\n", "ADR-0317 D4: the name plain pulls no job of the stage test"},
		{"manual of a missing job", []string{"--manual", "nosuch"}, "glci: --manual job \"nosuch\" is not in the pipeline\n", "ADR-0317 D6"},
		{"manual repeated", []string{"--manual", "nosuch", "--manual", "zzz"}, "glci: --manual jobs \"nosuch\", \"zzz\" are not in the pipeline\n", "ADR-0317 D6: the flag is repeatable and the last one does not win"},
		{"manual of a job that is not manual", []string{"--manual", "plain"}, "glci: --manual job \"plain\" is not when: manual\n", "ADR-0317 D6"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, runArgs(dir, tc.args...))
			if got.code != 3 || got.stderr != tc.stderr {
				t.Errorf("%v: code %d, stderr %q; want 3 and %q (%s)", tc.args, got.code, got.stderr, tc.stderr, tc.why)
			}
		})
	}

	for _, ok := range [][]string{{"--stage", "test"}, {"--stage", "test", "--no-needs"}, {"--keep-containers", "--stage", "test"}} {
		if got := runCLI(t, runArgs(dir, ok...)); got.code != 0 || got.stderr != "" {
			t.Errorf("control %v: code %d, stderr %q, want 0 and nothing", ok, got.code, got.stderr)
		}
	}
}

func TestRunManualErrorsOfBothKindsAreTwoEvents(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": runSelectConfig})
	got := runCLI(t, runArgs(dir, "--manual", "plain", "--manual", "nosuch", "--output", "json"))
	if got.code != 3 || got.stderr != "" {
		t.Errorf("code %d, stderr %q, want 3 and nothing: under --output json the errors ride the stream", got.code, got.stderr)
	}
	want := []string{`--manual job "nosuch" is not in the pipeline`, `--manual job "plain" is not when: manual`}
	if diff := cmp.Diff(want, errorMessages(t, got.stdout)); diff != "" {
		t.Errorf("error events (-want +got):\n%s", diff)
	}
}

func TestRunOnlySelectionFlagsAreRefusedByOtherCommands(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": runSelectConfig})
	commands := [][]string{
		{"lint", "-C", dir, "--no-git"},
		slices.Concat([]string{"list", "-C", dir}, listProfile),
		slices.Concat([]string{"tree", "-C", dir}, listProfile),
		slices.Concat([]string{"check", "-C", dir}, listProfile),
		{"dump", "-C", dir, "--no-git"},
	}
	for _, flag := range []struct {
		args   []string
		stderr string
	}{
		{[]string{"--stage", "build"}, "glci: flag --stage is not implemented in this release\n"},
		{[]string{"--no-needs"}, "glci: flag --no-needs is not implemented in this release\n"},
		{[]string{"--manual", "build"}, "glci: flag --manual is not implemented in this release\n"},
		{[]string{"--keep-containers"}, "glci: flag --keep-containers is not implemented in this release\n"},
	} {
		for _, command := range commands {
			args := slices.Concat(command, flag.args)
			got := runCLI(t, args)
			if got.code != 3 || got.stderr != flag.stderr || got.stdout != "" {
				t.Errorf("%v: code %d, stderr %q, stdout %q; want 3, %q and nothing on stdout", args[:1], got.code, got.stderr, got.stdout, flag.stderr)
			}
		}
	}
}
