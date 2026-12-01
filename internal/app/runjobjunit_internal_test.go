package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/transfer"
	"github.com/kiril/glci/internal/vars"
)

const (
	junitOneFailure = `<testsuite><testcase classname="C" name="a"><failure message="m">t</failure></testcase></testsuite>`
	junitStale      = `{"cases":[{"classname":"C","name":"stale","status":"success"}]}` + "\n"
	junitTruncated  = "<testsuite><testcase"
	junitParseError = "JUnit XML parsing failed: XML syntax error on line 1: unexpected EOF"
)

func junitReportPath(rc jobRunContext, stem string) string {
	return filepath.Join(rc.repo, ".glci", "artifacts", "4", stem+".junit.json")
}

func junitArtifacts(when string, patterns ...string) *model.Artifacts {
	return &model.Artifacts{When: when, Reports: &model.ArtifactReports{JUnit: patterns}}
}

func writeRepoFile(t *testing.T, repo, name string, data []byte) {
	t.Helper()

	full := filepath.Join(repo, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o666); err != nil {
		t.Fatal(err)
	}
}

func seedStaleJUnit(t *testing.T, rc jobRunContext) {
	t.Helper()

	writeRepoFile(t, rc.repo, ".glci/artifacts/4/build.junit.json", []byte(junitStale))
}

func TestRunJobSavesTheJUnitReportByVerdict(t *testing.T) {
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
		{name: "failed without when", script: 1, want: true, wantErr: true, why: "ADR-0332 D1: the runner sends report artifacts with when: always"},
		{name: "failed with when always", when: "always", script: 1, want: true, wantErr: true, why: "ADR-0332 D1: any verdict but cancel and timeout"},
		{name: "failed with when on_success", when: "on_success", script: 1, want: true, wantErr: true, why: "ADR-0332 D1: artifacts:when does not gate report artifacts"},
		{name: "failed with when on_failure", when: "on_failure", script: 1, want: true, wantErr: true, why: "ADR-0332 D1: artifacts:when does not gate report artifacts"},
		{name: "timed out", session: block, timeout: 40 * time.Millisecond, wantErr: true, why: "ADR-0332 D1: a timed-out job uploads nothing"},
		{name: "canceled", session: block, ctx: cancelSoon, wantErr: true, why: "ADR-0332 D1: a canceled run uploads nothing"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reports := &junitReports{}
			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Artifacts = junitArtifacts(tc.when, "r.xml")
					rj.Timeout = tc.timeout
				},
				rc: func(rc *jobRunContext) {
					rc.junit = reports
					writeRepoFile(t, rc.repo, "r.xml", []byte(junitOneFailure))
					seedStaleJUnit(t, *rc)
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

			data, err := os.ReadFile(junitReportPath(got.rc, "build"))
			recorded, isRecorded := reports.byJob[got.rj]
			if !tc.want {
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
				if err == nil && string(data) != junitStale {
					t.Errorf("report = %q, want the earlier one untouched or none (%s)", data, tc.why)
				}
				if isRecorded {
					t.Errorf("run result holds %+v, want nothing (%s)", recorded, tc.why)
				}

				return
			}
			if err != nil {
				t.Fatalf("no report: %v (%s)", err, tc.why)
			}
			const want = `{"cases":[{"classname":"C","name":"a","status":"failed","message":"m","text":"t"}]}` + "\n"
			if string(data) != want {
				t.Errorf("report = %q, want %q: it replaces the stale one (%s)", data, want, tc.why)
			}
			if !isRecorded || len(recorded.Cases) != 1 || recorded.Cases[0].Status != transfer.JUnitFailed {
				t.Errorf("run result holds %+v (recorded = %t), want the failed case", recorded, isRecorded)
			}
		})
	}
}

