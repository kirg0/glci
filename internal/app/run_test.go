package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const runCasesFile = "../../testdata/run/cases.yaml"

type runCase struct {
	Name   string   `yaml:"name"`
	Why    string   `yaml:"why"`
	Src    string   `yaml:"src"`
	Names  []string `yaml:"names"`
	Fail   []string `yaml:"fail"`
	Env    string   `yaml:"env"`
	Ran    []string `yaml:"ran"`
	Before []string `yaml:"before"`
	Err    string   `yaml:"err"`
	Failed int      `yaml:"failed"`
}

type fakeRunner struct {
	mu       sync.Mutex
	ran      []string
	fail     []string
	env      string
	inFlight int
	peak     int
	hold     func(name string)
}

func (f *fakeRunner) run(_ context.Context, job *model.ResolvedJob) error {
	f.mu.Lock()
	f.ran = append(f.ran, job.Name)
	f.inFlight++
	f.peak = max(f.peak, f.inFlight)
	f.mu.Unlock()

	if f.hold != nil {
		f.hold(job.Name)
	}

	f.mu.Lock()
	f.inFlight--
	f.mu.Unlock()

	switch {
	case f.env != "" && job.Name == f.env:
		return errors.New("zzz environment broke")
	case slices.Contains(f.fail, job.Name):
		return fmt.Errorf("exit 1: %w", exec.ErrJobFailed)
	}

	return nil
}

func (f *fakeRunner) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.ran)
}

func (f *fakeRunner) peakInFlight() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.peak
}

type runInput struct {
	files map[string]string
	ref   string
	flags app.CheckFlags
	rf    app.RunFlags
	names []string
	ctx   context.Context
}

func runApp(t *testing.T, in runInput, f *fakeRunner) (app.RunResult, *recorder, error) {
	t.Helper()

	if in.ref == "" {
		in.ref = "main"
	}
	if in.ctx == nil {
		in.ctx = context.Background()
	}
	in.rf.Runner = f.run
	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          writeRepo(t, in.files),
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: in.ref},
		NoGit:         true,
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
	}
	rec := &recorder{}
	res, err := app.Run(in.ctx, opts, in.flags, in.rf, in.names, unaskedMaster(t, opts), emitter(rec))

	return res, rec, err
}

func loadRunCases(t *testing.T) []runCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(runCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []runCase
	dec, err := yamlutil.Decode(runCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", runCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", runCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", runCasesFile)
	}
	seen := map[string]bool{}
	for i, row := range rows {
		if row.Name == "" || row.Src == "" || row.Why == "" {
			t.Fatalf("row %d: name, src and why are required", i+1)
		}
		if seen[row.Name] {
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func TestRunSelectsAndSchedules(t *testing.T) {
	t.Parallel()

	for _, tc := range loadRunCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{fail: tc.Fail, env: tc.Env}
			res, _, err := runApp(t, runInput{
				files: map[string]string{".gitlab-ci.yml": tc.Src},
				rf:    app.RunFlags{Concurrency: 1},
				names: tc.Names,
			}, f)

			got := f.calls()
			if diff := cmp.Diff(tc.Ran, got, cmpopts.SortSlices(func(a, b string) bool { return a < b }), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("jobs the runner was called for (-want +got), %s:\n%s", tc.Why, diff)
			}
			for _, pair := range tc.Before {
				first, second, ok := strings.Cut(pair, "<")
				i, j := slices.Index(got, first), slices.Index(got, second)
				if !ok || i < 0 || j < 0 || i > j {
					t.Errorf("order %q does not hold in %q, %s", pair, got, tc.Why)
				}
			}
			switch {
			case tc.Err == "" && err != nil:
				t.Errorf("err = %v, want nil, %s", err, tc.Why)
			case tc.Err != "" && (err == nil || err.Error() != tc.Err):
				t.Errorf("err = %v, want %q, %s", err, tc.Err, tc.Why)
			}
			if res.FailedJobs != tc.Failed {
				t.Errorf("FailedJobs = %d, want %d, %s", res.FailedJobs, tc.Failed, tc.Why)
			}
		})
	}
}

const runnableConfig = "stages: [one]\na:\n  stage: one\n  script: [x]\nb:\n  stage: one\n  script: [x]\n"

