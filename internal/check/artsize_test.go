package check_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/model"
)

const mibBytes = 1 << 20

type artProbed struct {
	Paths     []string
	Exclude   []string
	Untracked bool
}

type artJob struct {
	name      string
	paths     []string
	exclude   []string
	untracked bool
}

func (j artJob) resolved() model.ResolvedJob {
	var a *model.Artifacts
	if j.paths != nil || j.exclude != nil || j.untracked {
		a = &model.Artifacts{Paths: j.paths, Exclude: j.exclude, Untracked: j.untracked}
	}

	return model.ResolvedJob{Job: &model.Job{Name: j.name, Artifacts: a}, Name: j.name, Included: true}
}

type artProbe struct {
	t      *testing.T
	sizes  map[string]int64
	errs   map[string]error
	mu     sync.Mutex
	probed []artProbed
}

func (p *artProbe) size(_ context.Context, root string, a *model.Artifacts) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if root != "/work/project" {
		p.t.Errorf("probe asked about root %q, want /work/project", root)
	}
	p.probed = append(p.probed, artProbed{Paths: a.Paths, Exclude: a.Exclude, Untracked: a.Untracked})
	key := "untracked"
	if len(a.Paths) > 0 {
		key = a.Paths[0]
	}
	if err, ok := p.errs[key]; ok {
		return 0, err
	}
	size, ok := p.sizes[key]
	if !ok {
		p.t.Errorf("probe asked about %q, which the case did not declare", key)

		return 0, errors.New("undeclared question")
	}

	return size, nil
}

const artExplain = "The estimate is the uncompressed size of the files that exist before the job runs and match its artifacts. " +
	"GitLab compares the uploaded zip archive with max_artifacts_size and rejects the upload with HTTP 413 when it is larger. " +
	"Job, estimate and limit:"

func artSkip(detail string) check.Result {
	return check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: detail}
}