func TestRunJobWritesNoJUnitReportForNothingToReport(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		patterns []string
		files    map[string]string
		warn     string
		why      string
	}{
		{"glob finds nothing", []string{"missing.xml"}, nil, `job "build": missing.xml: no matching files`, "ADR-0332 D1: not found is a warning, the job does not fail"},
		{"file without testcase", []string{"r.xml"}, map[string]string{"r.xml": "<testsuite/>"}, "", "ADR-0332 D2: an empty set is not written"},
		{"the path leaves the project", []string{"../r.xml"}, nil, `job "build": ../r.xml: artifact path is not a subpath of project directory`, "ADR-0071 trust model: the path is refused, the job does not fail"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reports := &junitReports{}
			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) { rj.Artifacts = junitArtifacts("", tc.patterns...) },
				rc: func(rc *jobRunContext) {
					rc.junit = reports
					for name, data := range tc.files {
						writeRepoFile(t, rc.repo, name, []byte(data))
					}
					seedStaleJUnit(t, *rc)
				},
			})
			if got.err != nil {
				t.Fatalf("err = %v, want nil (%s)", got.err, tc.why)
			}
			if tc.warn != "" && !slices.Contains(got.warns, tc.warn) {
				t.Errorf("warnings = %q, want %q (%s)", got.warns, tc.warn, tc.why)
			}
			if tc.warn == "" && len(got.warns) != 0 {
				t.Errorf("warnings = %q, want none (%s)", got.warns, tc.why)
			}
			if _, err := os.Stat(junitReportPath(got.rc, "build")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the report of an earlier run is still there (stat error %v): a run that reports nothing must not leave the old one to be read as its own (%s)", err, tc.why)
			}
			if _, ok := reports.byJob[got.rj]; ok {
				t.Errorf("run result holds a report for a job that reported nothing (%s)", tc.why)
			}
		})
	}

	t.Run("a job without reports:junit loses the report of an earlier run", func(t *testing.T) {
		t.Parallel()

		got := runFake(t, jobSetup{
			rj: func(rj *model.ResolvedJob) { rj.Artifacts = &model.Artifacts{Paths: []string{"out"}} },
			rc: func(rc *jobRunContext) {
				rc.junit = &junitReports{}
				seedStaleJUnit(t, *rc)
			},
		})
		if got.err != nil {
			t.Fatal(got.err)
		}
		if _, err := os.Stat(junitReportPath(got.rc, "build")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stat error = %v, want the stale report removed before the attempt (tail 446: every attempt starts without the files of an earlier one)", err)
		}
	})
}

func TestRunJobTurnsAnUnreadableJUnitFileIntoASuiteError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		file   []byte
		script int
		cases  []transfer.JUnitCase
		errMsg string
		why    string
	}{
		{name: "truncated xml", file: []byte(junitTruncated), errMsg: junitParseError, why: "ADR-0332 D1: invalid XML is the suite error and a warning, the job stays green"},
		{name: "empty file", file: []byte{}, errMsg: "JUnit XML parsing failed: EOF", why: "ADR-0332 D1: an empty file is the suite error"},
		{name: "another encoding", file: []byte(`<?xml version="1.0" encoding="ISO-8859-1"?><testsuite/>`), errMsg: `JUnit XML parsing failed: xml: encoding "ISO-8859-1" declared but Decoder.CharsetReader is nil`, why: "ADR-0332 D1: an encoding other than UTF-8 is the suite error"},
		{name: "invalid xml and a failed script", file: []byte(junitTruncated), script: 1, errMsg: junitParseError, why: "ADR-0332 D1: the verdict of the script stays the job's verdict"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reports := &junitReports{}
			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) { rj.Artifacts = junitArtifacts("", "r.xml") },
				rc: func(rc *jobRunContext) {
					rc.junit = reports
					writeRepoFile(t, rc.repo, "r.xml", tc.file)
				},
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: tc.script} },
			})
			if tc.script == 0 && got.err != nil {
				t.Fatalf("err = %v, want nil (%s)", got.err, tc.why)
			}
			if tc.script != 0 {
				if jf, ok := errors.AsType[*exec.JobFailure](got.err); !ok || jf.Reason != exec.ScriptFailure || jf.ExitCode != tc.script {
					t.Fatalf("err = %v, want script_failure with code %d (%s)", got.err, tc.script, tc.why)
				}
			}
			if want := `job "build": r.xml: ` + tc.errMsg; !slices.Contains(got.warns, want) {
				t.Errorf("warnings = %q, want %q (%s)", got.warns, want, tc.why)
			}
			data, err := os.ReadFile(junitReportPath(got.rc, "build"))
			if err != nil {
				t.Fatalf("no report: %v (%s)", err, tc.why)
			}
			rep, err := transfer.ReadJUnitReport(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(transfer.JUnitReport{SuiteError: tc.errMsg}, rep); diff != "" {
				t.Errorf("report (-want +got) (%s):\n%s", tc.why, diff)
			}
			if rec := reports.byJob[got.rj]; rec.SuiteError != tc.errMsg {
				t.Errorf("run result suite error = %q, want %q", rec.SuiteError, tc.errMsg)
			}
		})
	}
}