func TestRunGateStartsNothing(t *testing.T) {
	t.Parallel()

	const bom = "\xEF\xBB\xBF"
	const onMain = "job:\n  script: [x]\n  rules:\n    - if: $CI_COMMIT_BRANCH == \"main\"\n"
	tests := []struct {
		name    string
		blocked runInput
		control runInput
		why     string
	}{
		{
			name:    "a configuration that does not parse",
			blocked: runInput{files: map[string]string{".gitlab-ci.yml": "a: [\n"}},
			control: runInput{files: map[string]string{".gitlab-ci.yml": runnableConfig}},
			why:     "SPEC §4.3: an error of the resolve stops the command before any job",
		},
		{
			name:    "a warning at --fail-on warn",
			blocked: runInput{files: map[string]string{".gitlab-ci.yml": bom + runnableConfig}, flags: app.CheckFlags{FailOn: config.FailOnWarn}},
			control: runInput{files: map[string]string{".gitlab-ci.yml": bom + runnableConfig}},
			why:     "a crossed --fail-on threshold gates the run; cfg.bom is a warning",
		},
		{
			name:    "a pipeline no rule lets in",
			blocked: runInput{files: map[string]string{".gitlab-ci.yml": onMain}, ref: "other"},
			control: runInput{files: map[string]string{".gitlab-ci.yml": onMain}},
			why:     "pipe.empty gates the run",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			control := &fakeRunner{}
			if _, _, err := runApp(t, tc.control, control); err != nil {
				t.Fatalf("control run: err = %v", err)
			}
			if len(control.calls()) == 0 {
				t.Fatalf("control run started no job, so the gate below proves nothing")
			}

			blocked := &fakeRunner{}
			res, _, _ := runApp(t, tc.blocked, blocked)
			if got := blocked.calls(); len(got) != 0 {
				t.Errorf("runner called for %q, want no call, %s", got, tc.why)
			}
			if res.FailedJobs != 0 {
				t.Errorf("FailedJobs = %d, want 0", res.FailedJobs)
			}
		})
	}
}

func TestRunEventsEndAtChecksFinishedWithTheErrorAfterIt(t *testing.T) {
	t.Parallel()

	collapse := func(types []events.Type) []events.Type {
		var out []events.Type
		for _, ty := range types {
			if ty == events.TypeCheckStarted || len(out) > 0 && out[len(out)-1] == ty && ty == events.TypeCheckResult {
				continue
			}
			out = append(out, ty)
		}

		return out
	}
	head := []events.Type{events.TypeRunStarted, events.TypePipelineResolved, events.TypeChecksPlanned, events.TypeCheckResult, events.TypeChecksFinished}
	files := map[string]string{".gitlab-ci.yml": runnableConfig}

	_, control, _ := runApp(t, runInput{files: files}, &fakeRunner{})
	if diff := cmp.Diff(append(slices.Clone(head), events.TypeJobsSelected), collapse(control.types())); diff != "" {
		t.Errorf("events of a run that starts jobs (-want +got):\n%s", diff)
	}

	_, rec, err := runApp(t, runInput{files: files, names: []string{"nosuch"}}, &fakeRunner{})
	if err == nil {
		t.Fatal("err = nil, want the missing name")
	}
	if diff := cmp.Diff(append(slices.Clone(head), events.TypeError), collapse(rec.types())); diff != "" {
		t.Errorf("events of a run with a missing name (-want +got):\n%s", diff)
	}
	last := rec.got[len(rec.got)-1]
	if e, ok := last.Data.(events.Error); !ok || e.Message != `job "nosuch" is not in the pipeline` {
		t.Errorf("last event data = %#v, want the error naming the job", last.Data)
	}
}

func TestRunEnvironmentErrorEmitsOneErrorEvent(t *testing.T) {
	t.Parallel()

	src := "stages: [one, two]\ne:\n  stage: one\n  script: [x]\nx:\n  stage: two\n  script: [x]\n"
	_, rec, err := runApp(t, runInput{files: map[string]string{".gitlab-ci.yml": src}, rf: app.RunFlags{Concurrency: 1}}, &fakeRunner{env: "e"})
	if err == nil {
		t.Fatal("err = nil, want the environment error")
	}
	var messages []string
	for _, ev := range rec.got {
		if e, ok := ev.Data.(events.Error); ok && ev.Type == events.TypeError {
			messages = append(messages, e.Message)
		}
	}
	if diff := cmp.Diff([]string{`job "e": zzz environment broke`}, messages); diff != "" {
		t.Errorf("error events (-want +got):\n%s", diff)
	}
}

