package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/transfer"
	"github.com/kirg0/glci/internal/vars"
)

const dotenvMarker = "zzz-dotenv-marker-7731"

var gitlabDotenvLimits = transfer.DotenvLimits{Variables: 20, Size: 5120}

type dotenvProbe struct {
	mu      sync.Mutex
	env     map[string][]string
	created []string
	write   map[string]string
	codes   map[string]int
}

func newDotenvProbe(write map[string]string) *dotenvProbe {
	return &dotenvProbe{env: map[string][]string{}, write: write, codes: map[string]int{}}
}

func (p *dotenvProbe) open(string, []string) (jobRuntime, error) { return p, nil }

func (p *dotenvProbe) CreateJob(_ context.Context, c jobContainerRun) (jobSession, error) {
	p.mu.Lock()
	p.env[c.Job] = slices.Clone(c.Spec.Env)
	p.created = append(p.created, c.Job)
	code := p.codes[c.Job]
	content, writes := p.write[c.Job]
	p.mu.Unlock()
	if writes {
		if err := os.WriteFile(filepath.Join(c.Workspace, "d.env"), []byte(content), 0o666); err != nil {
			return nil, err
		}
	}

	return &fakeSession{stdout: c.Stdout, stderr: c.Stderr, codes: map[exec.Phase]int{exec.PhaseScript: code}}, nil
}

func (p *dotenvProbe) Close() error { return nil }

func (p *dotenvProbe) value(job, name string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, kv := range p.env[job] {
		if k, v, _ := strings.Cut(kv, "="); k == name {
			return v, true
		}
	}

	return "", false
}

func dotenvContext(t *testing.T, src string, mode exec.WorkspaceMode) (jobRunContext, []model.ResolvedJob) {
	t.Helper()

	jobs, g := resolvePipeline(t, src)
	ids := make(map[*model.ResolvedJob]int, len(jobs))
	for i := range jobs {
		ids[&jobs[i]] = i + 1
	}
	repo := testfs.TempDir(t)

	return jobRunContext{
		repo:       repo,
		buildsRoot: testfs.TempDir(t),
		pipeline:   4,
		mode:       mode,
		source:     exec.SourceWorktree,
		endpoint:   "tcp://zzz.invalid:1",
		output:     &syncBuffer{},
		tables:     jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}},
		ids:        ids,
		logs:       newJobLogs(repo, 4, jobs, ids),
		warn:       func(string) {},
		now:        func() time.Time { return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) },
		jobs:       jobs,
		graph:      g,
		dotenv:     gitlabDotenvLimits,
	}, jobs
}

func runDotenvJobs(t *testing.T, rc jobRunContext, jobs []model.ResolvedJob, probe *dotenvProbe, names ...string) {
	t.Helper()

	for _, name := range names {
		if err := runJob(t.Context(), rc, &jobs[jobNamed(t, jobs, name)], probe.open); err != nil {
			t.Fatalf("job %s: err = %v, want nil", name, err)
		}
	}
}

func dotenvReportPath(rc jobRunContext, stem string) string {
	return filepath.Join(rc.repo, ".glci", "artifacts", "4", stem+".dotenv.json")
}

const dotenvIsolation = `stages: [one, two]
variables:
  GIT_STRATEGY: none
default:
  image: zzz/img:1
a:
  stage: one
  script: [x]
  artifacts:
    reports:
      dotenv: d.env
b:
  stage: two
  script: [x]
c:
  stage: two
  dependencies: []
  script: [x]
d:
  stage: two
  needs: [{job: a, artifacts: false}]
  script: [x]
e:
  stage: two
  needs: [a]
  script: [x]
`

