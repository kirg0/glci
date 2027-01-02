package report_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func TestColumnsOfNoRowsIsNothing(t *testing.T) {
	t.Parallel()

	if got := report.Columns(nil); got != nil {
		t.Errorf("Columns(nil) = %q, want nil", got)
	}
}

func TestTablesAlignDoubleCellRunes(t *testing.T) {
	t.Parallel()

	trace := func(style report.Style) func(t *testing.T) string {
		return func(t *testing.T) string {
			t.Helper()
			text, err := report.Trace{
				File:  explainFile,
				Doc:   explainDoc(t, explainFile, "job:\n  image: 镜像\n  stage: a←b-c\n"),
				Style: style,
				Prov: explainTable(t, []explainOrigin{
					{Path: "job.image", Kind: "default", File: "a.yml", Line: 1},
					{Path: "job.stage", Kind: "root", File: "a.yml", Line: 2},
				}),
			}.Explain()
			if err != nil {
				t.Fatalf("Explain: %v", err)
			}

			return string(text)
		}
	}
	plain := func(typ events.Type, rows ...any) func(t *testing.T) string {
		return func(*testing.T) string {
			var out, errOut strings.Builder
			p := report.NewPlain(&out, &errOut, report.Symbols)
			for _, row := range rows {
				emit(p, typ, row)
			}
			if typ != events.TypePipelineResolved {
				emit(p, events.TypePipelineFinished, events.PipelineFinished{Status: "success"})
			}

			return strings.TrimSuffix(out.String(), "glci: success\n")
		}
	}

	tests := []struct {
		name string
		got  func(t *testing.T) string
		want string
	}{
		{
			name: "list",
			got: plain(events.TypePipelineResolved, events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{
				{Name: "🚀-ship", Stage: "构建", When: "on_success", Included: true},
				{Name: "zzz-plain", Stage: "zzz", When: "manual", Included: true},
			}}),
			want: "构建  🚀-ship    on_success  -\n" +
				"zzz   zzz-plain  manual      -\n",
		},
		{
			name: "vars",
			got: plain(events.TypeVariableListed,
				events.VariableListed{Name: "A", Value: "构建", Defined: true, Level: "--var", Source: "--var", Origin: "--var"},
				events.VariableListed{Name: "B", Value: "zzz-b", Defined: true, Level: "--var", Source: "--var", Origin: "--var"}),
			want: "A  构建   --var\n" +
				"B  zzz-b  --var\n",
		},
		{
			name: "profiles",
			got: plain(events.TypeProfileListed,
				events.ProfileListed{Name: "夜间-zz", Source: "push", Ref: "main"},
				events.ProfileListed{Name: "zzz", Source: "web", Ref: "分支", Unset: 2}),
			want: "NAME     SOURCE  REF   UNSET\n" +
				"夜间-zz  push    main  0\n" +
				"zzz      web     分支  2\n",
		},
		{
			name: "trace",
			got:  trace(report.Symbols),
			want: "job\n" +
				"  image  镜像   ← default  a.yml:1\n" +
				"  stage  a←b-c  ← root     a.yml:2\n",
		},
		{
			name: "trace in letters keeps the arrow of a value",
			got:  trace(report.Letters),
			want: "job\n" +
				"  image  镜像   <- default  a.yml:1\n" +
				"  stage  a←b-c  <- root     a.yml:2\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tt.want, tt.got(t)); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}