func TestRunConcurrencyLadder(t *testing.T) {
	t.Parallel()

	barrier := func() func(string) {
		var mu sync.Mutex
		arrived := 0

		return func(string) {
			mu.Lock()
			arrived++
			mu.Unlock()
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				mu.Lock()
				n := arrived
				mu.Unlock()
				if n >= 2 {
					return
				}
				time.Sleep(time.Millisecond)
			}
		}
	}
	pause := func(string) { time.Sleep(20 * time.Millisecond) }
	files := map[string]string{".gitlab-ci.yml": runnableConfig}
	withConfig := map[string]string{".gitlab-ci.yml": runnableConfig, ".glci/config.yml": "runtime:\n  concurrency: 1\n"}

	tests := []struct {
		name  string
		files map[string]string
		flag  int
		hold  func() func(string)
		peak  int
	}{
		{name: "the flag opens two workers", files: files, flag: 2, hold: barrier, peak: 2},
		{name: "one worker never overlaps", files: files, flag: 1, hold: func() func(string) { return pause }, peak: 1},
		{name: "runtime.concurrency of config.yml is used without the flag", files: withConfig, hold: func() func(string) { return pause }, peak: 1},
		{name: "the flag outranks config.yml", files: withConfig, flag: 2, hold: barrier, peak: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{hold: tc.hold()}
			if _, _, err := runApp(t, runInput{files: tc.files, rf: app.RunFlags{Concurrency: tc.flag}}, f); err != nil {
				t.Fatalf("err = %v", err)
			}
			if got := len(f.calls()); got != 2 {
				t.Errorf("runner called %d times, want 2", got)
			}
			if got := f.peakInFlight(); got != tc.peak {
				t.Errorf("peak of jobs in flight = %d, want %d", got, tc.peak)
			}
		})
	}
}

func TestRunNoDelayStartsADelayedJobAtOnce(t *testing.T) {
	t.Parallel()

	src := "delayed:\n  script: [x]\n  when: delayed\n  start_in: 1 hour\n"
	files := map[string]string{".gitlab-ci.yml": src}

	waiting := &fakeRunner{}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, _, _ = runApp(t, runInput{files: files, ctx: ctx}, waiting)
	if got := waiting.calls(); len(got) != 0 {
		t.Fatalf("control run started %q within 300ms of a one hour start_in, so the run below proves nothing", got)
	}

	started := &fakeRunner{}
	if _, _, err := runApp(t, runInput{files: files, rf: app.RunFlags{NoDelay: true}}, started); err != nil {
		t.Fatalf("err = %v", err)
	}
	if diff := cmp.Diff([]string{"delayed"}, started.calls()); diff != "" {
		t.Errorf("jobs started under NoDelay (-want +got):\n%s", diff)
	}
}

func TestRunResourceGroupNameExpandsPerJob(t *testing.T) {
	t.Parallel()

	const same = "stages: [one]\na:\n  stage: one\n  resource_group: zzz-$CI_JOB_STAGE\n  script: [x]\nb:\n  stage: one\n  resource_group: zzz-$CI_JOB_STAGE\n  script: [x]\n"
	const sameByVariable = "stages: [one]\na:\n  stage: one\n  variables: {TARGET: eu}\n  resource_group: zzz-$TARGET\n  script: [x]\nb:\n  stage: one\n  variables: {TARGET: eu}\n  resource_group: zzz-$TARGET\n  script: [x]\n"
	const different = "stages: [one]\na:\n  stage: one\n  variables: {TARGET: eu}\n  resource_group: zzz-$TARGET\n  script: [x]\nb:\n  stage: one\n  variables: {TARGET: us}\n  resource_group: zzz-$TARGET\n  script: [x]\n"
	const jobID = "stages: [one]\na:\n  stage: one\n  resource_group: x-$CI_JOB_ID\n  script: [x]\nb:\n  stage: one\n  resource_group: x-$CI_JOB_ID\n  script: [x]\n"
	const pipelineID = "stages: [one]\na:\n  stage: one\n  resource_group: $CI_PIPELINE_ID\n  script: [x]\nb:\n  stage: one\n  resource_group: $CI_PIPELINE_ID\n  script: [x]\n"
	const nodeIndex = "stages: [one]\na:\n  stage: one\n  parallel: 2\n  resource_group: x-$CI_NODE_INDEX\n  script: [x]\n"
	const undefined = "stages: [one]\na:\n  stage: one\n  resource_group: $ZZZ_UNDEFINED\n  script: [x]\nb:\n  stage: one\n  resource_group: $ZZZ_UNDEFINED\n  script: [x]\n"

	tests := []struct {
		name string
		src  string
		peak int
		why  string
		jobs []string
	}{
		{name: "same name from the stage", src: same, peak: 1, why: "both names expand to zzz-one"},
		{name: "same name from a job variable", src: sameByVariable, peak: 1, why: "both names expand to zzz-eu"},
		{name: "names differ after expansion", src: different, peak: 2, why: "zzz-eu and zzz-us are two groups"},
		{name: "undefined variable takes no lock", src: undefined, peak: 2, why: "an empty name is no group"},
		{name: "job id is absent so names coincide", src: jobID, peak: 1, why: "both names expand to x-"},
		{name: "pipeline id alone takes no lock", src: pipelineID, peak: 2, why: "the name expands to empty"},
		{name: "parallel instances take their own group", src: nodeIndex, peak: 2, jobs: []string{"a 1/2", "a 2/2"}, why: "x-1 and x-2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var f *fakeRunner
			if tc.peak == 2 {
				arrived := make(chan struct{})
				var n atomic.Int64
				f = &fakeRunner{hold: func(name string) {
					if n.Add(1) == 2 {
						close(arrived)
					}
					select {
					case <-arrived:
					case <-time.After(10 * time.Second):
						t.Errorf("job %s ran alone: the second job never started beside it", name)
					}
				}}
			} else {
				f = &fakeRunner{hold: func(string) { time.Sleep(50 * time.Millisecond) }}
			}
			files := map[string]string{".gitlab-ci.yml": tc.src}
			if _, _, err := runApp(t, runInput{files: files, rf: app.RunFlags{Concurrency: 2}}, f); err != nil {
				t.Fatalf("err = %v", err)
			}
			want := tc.jobs
			if want == nil {
				want = []string{"a", "b"}
			}
			if diff := cmp.Diff(want, slices.Sorted(slices.Values(f.calls()))); diff != "" {
				t.Errorf("jobs run (-want +got):\n%s", diff)
			}
			if got := f.peakInFlight(); got != tc.peak {
				t.Errorf("peak of jobs in flight = %d, want %d (%s)", got, tc.peak, tc.why)
			}
		})
	}
}

