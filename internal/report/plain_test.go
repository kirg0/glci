package report_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
)

func TestPlainRendersDiagnostics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data events.Error
		want string
	}{
		{
			name: "a full position",
			data: events.Error{Code: "cfg.yaml", Message: "YAML syntax error", Pos: &events.Pos{File: "ci.yml", Line: 2, Col: 5}},
			want: "glci: ci.yml:2:5: cfg.yaml: YAML syntax error\n",
		},
		{
			name: "a position without a column",
			data: events.Error{Code: "cfg.spec", Message: "spec: is in the second document", Pos: &events.Pos{File: "ci.yml", Line: 7}},
			want: "glci: ci.yml:7: cfg.spec: spec: is in the second document\n",
		},
		{
			name: "a file and nothing else",
			data: events.Error{Code: "cfg.file", Message: "cannot read the configuration", Pos: &events.Pos{File: "ci.yml"}},
			want: "glci: ci.yml: cfg.file: cannot read the configuration\n",
		},
		{
			name: "no position at all",
			data: events.Error{Code: "cfg.limits", Message: "too many includes"},
			want: "glci: cfg.limits: too many includes\n",
		},
		{
			name: "a hint follows on its own line without the program name",
			data: events.Error{Code: "cfg.crlf", Message: "2 lines end with CRLF", Hint: "Convert the file", Pos: &events.Pos{File: "ci.yml", Line: 1, Col: 7}},
			want: "glci: ci.yml:1:7: cfg.crlf: 2 lines end with CRLF\nhint: Convert the file\n",
		},
		{
			name: "a control character of a hint is escaped",
			data: events.Error{Message: "zzz", Hint: "a\x1b[31mb"},
			want: "glci: zzz\nhint: a\\x1b[31mb\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out, errOut strings.Builder
			emit(report.NewPlain(&out, &errOut, report.Symbols), events.TypeError, tt.data)

			if got := errOut.String(); got != tt.want {
				t.Errorf("stderr = %q, want %q", got, tt.want)
			}
			if got := out.String(); got != "" {
				t.Errorf("stdout = %q, want nothing; a diagnostic belongs on stderr", got)
			}
		})
	}
}

func TestPlainRendersTheResult(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data events.PipelineFinished
		want string
	}{
		{
			name: "counters are sorted by name",
			data: events.PipelineFinished{Status: "success", Counters: map[string]int{"stages": 2, "jobs": 3}},
			want: "glci: success, jobs 3, stages 2\n",
		},
		{
			name: "a counter at zero is left out",
			data: events.PipelineFinished{Status: "failed", Counters: map[string]int{"errors": 1, "jobs": 0, "warnings": 0}},
			want: "glci: failed, errors 1\n",
		},
		{
			name: "checks_failed sorts with the rest and leaves the line at zero",
			data: events.PipelineFinished{Status: "failed", Counters: map[string]int{"checks_failed": 2, "errors": 0, "jobs": 6, "stages": 15, "warnings": 0}},
			want: "glci: failed, checks_failed 2, jobs 6, stages 15\n",
		},
		{
			name: "a set of fixtures counts sections, checks_failed at zero is left out",
			data: events.PipelineFinished{Status: "success", Counters: map[string]int{"checks_failed": 0, "errors": 0, "sections": 3, "warnings": 1}},
			want: "glci: success, sections 3, warnings 1\n",
		},
		{
			name: "a run that counted nothing says only what it did",
			data: events.PipelineFinished{Status: "failed", Counters: map[string]int{"errors": 0}},
			want: "glci: failed\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out, errOut strings.Builder
			emit(report.NewPlain(&out, &errOut, report.Symbols), events.TypePipelineFinished, tt.data)

			if got := out.String(); got != tt.want {
				t.Errorf("stdout = %q, want %q", got, tt.want)
			}
			if got := errOut.String(); got != "" {
				t.Errorf("stderr = %q, want nothing", got)
			}
		})
	}
}

func TestPlainIgnoresWhatItHasNothingToSayAbout(t *testing.T) {
	t.Parallel()

	var out, errOut strings.Builder
	plain := report.NewPlain(&out, &errOut, report.Symbols)
	emit(plain, events.TypeRunStarted, events.RunStarted{Version: "dev", Command: "lint"})
	emit(plain, events.TypeJobLog, struct{ Text string }{Text: "make"})

	if out.String() != "" || errOut.String() != "" {
		t.Errorf("stdout = %q, stderr = %q, want nothing on either", out.String(), errOut.String())
	}
}

func TestPlainRendersTheListing(t *testing.T) {
	t.Parallel()

	job := func(name, stage, when string, included bool, needs ...string) events.ResolvedJob {
		if needs == nil {
			needs = []string{}
		}

		return events.ResolvedJob{Name: name, Stage: stage, When: when, Included: included, Needs: needs}
	}

	tests := []struct {
		name string
		data events.PipelineResolved
		want string
	}{
		{
			name: "columns are aligned and a job with no needs shows a dash",
			data: events.PipelineResolved{
				Created: true,
				Stages:  []string{".pre", "build", "test", ".post"},
				Jobs: []events.ResolvedJob{
					job("compile", "build", "on_success", true),
					job("unit", "test", "on_success", true, "compile"),
					job("e2e", "test", "manual", true, "compile", "unit"),
				},
			},
			want: "build  compile  on_success  -\n" +
				"test   unit     on_success  compile\n" +
				"test   e2e      manual      compile,unit\n",
		},
		{
			name: "an excluded job is not a line and the order is the event's",
			data: events.PipelineResolved{
				Created: true,
				Stages:  []string{".pre", "test", "build", ".post"},
				Jobs: []events.ResolvedJob{
					job("z", "test", "on_success", true),
					job("skipped", "test", "never", false),
					job("a", "build", "on_success", true),
				},
			},
			want: "test   z  on_success  -\n" +
				"build  a  on_success  -\n",
		},
		{
			name: "a matrix instance keeps its name whole",
			data: events.PipelineResolved{
				Created: true,
				Stages:  []string{".pre", "test", ".post"},
				Jobs: []events.ResolvedJob{
					job("test: [linux, amd64]", "test", "on_success", true),
				},
			},
			want: "test  test: [linux, amd64]  on_success  -\n",
		},
		{
			name: "a pipeline whose every job is excluded prints no line",
			data: events.PipelineResolved{
				Created: true,
				Stages:  []string{".pre", "test", ".post"},
				Jobs:    []events.ResolvedJob{job("skipped", "test", "never", false)},
			},
			want: "",
		},
		{
			name: "a pipeline that was not created says so with the prefix",
			data: events.PipelineResolved{Created: false, Stages: []string{}, Jobs: []events.ResolvedJob{}},
			want: "glci: workflow:rules created no pipeline for this profile\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out, errOut strings.Builder
			emit(report.NewPlain(&out, &errOut, report.Symbols), events.TypePipelineResolved, tt.data)

			if diff := cmp.Diff(tt.want, out.String()); diff != "" {
				t.Errorf("stdout (-want +got):\n%s", diff)
			}
			if got := errOut.String(); got != "" {
				t.Errorf("stderr = %q, want nothing; the listing is the result", got)
			}
		})
	}
}

func emit(sink events.Sink, typ events.Type, data any) {
	sink.Emit(events.Event{
		Schema: events.Schema,
		Type:   typ,
		TS:     time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC),
		Data:   data,
	})
}
