package app

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

const idsPipeline = `image: zzz/img:1
variables:
  GIT_STRATEGY: none
stages: [one, two]
producer:
  stage: one
  script: [x]
  artifacts:
    reports:
      dotenv: d.env
middle:
  stage: one
  script: [x]
consumer:
  stage: two
  needs: [producer]
  script: [x]
`

var idsNames = []string{"producer", "middle", "consumer"}

func runNumbered(t *testing.T, root string, rf RunFlags) (ids map[string]int, probe *dotenvProbe) {
	t.Helper()

	jobs, g := resolvePipeline(t, idsPipeline)
	res, opts, _ := contextResult(t, root)
	opts.Vars = []vars.Var{
		{Name: "CI_PROJECT_DIR", Value: zzzProjectDir, Level: vars.LevelCLI},
		{Name: "CI_PROJECT_PATH", Value: "zzz/project", Level: vars.LevelCLI},
	}
	rf.Workspace = exec.WorkspaceShared
	rc, err := newJobRunContext(t.Context(), res, opts, CheckFlags{}, rf, jobs, func(string) {}, nil)
	if err != nil {
		t.Fatalf("newJobRunContext = %v", err)
	}
	rc.graph = g
	ci := map[string]string{"GITLAB_CI": "true", "CI_PROJECT_URL": "https://gitlab.example.com/zzz/project"}
	rc.tables.facts.Env = func(name string) (string, bool) { v, ok := ci[name]; return v, ok }
	rc.output = io.Discard
	probe = newDotenvProbe(map[string]string{"producer": "FROM_PRODUCER=yes\n"})
	runDotenvJobs(t, rc, jobs, probe, idsNames...)

	ids = map[string]int{}
	for _, name := range idsNames {
		v, ok := probe.value(name, "CI_JOB_ID")
		if !ok {
			t.Fatalf("%s runs without CI_JOB_ID", name)
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("CI_JOB_ID of %s = %q: %v", name, v, err)
		}
		ids[name] = n
		if url, _ := probe.value(name, "CI_JOB_URL"); url != "https://gitlab.example.com/zzz/project/-/jobs/"+v {
			t.Errorf("CI_JOB_URL of %s = %q, want CI_PROJECT_URL + /-/jobs/%s", name, url, v)
		}
	}
	if v, _ := probe.value("consumer", "FROM_PRODUCER"); v != "yes" {
		t.Errorf("consumer has FROM_PRODUCER = %q, want yes: the sources of artifacts are found by position, not by CI_JOB_ID (ids %v)", v, ids)
	}

	return ids, probe
}

func TestJobIDsOfRunsDoNotOverlap(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	first, _ := runNumbered(t, root, RunFlags{})
	second, _ := runNumbered(t, root, RunFlags{})

	want := []map[string]int{
		{"producer": 1, "middle": 2, "consumer": 3},
		{"producer": 4, "middle": 5, "consumer": 6},
	}
	if diff := cmp.Diff(want, []map[string]int{first, second}); diff != "" {
		t.Errorf("CI_JOB_ID of two runs on one checkout (-want +got):\n%s", diff)
	}
}

func TestJobIDsUnderPipelineIDStartAtOneAndLeaveTheStateAlone(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	runNumbered(t, root, RunFlags{})
	state := filepath.Join(root, ".glci", "state.json")
	before, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}

	first, _ := runNumbered(t, root, RunFlags{PipelineID: 7})
	second, _ := runNumbered(t, root, RunFlags{PipelineID: 7})

	want := map[string]int{"producer": 1, "middle": 2, "consumer": 3}
	for i, got := range []map[string]int{first, second} {
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("run %d under --pipeline-id (-want +got):\n%s", i+1, diff)
		}
	}
	after, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("state.json changed under --pipeline-id:\nbefore %s\nafter  %s", before, after)
	}
}

