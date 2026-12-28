package report_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/report"
)

const groupTraceSrc = `build:compile:
  image: golang:1.26
  script:
    - make deps
    - make build
  variables:
    CGO_ENABLED: "0"
other:
  script: echo other
`

func groupTraceOrigins() []explainOrigin {
	return []explainOrigin{
		{Path: "build:compile.image", Kind: "default", File: ".gitlab-ci.yml", Line: 8},
		{Path: "build:compile.script[0]", Kind: "extends", File: "templates/go.yml", Line: 12},
		{Path: "build:compile.script[1]", Kind: "root", File: ".gitlab-ci.yml", Line: 41},
		{Path: "build:compile.variables.CGO_ENABLED", Kind: "global", File: ".gitlab-ci.yml", Line: 4},
		{Path: "other.script", Kind: "!reference", File: "t.yml"},
	}
}

func TestGroupTraceRowsOfOneGroup(t *testing.T) {
	t.Parallel()

	doc := explainDoc(t, explainFile, groupTraceSrc)
	table := explainTable(t, groupTraceOrigins())

	tests := []struct {
		name  string
		group string
		want  []report.TraceRow
		why   string
	}{
		{
			name:  "keys inside a group",
			group: "build:compile",
			want: []report.TraceRow{
				{Path: "image", Value: "golang:1.26", Kind: "default", Where: ".gitlab-ci.yml:8"},
				{Path: "script[0]", Value: "make deps", Kind: "extends", Where: "templates/go.yml:12"},
				{Path: "script[1]", Value: "make build", Kind: "root", Where: ".gitlab-ci.yml:41"},
				{Path: "variables.CGO_ENABLED", Value: "0", Kind: "global", Where: ".gitlab-ci.yml:4"},
			},
			why: "ADR-0285 D2: path is the form of the SPEC §16.2 rows without the group name",
		},
		{
			name:  "origin without a line",
			group: "other",
			want:  []report.TraceRow{{Path: "script", Value: "echo other", Kind: "!reference", Where: "t.yml"}},
			why:   "an origin with no line keeps the file alone, as the printed trace does",
		},
		{name: "unknown group", group: "missing", want: nil, why: "a group the document does not hold has no rows"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := report.Trace{File: explainFile, Doc: doc, Prov: table}.Group(tt.group)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("rows (-want +got):\n%s\nthe row is for: %s", diff, tt.why)
			}
		})
	}
}

func TestGroupTraceAgreesWithExplainGroups(t *testing.T) {
	t.Parallel()

	doc := explainDoc(t, explainFile, groupTraceSrc)
	table := explainTable(t, groupTraceOrigins())

	for _, group := range []string{"build:compile", "other"} {
		t.Run(group, func(t *testing.T) {
			t.Parallel()

			text, err := report.Trace{File: explainFile, Doc: doc, Prov: table}.ExplainGroups([]string{group})
			if err != nil {
				t.Fatalf("ExplainGroups: %v", err)
			}
			lines := strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
			if lines[0] != group {
				t.Fatalf("setup: first line = %q, want the group name %q", lines[0], group)
			}
			body := lines[1:]
			rows := report.Trace{File: explainFile, Doc: doc, Prov: table}.Group(group)
			if len(rows) == 0 || len(rows) != len(body) {
				t.Fatalf("Group gives %d rows, ExplainGroups prints %d lines\nwhy: ADR-0285 D2, the same set of rows", len(rows), len(body))
			}
			for i, row := range rows {
				line := body[i]
				fields := strings.Fields(line)
				if fields[0] != row.Path {
					t.Errorf("line %d starts with %q, row path is %q", i+1, fields[0], row.Path)
				}
				if !strings.Contains(line, "← "+row.Kind) || !strings.HasSuffix(line, row.Where) || !strings.Contains(line, row.Value) {
					t.Errorf("line %d = %q does not carry the row %+v", i+1, line, row)
				}
			}
		})
	}
}

func TestGroupTraceWithoutATable(t *testing.T) {
	t.Parallel()

	doc := explainDoc(t, explainFile, groupTraceSrc)
	if got := (report.Trace{File: explainFile, Doc: doc}).Group("other"); got != nil {
		t.Errorf("Group with no table = %+v, want nothing: a run that recorded no origins has no rows", got)
	}
}

func TestPaintOrigin(t *testing.T) {
	t.Parallel()

	labels := model.OriginKindLabels()
	depths := []struct {
		name  string
		depth report.ColorDepth
	}{{"16", report.Color16}, {"256", report.Color256}, {"true", report.TrueColor}}

	for _, label := range labels {
		t.Run(label, func(t *testing.T) {
			t.Parallel()

			if got := report.PaintOrigin("x ← "+label, label, report.NoColor); got != "x ← "+label {
				t.Errorf("NoColor changed the text: %q", got)
			}
			for _, d := range depths {
				got := report.PaintOrigin("text", label, d.depth)
				if label == "root" {
					if got != "text" {
						t.Errorf("depth %s: root = %q, want the text untouched (the terminal colour)", d.name, got)
					}

					continue
				}
				if !strings.HasPrefix(got, "\x1b[") || !strings.HasSuffix(got, "\x1b[0m") || !strings.Contains(got, "text") {
					t.Errorf("depth %s: kind %q = %q, want text wrapped in SGR and a reset", d.name, label, got)
				}
			}
		})
	}

	t.Run("unknown kind and empty text", func(t *testing.T) {
		t.Parallel()

		if got := report.PaintOrigin("text", "zzz", report.TrueColor); got != "text" {
			t.Errorf("unknown kind = %q, want the text untouched", got)
		}
		if got := report.PaintOrigin("", "default", report.TrueColor); got != "" {
			t.Errorf("empty text = %q, want empty", got)
		}
	})
}
