package app_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

var groupEChecks = []check.ID{
	check.JobTags, check.JobManual, check.JobExcluded, check.JobTrigger,
	check.JobUnsupported, check.ArtPaths, check.CacheWritable, check.ResConcurrency,
	check.JobNeedsExcluded, check.PipeEmpty,
}

const excludedHeader = "Each job with the reason it is left out of this profile:"

type groupERun struct {
	root    string
	input   *check.JobsInput
	results map[check.ID]check.Result
}

func runGroupE(t *testing.T, ci string, profile app.ProfileInput) groupERun {
	t.Helper()

	root := writeRepo(t, map[string]string{".gitlab-ci.yml": ci})
	opts := app.LintOptions{File: ".gitlab-ci.yml", Root: root, ProfileInput: profile, NoGit: true, GitLabVersion: pinnedVersion}
	in, res, err := app.JobsInputFor(context.Background(), "check", opts, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("JobsInputFor returned an environment error: %v", err)
	}
	for _, d := range res.Diags.Errs {
		if d.Code != check.JobNeedsExcluded.String() {
			t.Fatalf("the configuration did not resolve: %v", res.Diags.Error())
		}
	}

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupRunnable}})
	env := app.NewCheckEnvFor(config.Checks{}, false, app.CheckInputs{Root: root, NoGit: true, Pipeline: res.Pipeline, Jobs: in})
	outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{})
	if err != nil {
		t.Fatalf("check.Run = %v", err)
	}

	out := groupERun{root: root, input: in, results: map[check.ID]check.Result{}}
	for _, o := range outcomes {
		if !slices.Contains(groupEChecks, o.Spec.ID) {
			continue
		}
		r := o.Result
		r.Duration = 0
		r.Detail = strings.ReplaceAll(r.Detail, root, "<root>")
		r.Long = strings.ReplaceAll(r.Long, root, "<root>")
		out.results[o.Spec.ID] = r
	}
	for _, id := range groupEChecks {
		if _, ok := out.results[id]; !ok {
			t.Errorf("no outcome for %s", id)
		}
	}

	return out
}

func (r groupERun) verdicts() map[check.ID]string {
	out := map[check.ID]string{}
	for _, id := range groupEChecks {
		res := r.results[id]
		v := res.Status.String()
		if res.Reason != check.SkipReasonNone {
			v += "/" + res.Reason.String()
		}
		out[id] = v
	}

	return out
}

func verdictsWith(base string, over map[check.ID]string) map[check.ID]string {
	out := map[check.ID]string{}
	for _, id := range groupEChecks {
		out[id] = base
	}
	for id, v := range over {
		out[id] = v
	}

	return out
}

type groupEWant struct {
	id     check.ID
	detail string
	long   string
}