func TestRunNamesTheSelectedJobs(t *testing.T) {
	t.Parallel()

	const src = "stages: [one, two]\n" +
		"a:\n  stage: one\n  script: [x]\n" +
		"b:\n  stage: two\n  script: [x]\n  needs: [a]\n" +
		"c:\n  stage: two\n  script: [x]\n  when: manual\n" +
		"d:\n  stage: two\n  script: [x]\n  rules: [{if: $ZZZ}]\n"
	a, b := events.SelectedJob{Name: "a", Stage: "one"}, events.SelectedJob{Name: "b", Stage: "two"}
	waiting, played := events.SelectedJob{Name: "c", Stage: "two", AwaitsManual: true}, events.SelectedJob{Name: "c", Stage: "two"}

	tests := []struct {
		name   string
		config string
		rf     app.RunFlags
		names  []string
		want   []events.SelectedJob
		failed bool
	}{
		{name: "the whole pipeline", want: []events.SelectedJob{a, b, waiting}},
		{name: "a job with what it needs", names: []string{"b"}, want: []events.SelectedJob{a, b}},
		{name: "--no-needs", names: []string{"b"}, rf: app.RunFlags{NoNeeds: true}, want: []events.SelectedJob{b}},
		{name: "--stage", rf: app.RunFlags{Stage: "one"}, want: []events.SelectedJob{a}},
		{name: "--manual", rf: app.RunFlags{Manual: []string{"c"}}, want: []events.SelectedJob{a, b, played}},
		{name: "R on a manual job plays it", rf: app.RunFlags{PlayNamed: true}, names: []string{"c"}, want: []events.SelectedJob{a, played}},
		{name: "the same name without R waits", names: []string{"c"}, want: []events.SelectedJob{a, waiting}},
		{name: "R on a job that is not manual", rf: app.RunFlags{PlayNamed: true}, names: []string{"b"}, want: []events.SelectedJob{a, b}},
		{name: "R plays only the named job", rf: app.RunFlags{PlayNamed: true}, want: []events.SelectedJob{a, b, waiting}},
		{name: "manual of the profile", config: "version: 1\nprofiles:\n  default:\n    manual: [c]\n", want: []events.SelectedJob{a, b, played}},
		{name: "a missing job", names: []string{"zzz"}, failed: true},
		{name: "--manual of a job that is not manual", rf: app.RunFlags{Manual: []string{"a"}}, failed: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": src}
			if tc.config != "" {
				files[".glci/config.yml"] = tc.config
			}
			_, rec, err := runApp(t, runInput{files: files, rf: tc.rf, names: tc.names}, &fakeRunner{})
			if (err != nil) != tc.failed {
				t.Fatalf("Run = %v, want failure %t", err, tc.failed)
			}
			at := slices.IndexFunc(rec.got, func(ev events.Event) bool { return ev.Type == events.TypeJobsSelected })
			if tc.failed {
				if at >= 0 {
					t.Errorf("a failed selection emitted %+v", rec.got[at].Data)
				}

				return
			}
			if at < 1 || rec.got[at-1].Type != events.TypeChecksFinished {
				t.Fatalf("jobs_selected is event %d, want it right after checks_finished", at)
			}
			if diff := cmp.Diff(events.JobsSelected{Jobs: tc.want}, rec.got[at].Data); diff != "" {
				t.Errorf("jobs_selected (-want +got):\n%s", diff)
			}
		})
	}
}