func TestDotenvReachesOnlyTheJobsThatReceiveArtifacts(t *testing.T) {
	t.Parallel()

	write := map[string]string{"a": "ZZZ_FROM_A=" + dotenvMarker + "\n"}
	modes := []struct {
		name string
		mode exec.WorkspaceMode
	}{{"isolated", exec.WorkspaceIsolated}, {"shared", exec.WorkspaceShared}}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()

			rc, jobs := dotenvContext(t, dotenvIsolation, m.mode)
			probe := newDotenvProbe(write)
			runDotenvJobs(t, rc, jobs, probe, "a", "b", "c", "d", "e")

			if _, err := os.Stat(dotenvReportPath(rc, "a")); err != nil {
				t.Fatalf("the producer left no dotenv report, so the consumers prove nothing: %v", err)
			}
			want := map[string]bool{"a": false, "b": true, "c": false, "d": false, "e": true}
			got := map[string]bool{}
			for _, name := range []string{"a", "b", "c", "d", "e"} {
				v, ok := probe.value(name, "ZZZ_FROM_A")
				if ok && v != dotenvMarker {
					t.Errorf("job %s: ZZZ_FROM_A = %q, want %q", name, v, dotenvMarker)
				}
				got[name] = ok
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("job sees the dotenv variable of a (-want +got): b is the control, c has dependencies: [], d needs a without artifacts, e needs a (ADR-0330):\n%s", diff)
			}
		})
	}

	t.Run("without dependencies of c, c sees it", func(t *testing.T) {
		t.Parallel()

		src := strings.Replace(dotenvIsolation, "  dependencies: []\n", "", 1)
		if src == dotenvIsolation {
			t.Fatal("the fixture carries no dependencies: [] to remove")
		}
		rc, jobs := dotenvContext(t, src, exec.WorkspaceIsolated)
		probe := newDotenvProbe(write)
		runDotenvJobs(t, rc, jobs, probe, "a", "c")

		if v, ok := probe.value("c", "ZZZ_FROM_A"); !ok || v != dotenvMarker {
			t.Errorf("c without dependencies: [] sees ZZZ_FROM_A = %q, %t; want the marker, or the isolation above is not caused by dependencies: []", v, ok)
		}
	})
}

func TestDotenvSourcesFollowTheOrderOfThePipeline(t *testing.T) {
	t.Parallel()

	pipeline := func(first, second string) string {
		return `stages: [produce, consume]
variables:
  GIT_STRATEGY: none
default:
  image: zzz/img:1
` + first + `:
  stage: produce
  script: [x]
  artifacts:
    reports:
      dotenv: d.env
` + second + `:
  stage: produce
  script: [x]
  artifacts:
    reports:
      dotenv: d.env
consumer:
  stage: consume
  script: [x]
`
	}
	tests := []struct {
		name  string
		first string
		runs  []string
		want  string
	}{
		{"c1-order-ab", "a", []string{"a", "b"}, "from_b"},
		{"c2-order-ba", "b", []string{"b", "a"}, "from_a"},
		{"c3-ab-a-slow", "a", []string{"b", "a"}, "from_b"},
		{"c4-ab-b-slow", "a", []string{"a", "b"}, "from_b"},
		{"c5-ba-a-slow", "b", []string{"b", "a"}, "from_a"},
		{"c6-ba-b-slow", "b", []string{"a", "b"}, "from_a"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			second := map[string]string{"a": "b", "b": "a"}[tc.first]
			rc, jobs := dotenvContext(t, pipeline(tc.first, second), exec.WorkspaceShared)
			probe := newDotenvProbe(map[string]string{"a": "K=from_a\n", "b": "K=from_b\n"})
			runDotenvJobs(t, rc, jobs, probe, append(slices.Clone(tc.runs), "consumer")...)

			if got, _ := probe.value("consumer", "K"); got != tc.want {
				t.Errorf("K = %q, want %q: the later job of the pipeline wins whichever finished last", got, tc.want)
			}
			for _, name := range tc.runs {
				if _, err := os.Stat(dotenvReportPath(rc, name)); err != nil {
					t.Errorf("job %s left no report, so the winner proves nothing: %v", name, err)
				}
			}
		})
	}
}

func dotenvArtifacts(paths ...string) *model.Artifacts {
	return &model.Artifacts{Paths: paths, Reports: &model.ArtifactReports{Dotenv: []string{"d.env"}}}
}