func TestJobIDsKeepTheLogSuffixByPosition(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	runNumbered(t, root, RunFlags{})
	jobs, _ := resolvePipeline(t, "image: zzz/img:1\na b:\n  script: [x]\n\"a:b\":\n  script: [x]\n")
	res, opts, _ := contextResult(t, root)
	rc, err := newJobRunContext(t.Context(), res, opts, CheckFlags{}, RunFlags{}, jobs, func(string) {}, nil)
	if err != nil {
		t.Fatalf("newJobRunContext = %v", err)
	}
	if got := rc.ids[&jobs[0]]; got == 1 {
		t.Fatalf("control: job id %d equals the position, the suffix below would prove nothing", got)
	}
	want := []string{"a_b-1", "a_b-2"}
	var got []string
	for i := range jobs {
		got = append(got, rc.logs.stem(&jobs[i]))
	}
	slices.Sort(got)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("stems of two jobs with one slug (-want +got):\n%s", diff)
	}
}

func TestJobTableImageAndTimeout(t *testing.T) {
	t.Parallel()

	base := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}
	tests := []struct {
		name   string
		mutate func(*model.ResolvedJob)
		want   map[string]string
		why    string
	}{
		{
			name: "image with a variable",
			mutate: func(rj *model.ResolvedJob) {
				rj.Env = zzzVars("TAG", "3.2")
				rj.Image = &model.Image{Name: "ruby:$TAG"}
			},
			want: map[string]string{"CI_JOB_IMAGE": "ruby:3.2", "CI_JOB_TIMEOUT": "3600"},
			why:  "the runner step expands the image name",
		},
		{
			name:   "the image refers to itself",
			mutate: func(rj *model.ResolvedJob) { rj.Image = &model.Image{Name: "$CI_JOB_IMAGE"} },
			want:   map[string]string{"CI_JOB_IMAGE": "$CI_JOB_IMAGE", "CI_JOB_TIMEOUT": "3600"},
			why:    "one pass, no cycle",
		},
		{
			name: "variables of the job replace the image",
			mutate: func(rj *model.ResolvedJob) {
				rj.Env = zzzVars("CI_JOB_IMAGE", "mine", "CI_JOB_TIMEOUT", "1")
			},
			want: map[string]string{"CI_JOB_IMAGE": "mine", "CI_JOB_TIMEOUT": "1"},
			why:  "both stand below variables:",
		},
		{
			name: "timeout of the job",
			mutate: func(rj *model.ResolvedJob) {
				rj.Timeout = 90 * time.Minute
			},
			want: map[string]string{"CI_JOB_IMAGE": "zzz/img:1", "CI_JOB_TIMEOUT": "5400"},
			why:  "1h 30m",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rj := zzzJob(func(rj *model.ResolvedJob) {
				rj.Image = &model.Image{Name: "zzz/img:1"}
				tt.mutate(rj)
			})
			got, cycle := base.of(rj, 1, time.Time{})
			if len(cycle.Errs) != 0 {
				t.Errorf("cycle reported: %v", cycle.Errs)
			}
			have := map[string]string{}
			for name := range tt.want {
				if v, ok := got.values.Value(name); ok {
					have[name] = v
				}
			}
			if diff := cmp.Diff(tt.want, have); diff != "" {
				t.Errorf("job table (-want +got), why: %s\n%s", tt.why, diff)
			}
		})
	}

	t.Run("no image", func(t *testing.T) {
		t.Parallel()

		got, _ := base.of(zzzJob(func(rj *model.ResolvedJob) { rj.Image = nil }), 1, time.Time{})
		if v, ok := got.values.Value("CI_JOB_IMAGE"); ok {
			t.Errorf("CI_JOB_IMAGE = %q for a job with no image, want not defined", v)
		}
	})
}

func TestJobTableManualFollowsTheEffectiveWhen(t *testing.T) {
	t.Parallel()

	tables := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}
	for when, want := range map[model.When]string{
		model.WhenManual:    "true",
		model.WhenDelayed:   "true",
		model.WhenOnSuccess: "",
		model.WhenAlways:    "",
	} {
		t.Run(string(when), func(t *testing.T) {
			t.Parallel()

			rj := zzzJob(func(rj *model.ResolvedJob) {
				rj.EffectiveWhen = when
				rj.ResourceGroup = "g-$CI_JOB_MANUAL"
			})
			got, _ := tables.of(rj, 1, time.Time{})
			if v := jobValue(got.values, "CI_JOB_MANUAL"); v != want {
				t.Errorf("CI_JOB_MANUAL = %q, want %q", v, want)
			}
			if name := tables.resourceGroup(rj); name != "g-"+want {
				t.Errorf("resource_group = %q, want %q", name, "g-"+want)
			}
		})
	}
}