func TestArtSize(t *testing.T) {
	t.Parallel()

	const limit = int64(1 * mibBytes)

	tests := []struct {
		name      string
		why       string
		noJobs    bool
		noPipe    bool
		notMade   bool
		noRoot    bool
		noPort    bool
		noGit     bool
		limit     int64
		jobs      []artJob
		sizes     map[string]int64
		errs      map[string]error
		want      check.Result
		wantProbe []artProbed
	}{
		{
			name: "jobs_not_resolved", why: "Jobs nil means the phase did not run", noJobs: true, limit: limit,
			want: artSkip("the jobs of the profile were not resolved in this run"),
		},
		{
			name: "pipeline_not_resolved", why: "Pipeline nil means resolve did not run", noPipe: true, limit: limit,
			jobs: []artJob{{name: "b", paths: []string{"a"}}},
			want: artSkip("the jobs of the profile were not resolved in this run"),
		},
		{
			name: "workflow_creates_no_pipeline", why: "no pipeline, no archive", notMade: true, limit: limit,
			jobs: []artJob{{name: "b", paths: []string{"a"}}},
			want: artSkip("workflow:rules create no pipeline in this profile, so it has no jobs"),
		},
		{
			name: "root_unknown", why: "files cannot be measured without the project directory", noRoot: true, limit: limit,
			jobs: []artJob{{name: "b", paths: []string{"a"}}},
			want: artSkip("the project directory is not known in this run"),
		},
		{
			name: "no_artifacts_declared", why: "a job without artifacts has nothing to measure", limit: limit,
			jobs: []artJob{{name: "b"}},
			want: check.Result{Status: check.StatusPass, Detail: "no job declares artifact paths"},
		},
		{
			name: "no_limit", why: "a limit of 0 states no limit", limit: 0,
			jobs: []artJob{{name: "b", paths: []string{"a"}}},
			want: artSkip("max_artifacts_size states no limit, so artifacts of any size are accepted"),
		},
		{
			name: "every_path_is_a_variable", why: "variables expand only in the job", limit: limit,
			jobs: []artJob{{name: "b", paths: []string{"$OUT/x"}}},
			want: artSkip("no artifact path of the profile can be estimated before the job runs; not estimated: b: $OUT/x, holding a variable with no value before the job runs"),
		},
		{
			name: "no_probe_configured", why: "a check without its port must not pass", noPort: true, limit: limit,
			jobs: []artJob{{name: "b", paths: []string{"a"}}},
			want: check.Result{Status: check.StatusFail, Detail: "no artifact size probe is configured for checks"},
		},
		{
			name: "under_the_limit", why: "plain pass", limit: limit,
			jobs:      []artJob{{name: "b", paths: []string{"a"}}, {name: "c", paths: []string{"d"}}},
			sizes:     map[string]int64{"a": 10, "d": 20},
			want:      check.Result{Status: check.StatusPass, Detail: "2 jobs with artifacts estimated under the 1.0 MiB limit"},
			wantProbe: []artProbed{{Paths: []string{"a"}}, {Paths: []string{"d"}}},
		},
		{
			name: "over_the_limit", why: "plain fail", limit: limit,
			jobs:  []artJob{{name: "small", paths: []string{"a"}}, {name: "big", paths: []string{"d"}}},
			sizes: map[string]int64{"a": 10, "d": 3 * mibBytes},
			want: check.Result{
				Status: check.StatusFail,
				Detail: "1 job over the 1.0 MiB artifact size limit: big",
				Long:   artExplain + "\nbig: 3.0 MiB > 1.0 MiB",
			},
			wantProbe: []artProbed{{Paths: []string{"a"}}, {Paths: []string{"d"}}},
		},
		{
			name: "estimate_equals_limit", why: "GitLab rejects only a larger archive", limit: limit,
			jobs:      []artJob{{name: "b", paths: []string{"a"}}},
			sizes:     map[string]int64{"a": limit},
			want:      check.Result{Status: check.StatusPass, Detail: "1 job with artifacts estimated under the 1.0 MiB limit"},
			wantProbe: []artProbed{{Paths: []string{"a"}}},
		},
		{
			name: "estimate_is_one_byte_over", why: "equal MiB strings fall back to bytes", limit: limit,
			jobs:  []artJob{{name: "b", paths: []string{"a"}}},
			sizes: map[string]int64{"a": limit + 1},
			want: check.Result{
				Status: check.StatusFail,
				Detail: "1 job over the 1.0 MiB artifact size limit: b",
				Long:   artExplain + "\nb: 1048577 bytes > 1048576 bytes",
			},
			wantProbe: []artProbed{{Paths: []string{"a"}}},
		},
		{
			name: "matrix_instances_are_measured_each", why: "the limit is per archive and every instance uploads its own", limit: limit,
			jobs:  []artJob{{name: "t 1/2", paths: []string{"a"}}, {name: "t 2/2", paths: []string{"a"}}},
			sizes: map[string]int64{"a": 2 * mibBytes},
			want: check.Result{
				Status: check.StatusFail,
				Detail: "2 jobs over the 1.0 MiB artifact size limit: t 1/2, t 2/2",
				Long:   artExplain + "\nt 1/2: 2.0 MiB > 1.0 MiB\nt 2/2: 2.0 MiB > 1.0 MiB",
			},
			wantProbe: []artProbed{{Paths: []string{"a"}}, {Paths: []string{"a"}}},
		},
		{
			name: "estimation_error_beside_an_overrun", why: "the broken job comes first: an implementation that stops at the first problem loses the overrun", limit: limit,
			jobs:  []artJob{{name: "broken", paths: []string{"x"}}, {name: "big", paths: []string{"d"}}},
			sizes: map[string]int64{"d": 3 * mibBytes},
			errs:  map[string]error{"x": errors.New("boom")},
			want: check.Result{
				Status: check.StatusFail,
				Detail: "1 job with artifacts that could not be estimated: broken",
				Long: "glci could not measure the files these jobs would archive. Job and error:\nbroken: boom\n" +
					artExplain + "\nbig: 3.0 MiB > 1.0 MiB",
			},
			wantProbe: []artProbed{{Paths: []string{"x"}}, {Paths: []string{"d"}}},
		},
		{
			name: "variable_path_beside_a_plain_one", why: "only the plain path is measured and the other is named", limit: limit,
			jobs:      []artJob{{name: "b", paths: []string{"a", "$OUT/y"}}},
			sizes:     map[string]int64{"a": 5},
			want:      check.Result{Status: check.StatusPass, Detail: "1 job with artifacts estimated under the 1.0 MiB limit; not estimated: b: $OUT/y, holding a variable with no value before the job runs"},
			wantProbe: []artProbed{{Paths: []string{"a"}}},
		},
		{
			name: "variable_in_exclude", why: "an unexpanded exclude must not reach the probe as a glob", limit: limit,
			jobs:      []artJob{{name: "b", paths: []string{"a"}, exclude: []string{"keep/**", "$SKIP/*"}}},
			sizes:     map[string]int64{"a": 5},
			want:      check.Result{Status: check.StatusPass, Detail: "1 job with artifacts estimated under the 1.0 MiB limit; not estimated: b: exclude $SKIP/*, holding a variable with no value before the job runs"},
			wantProbe: []artProbed{{Paths: []string{"a"}, Exclude: []string{"keep/**"}}},
		},
		{
			name: "untracked_with_git", why: "control of the no-git case: here the probe sees untracked", limit: limit,
			jobs:      []artJob{{name: "b", untracked: true}},
			sizes:     map[string]int64{"untracked": 5},
			want:      check.Result{Status: check.StatusPass, Detail: "1 job with artifacts estimated under the 1.0 MiB limit"},
			wantProbe: []artProbed{{Untracked: true}},
		},
		{
			name: "untracked_without_git", why: "--no-git keeps git from listing the files", noGit: true, limit: limit,
			jobs: []artJob{{name: "b", untracked: true}},
			want: artSkip("no artifact path of the profile can be estimated before the job runs; not estimated: b: untracked, as --no-git keeps git from listing them"),
		},
		{
			name: "untracked_without_git_beside_paths", why: "paths still measured, untracked dropped from the probe", noGit: true, limit: limit,
			jobs:      []artJob{{name: "b", paths: []string{"a"}, untracked: true}},
			sizes:     map[string]int64{"a": 5},
			want:      check.Result{Status: check.StatusPass, Detail: "1 job with artifacts estimated under the 1.0 MiB limit; not estimated: b: untracked, as --no-git keeps git from listing them"},
			wantProbe: []artProbed{{Paths: []string{"a"}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := func() (check.Result, []artProbed) {
				probe := &artProbe{t: t, sizes: tc.sizes, errs: tc.errs}
				opts := check.EnvOptions{Root: "/work/project", NoGit: tc.noGit, ArtifactsMaxSize: tc.limit}
				if tc.noRoot {
					opts.Root = ""
				}
				if !tc.noPort {
					opts.ArtifactsSize = probe.size
				}
				if !tc.noPipe {
					opts.Pipeline = &model.Pipeline{}
				}
				if !tc.noJobs {
					in := &check.JobsInput{Created: !tc.notMade}
					for _, j := range tc.jobs {
						in.Jobs = append(in.Jobs, j.resolved())
					}
					opts.Jobs = in
				}
				c := jobCheck(t, check.ArtSize)

				return c.Run(t.Context(), check.NewEnv(opts)), probe.probed
			}
			got, probed := run()
			again, _ := run()
			if diff := cmp.Diff(got, again); diff != "" {
				t.Errorf("a second run differs (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Run (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantProbe, probed); diff != "" {
				t.Errorf("questions put to the probe (-want +got):\n%s", diff)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.why)
			}
		})
	}
}

func TestArtSizeResourcesAreOnePerMeasuredJob(t *testing.T) {
	t.Parallel()

	jobs := []artJob{
		{name: "measured", paths: []string{"a"}},
		{name: "variable", paths: []string{"$X/y"}},
		{name: "none"},
		{name: "matrix 1/2", paths: []string{"m"}},
	}
	build := func(root string, limit int64) []check.ResourceKey {
		in := &check.JobsInput{Created: true}
		for _, j := range jobs {
			in.Jobs = append(in.Jobs, j.resolved())
		}
		env := check.NewEnv(check.EnvOptions{Root: root, ArtifactsMaxSize: limit, Jobs: in})

		return jobCheck(t, check.ArtSize).Resources(env)
	}

	want := []check.ResourceKey{"fs:artifacts:measured", "fs:artifacts:matrix 1/2"}
	if diff := cmp.Diff(want, build("/work/project", mibBytes)); diff != "" {
		t.Errorf("Resources (-want +got):\n%s", diff)
	}
	if got := build("", mibBytes); len(got) != 0 {
		t.Errorf("Resources without a project directory = %v, want none", got)
	}
	if got := build("/work/project", 0); len(got) != 0 {
		t.Errorf("Resources without a limit = %v, want none", got)
	}
}