func TestRunJobSavesTheDotenvReportByVerdict(t *testing.T) {
	t.Parallel()

	block := func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} }
	cancelSoon := func(t *testing.T) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(40*time.Millisecond, cancel)

		return ctx, cancel
	}
	tests := []struct {
		name    string
		when    string
		script  int
		session func(*fakeSession)
		timeout time.Duration
		ctx     func(*testing.T) (context.Context, context.CancelFunc)
		want    bool
		wantErr bool
		why     string
	}{
		{name: "success", want: true, why: "control: the report of a clean job"},
		{name: "e1-fail-no-when", script: 1, want: true, wantErr: true, why: "e1-fail-no-when: the consumer printed K=[written] though artifacts:when is not set"},
		{name: "e2-fail-when-always", when: "always", script: 1, want: true, wantErr: true, why: "e2-fail-when-always"},
		{name: "on_success after failure", when: "on_success", script: 1, want: true, wantErr: true, why: "the runner sends report artifacts with when: always, so artifacts:when does not gate them"},
		{name: "timed out", session: block, timeout: 40 * time.Millisecond, wantErr: true, why: "a timed-out job uploads nothing in GitLab Runner"},
		{name: "canceled", session: block, ctx: cancelSoon, wantErr: true, why: "a canceled run uploads nothing in GitLab Runner"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Artifacts = dotenvArtifacts()
					rj.Artifacts.When = tc.when
					rj.Timeout = tc.timeout
				},
				rc: func(rc *jobRunContext) {
					rc.dotenv = gitlabDotenvLimits
					if err := os.WriteFile(filepath.Join(rc.repo, "d.env"), []byte("K=written\n"), 0o666); err != nil {
						t.Fatal(err)
					}
				},
				session: func(s *fakeSession) {
					s.codes = map[exec.Phase]int{exec.PhaseScript: tc.script}
					if tc.session != nil {
						tc.session(s)
					}
				},
				ctx: tc.ctx,
			})
			if (got.err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want failure = %t (%s)", got.err, tc.wantErr, tc.why)
			}

			report := dotenvReportPath(got.rc, "build")
			data, err := os.ReadFile(report)
			switch {
			case tc.want && err != nil:
				t.Fatalf("no report at %s: %v (%s)", report, err, tc.why)
			case !tc.want && !errors.Is(err, fs.ErrNotExist):
				t.Fatalf("report at %s, want none (read error %v) (%s)", report, err, tc.why)
			}
			if tc.want {
				if want := `[{"key":"K","value":"written"}]` + "\n"; string(data) != want {
					t.Errorf("report = %q, want %q", data, want)
				}
			}
		})
	}
}

func TestRunJobWritesNoReportForNothingToReport(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files map[string]string
		warn  string
		why   string
	}{
		{"f-missing-file", nil, `job "build": missing.env: no matching files`, "f-missing-file: a warning and a successful job, the consumer printed K=[]"},
		{"empty file", map[string]string{"missing.env": ""}, "", "oracle_open: no variables, no report"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Artifacts = &model.Artifacts{Reports: &model.ArtifactReports{Dotenv: []string{"missing.env"}}}
				},
				rc: func(rc *jobRunContext) {
					rc.dotenv = gitlabDotenvLimits
					for name, data := range tc.files {
						if err := os.WriteFile(filepath.Join(rc.repo, name), []byte(data), 0o666); err != nil {
							t.Fatal(err)
						}
					}
					store := filepath.Join(rc.repo, ".glci", "artifacts", "4")
					if err := os.MkdirAll(store, 0o777); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(store, "build.dotenv.json"), []byte(`[{"key":"STALE","value":"1"}]`), 0o666); err != nil {
						t.Fatal(err)
					}
				},
			})
			if got.err != nil {
				t.Fatalf("err = %v, want nil (%s)", got.err, tc.why)
			}
			if tc.warn != "" && !slices.Contains(got.warns, tc.warn) {
				t.Errorf("warnings = %q, want %q (%s)", got.warns, tc.warn, tc.why)
			}
			if _, err := os.Stat(dotenvReportPath(got.rc, "build")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the report of an earlier run is still there (stat error %v): a run that reports nothing must not leave the old report to be read as its own", err)
			}
		})
	}
}