func TestRunJobReadsAJUnitFileWithAByteOrderMark(t *testing.T) {
	t.Parallel()

	reports := &junitReports{}
	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) { rj.Artifacts = junitArtifacts("", "r.xml") },
		rc: func(rc *jobRunContext) {
			rc.junit = reports
			writeRepoFile(t, rc.repo, "r.xml", append([]byte{0xEF, 0xBB, 0xBF}, junitOneFailure...))
		},
	})
	if got.err != nil {
		t.Fatal(got.err)
	}
	want := transfer.JUnitReport{Cases: []transfer.JUnitCase{{Classname: "C", Name: "a", Status: transfer.JUnitFailed, Message: "m", Text: "t"}}}
	if diff := cmp.Diff(want, reports.byJob[got.rj]); diff != "" {
		t.Errorf("run result (-want +got): ADR-0332 D1 strips the UTF-8 byte order mark:\n%s", diff)
	}
	if len(got.warns) != 0 {
		t.Errorf("warnings = %q, want none", got.warns)
	}
}

func TestRunJobMergesSeveralJUnitFilesIntoOneReport(t *testing.T) {
	t.Parallel()

	reports := &junitReports{}
	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) { rj.Artifacts = junitArtifacts("", "reports/*.xml") },
		rc: func(rc *jobRunContext) {
			rc.junit = reports
			writeRepoFile(t, rc.repo, "reports/1.xml", []byte(`<testsuite><testcase classname="C" name="one"/></testsuite>`))
			writeRepoFile(t, rc.repo, "reports/2.xml", []byte(`<testsuite><testcase classname="C" name="two"/></testsuite>`))
		},
	})
	if got.err != nil {
		t.Fatal(got.err)
	}
	var names []string
	for _, c := range reports.byJob[got.rj].Cases {
		names = append(names, c.Name)
	}
	if diff := cmp.Diff([]string{"one", "two"}, names); diff != "" {
		t.Errorf("cases (-want +got): ADR-0332 D4, files of a glob merge in the order of the match:\n%s", diff)
	}
}

func TestJobArtifactsRebaseReportPaths(t *testing.T) {
	t.Parallel()

	in := &model.Artifacts{Reports: &model.ArtifactReports{
		JUnit:  []string{zzzProjectDir + "/reports/j.xml", "rel.xml"},
		Dotenv: []string{zzzProjectDir + "/d.env"},
	}}
	got := jobArtifacts(in, vars.Collection{}, zzzProjectDir)

	if want := []string{"reports/j.xml", "rel.xml"}; !slices.Equal(got.Reports.JUnit, want) {
		t.Errorf("junit paths = %q, want %q: an absolute path under the project directory is the relative one", got.Reports.JUnit, want)
	}
	if want := []string{"d.env"}; !slices.Equal(got.Reports.Dotenv, want) {
		t.Errorf("dotenv paths = %q, want %q: the shared path helper must not change dotenv", got.Reports.Dotenv, want)
	}
	if in.Reports.JUnit[0] != zzzProjectDir+"/reports/j.xml" {
		t.Errorf("the typed job's junit list was rewritten in place: %q", in.Reports.JUnit)
	}

	only := jobArtifacts(&model.Artifacts{Reports: &model.ArtifactReports{JUnit: []string{"j.xml"}}}, vars.Collection{}, zzzProjectDir)
	if only.Reports == nil || !slices.Equal(only.Reports.JUnit, []string{"j.xml"}) || len(only.Reports.Dotenv) != 0 {
		t.Errorf("reports = %+v for a job with junit alone, want junit kept and no dotenv", only.Reports)
	}
}

func TestTestSuiteName(t *testing.T) {
	t.Parallel()

	jobs, _ := resolvePipeline(t, "stages: [one]\nvariables:\n  GIT_STRATEGY: none\ndefault:\n  image: zzz/img:1\n"+
		"plain:\n  stage: one\n  script: [x]\n"+
		"par:\n  stage: one\n  script: [x]\n  parallel: 3\n"+
		"mat:\n  stage: one\n  script: [x]\n  parallel:\n    matrix:\n      - A: [a, b]\n        B: [\"1\"]\n")
	got := map[string]string{}
	for i := range jobs {
		got[jobs[i].Name] = testSuiteName(&jobs[i])
	}
	want := map[string]string{
		"plain":       "plain",
		"par 1/3":     "par",
		"par 2/3":     "par",
		"par 3/3":     "par",
		"mat: [a, 1]": "mat: [a, 1]",
		"mat: [b, 1]": "mat: [b, 1]",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("suite name per instance (-want +got): ADR-0332 D4, a matrix instance keeps its own name, parallel: N takes the group's:\n%s", diff)
	}
}

