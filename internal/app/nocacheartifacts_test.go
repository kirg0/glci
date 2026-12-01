package app_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/exec"
)

const noCacheArtifactsConfig = `stages: [one, two]
a:
  stage: one
  script: [x]
  artifacts:
    paths: [out/big.bin]
b:
  stage: two
  script: [x]
  dependencies: [a]
  cache:
    key: zzz-k
    paths: [zzz/]
    policy: pull
`

func verdictOf(t *testing.T, outcomes []check.Outcome, id check.ID) (string, string) {
	t.Helper()

	for _, o := range outcomes {
		if o.Spec.ID != id {
			continue
		}
		v := o.Result.Status.String()
		if o.Result.Reason != check.SkipReasonNone {
			v += "/" + o.Result.Reason.String()
		}

		return v, o.Result.Detail
	}
	t.Fatalf("no outcome for %s among %d", id, len(outcomes))

	return "", ""
}

func TestCheckAndRunGateSkipTheChecksOfDisabledFeatures(t *testing.T) {
	t.Parallel()

	files := map[string]string{".gitlab-ci.yml": noCacheArtifactsConfig, "out/big.bin": "zzz"}
	tests := []struct {
		name  string
		flags app.CheckFlags
		cache [2]string
		size  [2]string
		why   string
	}{
		{
			name:  "no flags",
			cache: [2]string{"pass", ""}, size: [2]string{"pass", ""},
			why: "control: both checks run on the same fixture",
		},
		{
			name:  "no cache",
			flags: app.CheckFlags{NoCache: true},
			cache: [2]string{"skip/not_applicable", "cache is disabled by --no-cache"}, size: [2]string{"pass", ""},
			why: "ADR-0337 D5",
		},
		{
			name:  "no artifacts",
			flags: app.CheckFlags{NoArtifacts: true},
			cache: [2]string{"pass", ""}, size: [2]string{"skip/not_applicable", "artifacts are disabled by --no-artifacts"},
			why: "ADR-0337 D5",
		},
	}
	for _, tc := range tests {
		verdicts := func(outcomes []check.Outcome) (cache, size [2]string) {
			cache[0], cache[1] = verdictOf(t, outcomes, check.CacheWritable)
			size[0], size[1] = verdictOf(t, outcomes, check.ArtSize)

			return cache, size
		}
		wantDetail := func(got, want [2]string) [2]string {
			if want[1] == "" {
				got[1] = ""
			}

			return got
		}
		t.Run(tc.name+"/check", func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, files)
			opts := app.LintOptions{File: ".gitlab-ci.yml", Root: root, ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"}, NoGit: true, Environ: runtimeEnviron(nil), GitLabVersion: pinnedVersion}
			res, err := app.Check(context.Background(), opts, tc.flags, nil, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Check = %v", err)
			}
			cache, size := verdicts(res.Checks)
			if diff := cmp.Diff(tc.cache, wantDetail(cache, tc.cache)); diff != "" {
				t.Errorf("%s (-want +got) (%s):\n%s", check.CacheWritable, tc.why, diff)
			}
			if diff := cmp.Diff(tc.size, wantDetail(size, tc.size)); diff != "" {
				t.Errorf("%s (-want +got) (%s):\n%s", check.ArtSize, tc.why, diff)
			}
			_, statErr := os.Stat(filepath.Join(root, ".glci", "cache"))
			if tc.flags.NoCache != (statErr != nil) || (statErr != nil && !errors.Is(statErr, fs.ErrNotExist)) {
				t.Errorf("stat .glci/cache = %v with no-cache %t: the probe creates the directory exactly when the check runs (%s)", statErr, tc.flags.NoCache, tc.why)
			}
		})
		t.Run(tc.name+"/run gate", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{}
			res, _, err := runApp(t, runInput{files: files, flags: tc.flags}, f)
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			if len(f.calls()) == 0 {
				t.Fatal("the gate started no job, so its checks are not the ones of a run")
			}
			cache, size := verdicts(res.Checks)
			if diff := cmp.Diff(tc.cache, wantDetail(cache, tc.cache)); diff != "" {
				t.Errorf("%s (-want +got) (%s):\n%s", check.CacheWritable, tc.why, diff)
			}
			if diff := cmp.Diff(tc.size, wantDetail(size, tc.size)); diff != "" {
				t.Errorf("%s (-want +got) (%s):\n%s", check.ArtSize, tc.why, diff)
			}
		})
	}
}

func TestRunSharedWorkspaceWarnsOnlyOfTheFeaturesThatAreOn(t *testing.T) {
	t.Parallel()

	const (
		artifactPaths = `job "a": artifacts:paths: isolation is disabled by --workspace shared`
		dependencies  = `job "b": dependencies: isolation is disabled by --workspace shared`
		cachePolicy   = `job "b": cache:policy: isolation is disabled by --workspace shared`
	)
	tests := []struct {
		name  string
		flags app.CheckFlags
		want  []string
		why   string
	}{
		{"no flags", app.CheckFlags{}, []string{artifactPaths, dependencies, cachePolicy}, "control: all three keys are named"},
		{"no cache", app.CheckFlags{NoCache: true}, []string{artifactPaths, dependencies}, "ADR-0337 D6: cache:policy is not in effect"},
		{"no artifacts", app.CheckFlags{NoArtifacts: true}, []string{cachePolicy}, "ADR-0337 D6: artifacts:paths and dependencies are not in effect"},
		{"both", app.CheckFlags{NoCache: true, NoArtifacts: true}, nil, "ADR-0337 D6: nothing is in effect"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{}
			res, rec, err := runApp(t, runInput{
				files: map[string]string{".gitlab-ci.yml": noCacheArtifactsConfig},
				flags: tc.flags,
				rf:    app.RunFlags{Concurrency: 1, Workspace: exec.WorkspaceShared},
			}, f)
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			if diff := cmp.Diff(tc.want, isolationWarnings(res)); diff != "" {
				t.Errorf("warnings of the result (-want +got) (%s):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(tc.want, errorEventMessages(rec)); diff != "" {
				t.Errorf("error events (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}