func TestRunJobFailsOnAnInvalidDotenvButKeepsTheArchive(t *testing.T) {
	t.Parallel()

	const invalid = "A=1\n\nB=2\n"
	tests := []struct {
		name     string
		script   int
		wantExit int
		why      string
	}{
		{"clean script", 0, 0, "h4-blank-line: the producer failed with script_failure at the upload"},
		{"failed script keeps its verdict", 1, 1, "the failure of the script is the job's verdict, the dotenv refusal only a warning beside it"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Artifacts = dotenvArtifacts("out")
					rj.Artifacts.When = "always"
				},
				rc: func(rc *jobRunContext) {
					rc.dotenv = gitlabDotenvLimits
					writeWorkspaceFile(t, rc.repo, "out/x.txt")
					if err := os.WriteFile(filepath.Join(rc.repo, "d.env"), []byte(invalid), 0o666); err != nil {
						t.Fatal(err)
					}
					store := filepath.Join(rc.repo, ".glci", "artifacts", "4")
					if err := os.MkdirAll(store, 0o777); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(store, "build.dotenv.json"), []byte(`[{"key":"STALE","value":"1"}]`), 0o666); err != nil {
						t.Fatal(err)
					}
				},
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: tc.script} },
			})

			jf, ok := errors.AsType[*exec.JobFailure](got.err)
			if !ok || jf.Reason != exec.ScriptFailure || jf.ExitCode != tc.wantExit {
				t.Fatalf("err = %v (%T), want *exec.JobFailure with script_failure and exit code %d (%s)", got.err, got.err, tc.wantExit, tc.why)
			}
			if !slices.Contains(got.warns, `job "build": d.env:2: invalid format`) {
				t.Errorf("warnings = %q, want the refusal of the dotenv", got.warns)
			}
			if _, err := os.Stat(dotenvReportPath(got.rc, "build")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a report exists after an invalid dotenv (stat error %v)", err)
			}
			archive := filepath.Join(got.rc.repo, ".glci", "artifacts", "4", "build.tar")
			if diff := cmp.Diff([]string{"out", "out/x.txt"}, archiveNames(t, archive)); diff != "" {
				t.Errorf("archive members (-want +got): the paths archive follows the verdict of the script, not the dotenv:\n%s", diff)
			}
		})
	}

	t.Run("script failed and the default when withholds the archive", func(t *testing.T) {
		t.Parallel()

		got := runFake(t, jobSetup{
			rj: func(rj *model.ResolvedJob) { rj.Artifacts = dotenvArtifacts("out") },
			rc: func(rc *jobRunContext) {
				rc.dotenv = gitlabDotenvLimits
				writeWorkspaceFile(t, rc.repo, "out/x.txt")
				if err := os.WriteFile(filepath.Join(rc.repo, "d.env"), []byte(invalid), 0o666); err != nil {
					t.Fatal(err)
				}
			},
			session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 1} },
		})
		if _, err := os.Stat(filepath.Join(got.rc.repo, ".glci", "artifacts", "4", "build.tar")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("archive after a failed script without when: always (stat error %v): the dotenv path must not change what paths does", err)
		}
	})
}

const dotenvTwoStages = `stages: [one, two]
variables:
  GIT_STRATEGY: none
default:
  image: zzz/img:1
producer:
  stage: one
  script: [x]
  artifacts:
    reports:
      dotenv: d.env
consumer:
  stage: two
  script: [x]
`

func TestConsumerWithAKeyTheShellCannotExportFailsBeforeAnyContainer(t *testing.T) {
	t.Parallel()

	const wantLine = "export: `1A': not a valid identifier"

	rc, jobs := dotenvContext(t, dotenvTwoStages, exec.WorkspaceShared)
	var warns []string
	rc.warn = func(msg string) { warns = append(warns, msg) }
	probe := newDotenvProbe(map[string]string{"producer": "1A=x\nOK=y\n"})
	runDotenvJobs(t, rc, jobs, probe, "producer")
	if _, err := os.Stat(dotenvReportPath(rc, "producer")); err != nil {
		t.Fatalf("b-digit: the producer is accepted by GitLab and must leave its report: %v", err)
	}

	err := runJob(t.Context(), rc, &jobs[jobNamed(t, jobs, "consumer")], probe.open)
	jf, ok := errors.AsType[*exec.JobFailure](err)
	if !ok || jf.Reason != exec.ScriptFailure {
		t.Fatalf("err = %v (%T), want *exec.JobFailure with script_failure (b-digit: the consumer failed with script_failure)", err, err)
	}
	if diff := cmp.Diff([]string{"producer"}, probe.created); diff != "" {
		t.Errorf("containers created (-want +got): the consumer fails before its container:\n%s", diff)
	}
	if !slices.Contains(warns, `job "consumer": `+wantLine) {
		t.Errorf("warnings = %q, want the line %q", warns, wantLine)
	}

	t.Run("control with an exportable key", func(t *testing.T) {
		t.Parallel()

		rc, jobs := dotenvContext(t, dotenvTwoStages, exec.WorkspaceShared)
		probe := newDotenvProbe(map[string]string{"producer": "OK=y\n"})
		runDotenvJobs(t, rc, jobs, probe, "producer", "consumer")
		if v, ok := probe.value("consumer", "OK"); !ok || v != "y" {
			t.Errorf("OK = %q, %t; want y: without the digit key the consumer runs", v, ok)
		}
	})
}

const dotenvLevels = `stages: [one, two]
variables:
  GIT_STRATEGY: none
default:
  image: zzz/img:1
producer:
  stage: one
  variables:
    OTHER: fromproducer
  script: [x]
  artifacts:
    reports:
      dotenv: d.env
consumer:
  stage: two
  variables:
    JOBVAR: job
    OTHER: fromconsumer
    S: job
  rules:
    - if: '$CI_COMMIT_BRANCH'
      variables:
        RULEVAR: rule
  script: [x]
`