func TestJobTablesNamesAreExpandedBeforeTheJobHasAnID(t *testing.T) {
	t.Parallel()

	ci := map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_ID": "77", "CI_JOB_ID": "88", "CI_REGISTRY_USER": "zzz-user"}
	tables := jobTables{
		facts: vars.Facts{
			ProjectDir: zzzProjectDir,
			PipelineID: 4,
			Env:        func(name string) (string, bool) { v, ok := ci[name]; return v, ok },
			Profile:    vars.Profile{Source: "push", Ref: "main"},
		},
		cli: []vars.Var{{Name: "CI_COMMIT_REF_SLUG", Value: "feature-x", Level: vars.LevelCLI}},
	}

	tests := []struct {
		name  string
		given string
		env   model.Variables
		index int
		total int
		envOf *model.Environment
		want  string
		why   string
	}{
		{name: "job id", given: "x-$CI_JOB_ID", want: "x-", why: "no id before the job is saved"},
		{name: "job url", given: "x-$CI_JOB_URL", want: "x-", why: "expanded before the job is saved"},
		{name: "job token", given: "x-$CI_JOB_TOKEN", want: "x-", why: "expanded before the job is saved"},
		{name: "pipeline id from the CI environment", given: "x-$CI_PIPELINE_ID", want: "x-", why: "a job-moment row"},
		{name: "registry user from the CI environment", given: "x-$CI_REGISTRY_USER", want: "x-", why: "expanded before the job is saved"},
		{name: "parallel index", given: "x-$CI_NODE_INDEX", index: 2, total: 2, want: "x-2", why: "expanded before the job is saved"},
		{name: "rules:variables", given: "x-$TARGET", env: zzzVars("TARGET", "eu"), want: "x-eu", why: "rules:variables stay"},
		{name: "environment name", given: "$CI_ENVIRONMENT_NAME", envOf: &model.Environment{Name: "review/$CI_COMMIT_REF_SLUG"},
			want: "review/feature-x", why: "the environment is saved first"},
		{name: "environment name from rules:variables", given: "$CI_ENVIRONMENT_NAME", env: zzzVars("TARGET", "eu"),
			envOf: &model.Environment{Name: "r/$TARGET"}, want: "r/eu", why: "expanded before the job is saved"},
		{name: "environment name over a variable of the job", given: "$CI_ENVIRONMENT_NAME", env: zzzVars("CI_ENVIRONMENT_NAME", "mine"),
			envOf: &model.Environment{Name: "real"}, want: "real", why: "the three are laid over the set"},
		{name: "environment slug", given: "$CI_ENVIRONMENT_SLUG", envOf: &model.Environment{Name: "probe"}, want: "probe", why: "expanded before the job is saved"},
		{name: "environment action", given: "a-$CI_ENVIRONMENT_ACTION", envOf: &model.Environment{Name: "probe", Action: "prepare"}, want: "a-", why: "expanded before the job is saved"},
		{name: "environment tier", given: "a-$CI_ENVIRONMENT_TIER", envOf: &model.Environment{Name: "probe", DeploymentTier: "staging"}, want: "a-", why: "expanded before the job is saved"},
		{name: "environment url", given: "a-$CI_ENVIRONMENT_URL", envOf: &model.Environment{Name: "probe", URL: "https://x.example.com"}, want: "a-", why: "expanded before the job is saved"},
		{name: "no environment", given: "a-$CI_ENVIRONMENT_NAME", want: "a-", why: "expanded before the job is saved"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rj := zzzJob(func(rj *model.ResolvedJob) {
				rj.ResourceGroup = tt.given
				rj.Env = tt.env
				rj.Instance, rj.Total = tt.index, tt.total
				rj.Environment = tt.envOf
			})
			if got := tables.resourceGroup(rj); got != tt.want {
				t.Errorf("resourceGroup(%q) = %q, want %q (%s)", tt.given, got, tt.want, tt.why)
			}
		})
	}

	t.Run("environment id is the one the job runs with", func(t *testing.T) {
		t.Parallel()

		rj := zzzJob(func(rj *model.ResolvedJob) {
			rj.ResourceGroup = "$CI_ENVIRONMENT_ID"
			rj.Environment = &model.Environment{Name: "probe"}
		})
		job, _ := tables.of(rj, 1, time.Time{})
		want, ok := job.values.Value("CI_ENVIRONMENT_ID")
		if !ok || want == "" {
			t.Fatalf("control: the job has no CI_ENVIRONMENT_ID")
		}
		if got := tables.resourceGroup(rj); got != want {
			t.Errorf("resourceGroup = %q, want %q", got, want)
		}
	})
}