func junitCaseNamed(name, status string) transfer.JUnitCase {
	return transfer.JUnitCase{Classname: "C", Name: name, Status: status}
}

func TestJUnitReportsMergeIntoSuitesInPipelineOrder(t *testing.T) {
	t.Parallel()

	jobs, _ := resolvePipeline(t, "stages: [one]\nvariables:\n  GIT_STRATEGY: none\ndefault:\n  image: zzz/img:1\n"+
		"first:\n  stage: one\n  script: [x]\n"+
		"par:\n  stage: one\n  script: [x]\n  parallel: 2\n"+
		"last:\n  stage: one\n  script: [x]\n")
	at := func(name string) *model.ResolvedJob { return &jobs[jobNamed(t, jobs, name)] }

	r := &junitReports{}
	r.record(at("last"), transfer.JUnitReport{Cases: []transfer.JUnitCase{junitCaseNamed("l", transfer.JUnitSuccess)}})
	r.record(at("par 2/2"), transfer.JUnitReport{Cases: []transfer.JUnitCase{junitCaseNamed("p2", transfer.JUnitFailed)}})
	r.record(at("par 1/2"), transfer.JUnitReport{Cases: []transfer.JUnitCase{junitCaseNamed("p1", transfer.JUnitSuccess)}, SuiteError: "JUnit XML parsing failed: EOF"})
	r.record(at("first"), transfer.JUnitReport{Cases: []transfer.JUnitCase{junitCaseNamed("f", transfer.JUnitSkipped)}})

	want := []report.JobSuite{
		{Name: "first", Cases: []report.JobCase{{Classname: "C", Name: "f", Status: "skipped"}}},
		{Name: "par", Cases: []report.JobCase{{Classname: "C", Name: "p1", Status: "success"}, {Classname: "C", Name: "p2", Status: "failed"}}, Error: "JUnit XML parsing failed: EOF"},
		{Name: "last", Cases: []report.JobCase{{Classname: "C", Name: "l", Status: "success"}}},
	}
	got := r.suites(jobs)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("suites (-want +got): ADR-0332 D4, the order of the pipeline's jobs not of the finishes, the instances of a group in one suite:\n%s", diff)
	}
	if again := r.suites(jobs); !cmp.Equal(got, again) {
		t.Errorf("two reads of the same reports differ:\n%v\n%v", got, again)
	}

	var nobody *junitReports
	nobody.record(at("first"), transfer.JUnitReport{})
	nobody.forget(at("first"))
	if got := nobody.suites(jobs); got != nil {
		t.Errorf("nil reports give %v, want nil: a run without the collector reports no job suite", got)
	}
	if got := (&junitReports{}).suites(jobs); len(got) != 0 {
		t.Errorf("empty reports give %v, want none", got)
	}
}

func TestRunJobForgetsTheJUnitReportOfAnEarlierAttempt(t *testing.T) {
	t.Parallel()

	reports := &junitReports{}
	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) { rj.Artifacts = junitArtifacts("", "r.xml") },
		rc: func(rc *jobRunContext) {
			rc.junit = reports
			writeRepoFile(t, rc.repo, "r.xml", []byte(junitOneFailure))
		},
	})
	if got.err != nil {
		t.Fatal(got.err)
	}
	if _, ok := reports.byJob[got.rj]; !ok {
		t.Fatal("control: the first attempt left no report in the run result")
	}

	if err := os.Remove(filepath.Join(got.rc.repo, "r.xml")); err != nil {
		t.Fatal(err)
	}
	if err := runJob(t.Context(), got.rc, got.rj, got.jobs.open); err != nil {
		t.Fatalf("second attempt: %v", err)
	}
	if rep, ok := reports.byJob[got.rj]; ok {
		t.Errorf("run result holds %+v after an attempt that uploaded nothing, want none: ADR-0332 D4, a retried job reports its last attempt only", rep)
	}
	if _, err := os.Stat(junitReportPath(got.rc, "build")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the report of the first attempt is still stored (stat error %v)", err)
	}
}
