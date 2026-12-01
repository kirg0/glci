package report_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func TestPlainRendersTheVariables(t *testing.T) {
	t.Parallel()

	defined := func(name, value, level, origin string) events.VariableListed {
		return events.VariableListed{Name: name, Value: value, Defined: true, Level: level, Source: "declared", Origin: origin}
	}
	forty := strings.Repeat("x", 40)
	fortyOne := strings.Repeat("y", 41)

	tests := []struct {
		name string
		why  string
		vars []events.VariableListed
		want string
	}{
		{
			name: "value forms",
			why:  "ADR-0228 D4: quoted when empty, with an edge space, a tab, CR or LF; as is otherwise",
			vars: []events.VariableListed{
				defined("EMPTY", "", "global", ".gitlab-ci.yml"),
				defined("LEAD", " x", "global", ".gitlab-ci.yml"),
				defined("TRAIL", "x ", "global", ".gitlab-ci.yml"),
				defined("TAB", "a\tb", "global", ".gitlab-ci.yml"),
				defined("CR", "a\rb", "global", ".gitlab-ci.yml"),
				defined("LF", "a\nb", "global", ".gitlab-ci.yml"),
				defined("INNER", "a b", "global", ".gitlab-ci.yml"),
				defined("WIDE", "héllo", "global", ".gitlab-ci.yml"),
			},
			want: "EMPTY  \"\"      global (.gitlab-ci.yml)\n" +
				"LEAD   \" x\"    global (.gitlab-ci.yml)\n" +
				"TRAIL  \"x \"    global (.gitlab-ci.yml)\n" +
				"TAB    \"a\\tb\"  global (.gitlab-ci.yml)\n" +
				"CR     \"a\\rb\"  global (.gitlab-ci.yml)\n" +
				"LF     \"a\\nb\"  global (.gitlab-ci.yml)\n" +
				"INNER  a b     global (.gitlab-ci.yml)\n" +
				"WIDE   héllo   global (.gitlab-ci.yml)\n" +
				"glci: success, variables 8\n",
		},
		{
			name: "the value column stops at forty and a longer value overflows uncut",
			why:  "ADR-0228 D4: the column is at most 40 characters wide, a longer value is not cut",
			vars: []events.VariableListed{
				defined("A", forty, "--var", "--var"),
				defined("B", fortyOne, "--var", "--var"),
				defined("C", "short", "--var", "--var"),
			},
			want: "A  " + forty + "  --var\n" +
				"B  " + fortyOne + "  --var\n" +
				"C  short" + strings.Repeat(" ", 35) + "  --var\n" +
				"glci: success, variables 3\n",
		},
		{
			name: "origin",
			why:  "ADR-0228 D4: the level, the origin in parentheses when it differs; not defined prints the origin; reason after a colon",
			vars: []events.VariableListed{
				defined("SAME", "v", "--var", "--var"),
				defined("NONE", "v", "global", ""),
				defined("FILE", "v", "--var-file", "ci.env"),
				{Name: "PREDEF", Value: "", Defined: true, Level: "predefined", Source: "unknown", Origin: "unknown", Reason: "--no-git was given, so git was not asked"},
				{Name: "GONE", Level: "predefined", Source: "profile", Origin: "profile default", Reason: "not defined in a push pipeline while rules are evaluated (SPEC §11.4)"},
				{Name: "BARE", Level: "predefined", Source: "job", Origin: "job"},
			},
			want: "SAME    v              --var\n" +
				"NONE    v              global\n" +
				"FILE    v              --var-file (ci.env)\n" +
				"PREDEF  \"\"             predefined (unknown): --no-git was given, so git was not asked\n" +
				"GONE    <not defined>  profile default: not defined in a push pipeline while rules are evaluated (SPEC §11.4)\n" +
				"BARE    <not defined>  job\n" +
				"glci: success, variables 6\n",
		},
		{
			name: "masked",
			why:  "ADR-0228 D2: a masked value is never printed, even if an event carried one; not defined wins over masked",
			vars: []events.VariableListed{
				{Name: "TOKEN", Value: "", Defined: true, Masked: true, Level: "predefined", Source: "environment", Origin: "environment"},
				{Name: "LEAKY", Value: "zzz-should-not-print", Defined: true, Masked: true, Level: "predefined", Source: "environment", Origin: "environment"},
				{Name: "ABSENT", Masked: true, Level: "predefined", Source: "profile", Origin: "profile default"},
			},
			want: "TOKEN   [MASKED]       predefined (environment)\n" +
				"LEAKY   [MASKED]       predefined (environment)\n" +
				"ABSENT  <not defined>  profile default\n" +
				"glci: success, variables 3\n",
		},
		{
			name: "no variables",
			why:  "a failed resolve lists nothing: only the result line",
			vars: nil,
			want: "glci: success\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out, errOut strings.Builder
			plain := report.NewPlain(&out, &errOut, report.Symbols)
			emit(plain, events.TypeRunStarted, events.RunStarted{Version: "dev", Command: "vars"})
			for _, v := range tt.vars {
				emit(plain, events.TypeVariableListed, v)
			}
			if out.String() != "" {
				t.Errorf("stdout before pipeline_finished = %q, want nothing: the table is aligned over every row, so it waits for the last", out.String())
			}
			counters := map[string]int{}
			if len(tt.vars) > 0 {
				counters["variables"] = len(tt.vars)
			}
			emit(plain, events.TypePipelineFinished, events.PipelineFinished{Status: "success", Counters: counters})

			if diff := cmp.Diff(tt.want, out.String()); diff != "" {
				t.Errorf("stdout (-want +got):\n%s\nthe row is for: %s", diff, tt.why)
			}
			if got := errOut.String(); got != "" {
				t.Errorf("stderr = %q, want nothing", got)
			}
		})
	}
}