func TestJobTablesEnvironmentNameHasNoJobRows(t *testing.T) {
	t.Parallel()

	tables := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir, PipelineID: 4, Profile: vars.Profile{Source: "push", Ref: "main"}}}
	tests := []struct {
		given string
		env   model.Variables
		index int
		total int
		want  string
		why   string
	}{
		{given: "review/$CI_JOB_ID", want: "review/", why: "expanded before the job is saved"},
		{given: "p-$CI_PIPELINE_ID", want: "p-", why: "a job-moment row"},
		{given: "review/$CI_JOB_NAME", want: "review/build", why: "the facts of the job"},
		{given: "x-$CI_NODE_INDEX", index: 1, total: 2, want: "x-1", why: "expanded before the job is saved"},
		{given: "a-$CI_ENVIRONMENT_NAME", want: "a-", why: "the name does not see itself"},
		{given: "r/$TARGET", env: zzzVars("TARGET", "eu"), want: "r/eu", why: "rules:variables stay"},
	}
	for _, tt := range tests {
		t.Run(tt.given, func(t *testing.T) {
			t.Parallel()

			rj := zzzJob(func(rj *model.ResolvedJob) {
				rj.Env = tt.env
				rj.Instance, rj.Total = tt.index, tt.total
				rj.Environment = &model.Environment{Name: tt.given}
			})
			got, _ := tables.of(rj, 42, time.Time{})
			if v := jobValue(got.values, "CI_ENVIRONMENT_NAME"); v != tt.want {
				t.Errorf("CI_ENVIRONMENT_NAME = %q, want %q (%s)", v, tt.want, tt.why)
			}
			if v := jobValue(got.values, "CI_JOB_ID"); v != "42" {
				t.Errorf("CI_JOB_ID of the job = %q, want 42: only the name is expanded without it", v)
			}
		})
	}
}

func TestJobImageComesFromDefault(t *testing.T) {
	t.Parallel()

	jobs, _ := resolvePipeline(t, "default:\n  image: reg.example.com/base:1\nbuild:\n  script: [x]\n  timeout: 1h 30m\n")
	got, _ := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}.of(&jobs[0], 1, time.Time{})
	have := []string{jobValue(got.values, "CI_JOB_IMAGE"), jobValue(got.values, "CI_JOB_TIMEOUT")}
	if diff := cmp.Diff([]string{"reg.example.com/base:1", "5400"}, have); diff != "" {
		t.Errorf("CI_JOB_IMAGE and CI_JOB_TIMEOUT (-want +got):\n%s", diff)
	}
}

func TestDownstreamInheritsTheConfigPath(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	parent := newRunVariables(t.Context(), root, LintOptions{Root: root, NoGit: true}, vars.Local{DefaultBranch: "main"})
	parent.configPath = "ci/root.yml"
	child := parent.downstreamFor(bridge{trigger: &model.Trigger{}})
	if got := child.facts().ConfigPath; got != "ci/root.yml" {
		t.Errorf("ConfigPath of the child = %q, want the parent's ci/root.yml", got)
	}
}

func TestJobManualInRunAfterTheRuleThatMadeItManual(t *testing.T) {
	t.Parallel()

	jobs, _ := resolvePipeline(t, "image: zzz/img:1\nbuild:\n  script: [x]\n  when: on_success\n  rules:\n    - if: $CI_JOB_MANUAL\n    - when: manual\n")
	if jobs[0].Decision.Index != 1 {
		t.Fatalf("rule %d matched, want the second: CI_JOB_MANUAL is not known while it is chosen", jobs[0].Decision.Index)
	}
	got, _ := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}.of(&jobs[0], 1, time.Time{})
	if v := jobValue(got.values, "CI_JOB_MANUAL"); v != "true" {
		t.Errorf("CI_JOB_MANUAL of the job in run = %q, want true", v)
	}
}