func TestDotenvLevelAndExpansionInTheConsumer(t *testing.T) {
	t.Parallel()

	const written = "JOBVAR=dotenv\nRULEVAR=dotenv\nS=dotenv\nV=$OTHER\nW=${OTHER}\nU=$CI_JOB_NAME\nX=a$$b\n"
	run := func(t *testing.T, produce bool, cli []vars.Var) *dotenvProbe {
		rc, jobs := dotenvContext(t, dotenvLevels, exec.WorkspaceShared)
		rc.tables.cli = cli
		probe := newDotenvProbe(map[string]string{"producer": written})
		names := []string{"consumer"}
		if produce {
			names = []string{"producer", "consumer"}
		}
		runDotenvJobs(t, rc, jobs, probe, names...)

		return probe
	}

	tests := []struct {
		name    string
		produce bool
		cli     []vars.Var
		want    map[string]string
		why     string
	}{
		{
			name: "control without the producer", produce: false,
			want: map[string]string{"JOBVAR": "job", "RULEVAR": "rule", "S": "job", "OTHER": "fromconsumer"},
			why:  "the job variables and rules:variables are what the consumer states",
		},
		{
			name: "dotenv over job variables and rules:variables", produce: true,
			want: map[string]string{"JOBVAR": "dotenv", "RULEVAR": "dotenv", "S": "dotenv"},
			why:  "oracle_open: dotenv is level 6, above rules:variables and job variables of the YAML",
		},
		{
			name: "g-expand", produce: true,
			want: map[string]string{"OTHER": "fromconsumer", "V": "fromconsumer", "W": "fromconsumer", "U": "consumer", "X": "a$b"},
			why:  "g-expand: V, W and U are expanded where the consumer runs, $$ is one dollar sign",
		},
		{
			name: "var over dotenv", produce: true,
			cli:  []vars.Var{{Name: "S", Value: "cli", Level: vars.LevelCLI}},
			want: map[string]string{"S": "cli", "JOBVAR": "dotenv"},
			why:  "oracle_open: --var is the top of the precedence order",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			probe := run(t, tc.produce, tc.cli)
			got := map[string]string{}
			for name := range tc.want {
				if v, ok := probe.value("consumer", name); ok {
					got[name] = v
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("environment of the consumer (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestDotenvVariablesNameTheirSourceAndTheirProducer(t *testing.T) {
	t.Parallel()

	rc, jobs := dotenvContext(t, dotenvTwoStages, exec.WorkspaceShared)
	probe := newDotenvProbe(map[string]string{"producer": "K=v\nL=$OTHER\n"})
	runDotenvJobs(t, rc, jobs, probe, "producer")

	got, err := rc.dotenvOf(&jobs[jobNamed(t, jobs, "consumer")])
	if err != nil {
		t.Fatalf("dotenvOf: %v", err)
	}
	type shape struct {
		Name, Value, Origin string
		Level               vars.Level
		Source              vars.Source
		Raw                 bool
	}
	var gotShape []shape
	for _, v := range got {
		gotShape = append(gotShape, shape{v.Name, v.Value, v.Origin, v.Level, v.Source, v.Raw})
	}
	want := []shape{
		{"K", "v", "producer", vars.LevelDotenv, vars.SourceDotenv, false},
		{"L", "$OTHER", "producer", vars.LevelDotenv, vars.SourceDotenv, false},
	}
	if diff := cmp.Diff(want, gotShape); diff != "" {
		t.Errorf("dotenv variables of the consumer (-want +got):\n%s", diff)
	}
	if s := vars.SourceDotenv.String(); s != "dotenv report" {
		t.Errorf("SourceDotenv.String() = %q, want %q", s, "dotenv report")
	}

	producer, err := rc.dotenvOf(&jobs[jobNamed(t, jobs, "producer")])
	if err != nil || len(producer) != 0 {
		t.Errorf("the producer sees %v, %v of its own report; want nothing: no job of an earlier stage", producer, err)
	}
}

func TestDotenvLimitsOfConfigKeepAStatedZero(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		limits config.Limits
		want   transfer.DotenvLimits
	}{
		{"keys left out", config.Limits{}, gitlabDotenvLimits},
		{"zero stated", config.Limits{DotenvVariables: new(0), DotenvSize: new(int64(0))}, transfer.DotenvLimits{}},
		{"numbers stated", config.Limits{DotenvVariables: new(3), DotenvSize: new(int64(7))}, transfer.DotenvLimits{Variables: 3, Size: 7}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, dotenvLimits(tc.limits)); diff != "" {
				t.Errorf("dotenv limits (-want +got):\n%s", diff)
			}
		})
	}
}