func TestListTellsStageOrderFromNeeds(t *testing.T) {
	t.Parallel()

	const src = "stages: [one, two]\n" +
		"plain:\n  stage: one\n  script: [x]\n" +
		"empty:\n  stage: two\n  script: [x]\n  needs: []\n" +
		"needs:\n  stage: two\n  script: [x]\n  needs: [plain]\n" +
		"from rules:\n  stage: two\n  script: [x]\n  rules: [{when: always, needs: [plain]}]\n" +
		"bridge:\n  stage: two\n  trigger: zzz/child\n" +
		"bridge empty:\n  stage: two\n  trigger: zzz/child\n  needs: []\n" +
		"bridge upstream:\n  stage: two\n  trigger: zzz/child\n  needs: [{pipeline: zzz/upstream}]\n" +
		"bridge upstream beside job:\n  stage: two\n  trigger: zzz/child\n  needs: [{pipeline: zzz/upstream}, {job: plain}]\n" +
		"hash:\n  stage: two\n  script: [x]\n  needs: {job: plain}\n" +
		"bridge hash:\n  stage: two\n  trigger: zzz/child\n  needs: {job: plain}\n" +
		"bridge hash upstream:\n  stage: two\n  trigger: zzz/child\n  needs: {pipeline: zzz/upstream}\n" +
		"rule hash:\n  stage: two\n  script: [x]\n  rules: [{when: always, needs: {job: plain}}]\n"
	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          writeRepo(t, map[string]string{".gitlab-ci.yml": src}),
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		NoGit:         true,
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
	}
	res, err := app.List(t.Context(), opts, emitter(&recorder{}))
	if err != nil || res.Resolved == nil {
		t.Fatalf("List = %v, diagnostics %v", err, res.Diags)
	}
	got := map[string]string{}
	for _, job := range res.Resolved.Jobs {
		got[job.Name] = job.SchedulingType
	}
	want := map[string]string{
		"plain": "stage", "empty": "dag", "needs": "dag", "from rules": "dag",
		"bridge": "stage", "bridge empty": "dag", "bridge upstream": "stage",
		"bridge upstream beside job": "stage", "hash": "dag", "bridge hash": "dag", "bridge hash upstream": "stage", "rule hash": "dag",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("scheduling_type (-want +got):\n%s", diff)
	}
}

func TestRunPlayNamedStartsTheManualInstanceAlone(t *testing.T) {
	t.Parallel()

	const src = "m:\n  script: [x]\n  when: manual\n  parallel:\n    matrix:\n      - V: [x, y]\n"
	tests := []struct {
		name   string
		job    string
		awaits map[string]bool
		ran    []string
	}{
		{"one instance", "m: [x]", map[string]bool{"m: [x]": false}, []string{"m: [x]"}},
		{"the whole matrix", "m", map[string]bool{"m: [x]": false, "m: [y]": false}, []string{"m: [x]", "m: [y]"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{}
			_, rec, err := runApp(t, runInput{files: map[string]string{".gitlab-ci.yml": src}, rf: app.RunFlags{PlayNamed: true, Concurrency: 1}, names: []string{tc.job}}, f)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			awaits := map[string]bool{}
			for _, ev := range rec.got {
				if s, ok := ev.Data.(events.JobsSelected); ok {
					for _, j := range s.Jobs {
						awaits[j.Name] = j.AwaitsManual
					}
				}
			}
			if diff := cmp.Diff(tc.awaits, awaits); diff != "" {
				t.Errorf("awaits_manual of the selected jobs (-want +got):\n%s", diff)
			}
			ran := f.calls()
			slices.Sort(ran)
			if diff := cmp.Diff(tc.ran, ran); diff != "" {
				t.Errorf("jobs run (-want +got):\n%s", diff)
			}
		})
	}
}