func TestGroupEFromTheConfiguration(t *testing.T) {
	t.Parallel()

	push := app.ProfileInput{Profile: "default", Source: "push", Ref: "main"}
	tests := []struct {
		name     string
		why      string
		ci       string
		profile  app.ProfileInput
		verdicts map[check.ID]string
		want     []groupEWant
	}{
		{
			name: "rules exclusion with a variable",
			why:  "SPEC §5.7 job.excluded names the rule and the values it read; manual comes from rules:when, an own when: manual turned on_success by the rule is not manual",
			ci: "variables:\n" +
				"  DEPLOY_ENV: staging\n" +
				"build:\n" +
				"  script: make\n" +
				"  tags: [docker]\n" +
				"deploy:\n" +
				"  script: make deploy\n" +
				"  rules:\n" +
				"    - if: $DEPLOY_ENV == \"production\"\n" +
				"review:\n" +
				"  script: make review\n" +
				"  rules:\n" +
				"    - if: $CI_COMMIT_BRANCH == \"main\"\n" +
				"      when: manual\n" +
				"notes:\n" +
				"  script: make notes\n" +
				"  when: manual\n" +
				"  rules:\n" +
				"    - when: on_success\n",
			profile: push,
			verdicts: verdictsWith("pass", map[check.ID]string{
				check.JobTags:     "fail",
				check.JobManual:   "fail",
				check.JobExcluded: "fail",
			}),
			want: []groupEWant{
				{id: check.JobTags, detail: "1 job with tags, which are ignored locally: build"},
				{id: check.JobManual, detail: "1 manual job, run only with --manual: review"},
				{
					id:     check.JobExcluded,
					detail: "1 job excluded: deploy",
					long:   excludedHeader + "\ndeploy:\n  rule 1: if: $DEPLOY_ENV == \"production\" (false); $DEPLOY_ENV=\"staging\"\n  no rule matched",
				},
				{id: check.ArtPaths, detail: "no job declares artifact paths"},
				{id: check.CacheWritable, detail: filepath.Join("<root>", ".glci", "cache") + " is writable"},
			},
		},
		{
			name: "matrix instances",
			why:  "decision of the item, names are of the instance: one instance of a matrix job is excluded and the other holds the resource group",
			ci: "deploy:\n" +
				"  script: make deploy\n" +
				"  resource_group: production\n" +
				"  parallel:\n" +
				"    matrix:\n" +
				"      - REGION: [eu, us]\n" +
				"  rules:\n" +
				"    - if: $REGION == \"eu\"\n",
			profile: push,
			verdicts: verdictsWith("pass", map[check.ID]string{
				check.JobExcluded:    "fail",
				check.ResConcurrency: "fail",
			}),
			want: []groupEWant{
				{
					id:     check.JobExcluded,
					detail: "1 job excluded: deploy: [us]",
					long:   excludedHeader + "\ndeploy: [us]:\n  rule 1: if: $REGION == \"eu\" (false); $REGION=\"us\"\n  no rule matched",
				},
				{
					id:     check.ResConcurrency,
					detail: "1 resource group serializing jobs: production",
					long:   "A resource_group lets one job at a time hold it, in this pipeline and across pipelines. Group and jobs:\nproduction: deploy: [eu]",
				},
			},
		},
		{
			name: "workflow creates no pipeline",
			why:  "decision of the item, Created false skips the profile checks naming workflow:rules; the checks of the configuration still run",
			ci: "workflow:\n" +
				"  rules:\n" +
				"    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n" +
				"build:\n" +
				"  script: make\n" +
				"  tags: [docker]\n" +
				"  artifacts:\n" +
				"    paths: [../outside]\n",
			profile: push,
			verdicts: verdictsWith("skip/not_applicable", map[check.ID]string{
				check.JobUnsupported: "pass",
				check.ArtPaths:       "fail",
				check.CacheWritable:  "pass",
				check.PipeEmpty:      "fail",
			}),
			want: []groupEWant{
				{id: check.JobTags, detail: "workflow:rules create no pipeline in this profile, so it has no jobs"},
				{id: check.JobExcluded, detail: "workflow:rules create no pipeline in this profile, so it has no jobs"},
				{
					id:     check.PipeEmpty,
					detail: "workflow:rules create no pipeline in this profile",
					long:   "The pipeline did not run. Review the workflow:rules configuration for the pipeline",
				},
			},
		},
		{
			name: "workflow lets the pipeline through",
			why:  "control of the row above: the same configuration under schedule runs the profile checks",
			ci: "workflow:\n" +
				"  rules:\n" +
				"    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n" +
				"build:\n" +
				"  script: make\n" +
				"  tags: [docker]\n" +
				"  artifacts:\n" +
				"    paths: [../outside]\n",
			profile: app.ProfileInput{Profile: "default", Source: "schedule", Ref: "main"},
			verdicts: verdictsWith("pass", map[check.ID]string{
				check.JobTags:  "fail",
				check.ArtPaths: "fail",
			}),
			want: []groupEWant{
				{id: check.JobTags, detail: "1 job with tags, which are ignored locally: build"},
				{id: check.JobExcluded, detail: "no job of the profile is excluded"},
				{id: check.PipeEmpty, detail: "the pipeline is created with 1 job"},
			},
		},
		{
			name: "needs on a job excluded by rules",
			why:  "SPEC §5.7 job.needs.excluded carries the verdict of phase 12; the configuration is the oracle case neg.needs-excluded",
			ci: "build:\n" +
				"  stage: build\n" +
				"  script: make\n" +
				"  rules:\n" +
				"    - if: $CI_COMMIT_BRANCH == \"branch-that-never-exists\"\n" +
				"test:\n" +
				"  stage: test\n" +
				"  needs: [build]\n" +
				"  script: make test\n",
			profile: push,
			verdicts: verdictsWith("pass", map[check.ID]string{
				check.JobExcluded:      "fail",
				check.JobNeedsExcluded: "fail",
			}),
			want: []groupEWant{
				{
					id: check.JobNeedsExcluded,
					detail: ".gitlab-ci.yml:6:1: 'test' job needs 'build' job, but 'build' does not exist in the pipeline." +
						" This might be because of the only, except, or rules keywords." +
						" To need a job that sometimes does not exist in the pipeline, use needs:optional.",
				},
				{id: check.PipeEmpty, detail: "the pipeline is created with 1 job"},
			},
		},
		{
			name: "optional need on a job excluded by rules",
			why:  "control of the row above: needs:optional lets the pipeline be created",
			ci: "build:\n" +
				"  stage: build\n" +
				"  script: make\n" +
				"  rules:\n" +
				"    - if: $CI_COMMIT_BRANCH == \"branch-that-never-exists\"\n" +
				"test:\n" +
				"  stage: test\n" +
				"  needs: [{job: build, optional: true}]\n" +
				"  script: make test\n",
			profile: push,
			verdicts: verdictsWith("pass", map[check.ID]string{
				check.JobExcluded: "fail",
			}),
			want: []groupEWant{
				{id: check.JobNeedsExcluded, detail: "no job needs a job excluded by rules in this profile"},
			},
		},
		{
			name: "rules exclude every job",
			why:  "SPEC §4.3: workflow lets the pipeline through, rules cut every job, so GitLab creates no pipeline",
			ci: "build:\n" +
				"  script: make\n" +
				"  rules:\n" +
				"    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n",
			profile: push,
			verdicts: verdictsWith("pass", map[check.ID]string{
				check.JobExcluded: "fail",
				check.PipeEmpty:   "fail",
			}),
			want: []groupEWant{
				{id: check.PipeEmpty, detail: "every job is excluded by rules in this profile"},
			},
		},
		{
			name: "only and except",
			why:  "SPEC §5.7 job.excluded for only/except: the refs that did not match, the default only, the except variables that held",
			ci: "variables:\n" +
				"  SKIP_DOCS: \"1\"\n" +
				"nightly:\n" +
				"  script: make nightly\n" +
				"  only: [schedules]\n" +
				"docs:\n" +
				"  script: make docs\n" +
				"  except:\n" +
				"    variables:\n" +
				"      - $SKIP_DOCS == \"1\"\n" +
				"build:\n" +
				"  script: make\n",
			profile: push,
			verdicts: verdictsWith("pass", map[check.ID]string{
				check.JobExcluded: "fail",
			}),
			want: []groupEWant{
				{
					id:     check.JobExcluded,
					detail: "2 jobs excluded: nightly, docs",
					long: excludedHeader +
						"\nnightly:\n  only:refs (false)" +
						"\ndocs:\n  only is not written, so it is the default: branches and tags\n  only:refs (true), matched branches\n  except:variables (true), matched $SKIP_DOCS == \"1\"; $SKIP_DOCS=\"1\"",
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			first := runGroupE(t, tc.ci, tc.profile)
			second := runGroupE(t, tc.ci, tc.profile)
			if diff := cmp.Diff(first.results, second.results); diff != "" {
				t.Errorf("two runs differ (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(tc.verdicts, first.verdicts()); diff != "" {
				t.Errorf("verdicts (-want +got):\n%s", diff)
			}
			for _, w := range tc.want {
				got := first.results[w.id]
				if got.Detail != w.detail {
					t.Errorf("%s: Detail = %q, want %q", w.id, got.Detail, w.detail)
				}
				if w.long != "" && got.Long != w.long {
					t.Errorf("%s: Long =\n%s\nwant\n%s", w.id, got.Long, w.long)
				}
			}
			if strings.Contains(tc.ci, "matrix:") {
				t.Log("instance names deploy: [eu] and deploy: [us] follow SPEC §13.3")
			}
			if t.Failed() {
				t.Logf("why: %s", tc.why)
			}
		})
	}
}

func TestGroupEMasksTheValuesOfAConditionVariable(t *testing.T) {
	t.Parallel()

	const marker = "tok-5e0b2d77"
	ci := "publish:\n" +
		"  script: make publish\n" +
		"  rules:\n" +
		"    - if: $DEPLOY_TOKEN == \"x\"\n"
	profile := app.ProfileInput{
		Profile: "default", Source: "push", Ref: "main",
		Variables: []vars.Var{{Name: "DEPLOY_TOKEN", Value: marker, Masked: true, Level: vars.LevelProfile}},
	}
	run := runGroupE(t, ci, profile)

	reached := false
	for _, rj := range run.input.Jobs {
		for _, ev := range rj.Decision.Evaluations {
			for _, v := range ev.Variables {
				if v.Name == "DEPLOY_TOKEN" && v.Defined && v.Masked {
					reached = true
				}
			}
		}
	}
	if !reached {
		t.Fatalf("no evaluation of publish reads DEPLOY_TOKEN defined and masked; the test would prove nothing")
	}

	want := excludedHeader + "\npublish:\n  rule 1: if: $DEPLOY_TOKEN == \"x\" (false); $DEPLOY_TOKEN=[MASKED]\n  no rule matched"
	if got := run.results[check.JobExcluded].Long; got != want {
		t.Errorf("%s: Long =\n%s\nwant\n%s", check.JobExcluded, got, want)
	}
	if all := fmt.Sprintf("%+v", run.results); strings.Contains(all, marker) {
		t.Errorf("the results hold the value of the masked variable:\n%s", all)
	}
}

func TestArtPathsOutsideAreNoDiagnosticOfLint(t *testing.T) {
	t.Parallel()

	ci := "build:\n" +
		"  script: make\n" +
		"  artifacts:\n" +
		"    paths:\n" +
		"      - ../outside\n" +
		"      - /tmp/absolute\n" +
		"      - dist/\n"
	root := writeRepo(t, map[string]string{".gitlab-ci.yml": ci})
	res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint returned an environment error: %v", err)
	}
	if !res.Diags.IsEmpty() || !res.Warnings.IsEmpty() {
		t.Errorf("lint reports %v and warns %v; the server takes such paths, only art.paths speaks of them", res.Diags, res.Warnings)
	}
	t.Log("the server does not refuse artifact paths outside the project: the decision of the item, ADR-0213")

	run := runGroupE(t, ci, app.ProfileInput{Profile: "default", Source: "push", Ref: "main"})
	got := run.results[check.ArtPaths]
	want := check.Result{
		Status: check.StatusFail,
		Detail: "2 artifact paths outside the working directory: build: ../outside, build: /tmp/absolute",
		Long:   "The runner refuses an artifact path that is not a subpath of the project directory, and uploads nothing for it. Job and path:\nbuild: ../outside\nbuild: /tmp/absolute (absolute)",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s (-want +got):\n%s", check.ArtPaths, diff)
	}
}

func TestCacheWritableProbesTheProjectEvenWithGLCICacheDir(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	elsewhere := testfs.TempDir(t)
	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupRunnable}})

	for _, offline := range []bool{false, true} {
		env := app.NewCheckEnvFor(config.Checks{}, offline, app.CheckInputs{Root: root, NoGit: true, Environ: []string{"GLCI_CACHE_DIR=" + elsewhere}})
		outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{})
		if err != nil {
			t.Fatalf("check.Run = %v", err)
		}
		dir := filepath.Join(root, ".glci", "cache")
		for _, o := range outcomes {
			if o.Spec.ID != check.CacheWritable {
				continue
			}
			want := check.Result{Status: check.StatusPass, Detail: dir + " is writable"}
			got := o.Result
			got.Duration = 0
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("offline %t: %s (-want +got):\n%s", offline, check.CacheWritable, diff)
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("offline %t: the probe left no %s: %v", offline, dir, err)
		}
		if len(entries) != 0 {
			t.Errorf("offline %t: %s holds %d entries after the probe, want none", offline, dir, len(entries))
		}
		if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
			t.Errorf("offline %t: GLCI_CACHE_DIR %s holds %d entries, want none: the job cache does not move", offline, elsewhere, len(entries))
		}
	}
}
