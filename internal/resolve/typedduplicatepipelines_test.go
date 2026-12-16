package resolve_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	typedDuplicatesCasesFile = "../../testdata/typedduplicates/cases.yaml"
	duplicatePipelinesID     = "cfg.duplicatepipelines"
)

type duplicatesCase struct {
	Name         string            `yaml:"name"`
	Src          string            `yaml:"src"`
	Files        map[string]string `yaml:"files"`
	AllowUnknown bool              `yaml:"allow_unknown"`
	AsTemplate   bool              `yaml:"as_template"`
	Warnings     []duplicatesWarn  `yaml:"warnings"`
	Errors       []string          `yaml:"errors"`
	Source       string            `yaml:"source"`
	Pending      string            `yaml:"pending"`
}

type duplicatesWarn struct {
	Job  string `yaml:"job"`
	Line int    `yaml:"line"`
	File string `yaml:"file"`
}

func duplicatePipelinesText(job string) string {
	return "jobs:" + job + " may allow multiple pipelines to run for a single action due to `rules:when` clause with no `workflow:rules` - " +
		"read more: https://docs.gitlab.com/ee/ci/jobs/job_troubleshooting.html#job-may-allow-multiple-pipelines-to-run-for-a-single-action-warning"
}

func loadDuplicatesCases(t *testing.T) []duplicatesCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(typedDuplicatesCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []duplicatesCase
	dec, err := yamlutil.Decode(typedDuplicatesCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", typedDuplicatesCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", typedDuplicatesCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", typedDuplicatesCasesFile)
	}
	seen := map[string]bool{}
	for i, row := range rows {
		if row.Name == "" || row.Src == "" || row.Source == "" {
			t.Fatalf("row %d: name, src and source are required", i+1)
		}
		if seen[row.Name] {
			t.Fatalf("duplicate name %q", row.Name)
		}
		seen[row.Name] = true
		for _, w := range row.Warnings {
			if w.Job == "" || w.Line == 0 {
				t.Fatalf("row %q: a warning states job and line", row.Name)
			}
		}
	}

	return rows
}

func runDuplicates(t *testing.T, root, src string, opts resolve.TypedPhaseOptions) *resolve.State {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{File: rootFile, Source: []byte(src), Prov: provenance.NewBuilder(), Target: target}
	phases := realPhases()
	phases[2] = resolve.NewIncludePhase(resolve.NewLocalLoader(root), nil, resolve.IncludeVariables{})
	phases[len(phases)-1] = resolve.NewTypedPhase(opts)
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	return st
}

func duplicatePipelinesOf(list errs.List) []errs.Error {
	var out []errs.Error
	for _, w := range list.Errs {
		if w.Code == duplicatePipelinesID {
			out = append(out, w)
		}
	}

	return out
}

func TestTypedDuplicatePipelines(t *testing.T) {
	t.Parallel()

	rows := loadDuplicatesCases(t)
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.Pending != "" {
				t.Skip(row.Pending)
			}
			t.Logf("source: %s", row.Source)

			files := map[string]string{}
			for name, content := range row.Files {
				files[name] = content
			}
			root := repo(t, files)
			opts := resolve.TypedPhaseOptions{AllowUnknownKeys: row.AllowUnknown, AsTemplate: row.AsTemplate}
			st := runDuplicates(t, root, row.Src, opts)
			if st.Typed == nil && len(row.Warnings) > 0 {
				t.Fatalf("phase 8 did not run:\n%s", renderTypedDiags(st.Diag))
			}

			want := make([]string, 0, len(row.Warnings))
			for _, w := range row.Warnings {
				file := w.File
				if file == "" {
					file = rootFile
				}
				want = append(want, fmt.Sprintf("%s:%d %s", file, w.Line, duplicatePipelinesText(w.Job)))
			}
			render := func(list []errs.Error) []string {
				got := make([]string, 0, len(list))
				for _, w := range list {
					got = append(got, fmt.Sprintf("%s:%d %s", w.Pos.File, w.Pos.Line, w.Msg))
				}

				return got
			}
			got := duplicatePipelinesOf(st.Warnings)
			if diff := cmp.Diff(want, render(got)); diff != "" {
				t.Errorf("cfg.duplicatepipelines warnings (-want +got):\n%s", diff)
			}
			for _, w := range got {
				if w.Hint != "" {
					t.Errorf("%s: hint %q, want none below the limit", w.Msg, w.Hint)
				}
			}

			var codes []string
			for _, e := range st.Diag.Errs {
				codes = append(codes, e.Code)
			}
			if diff := cmp.Diff(row.Errors, codes, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("error codes (-want +got):\n%s", diff)
			}

			again := runDuplicates(t, repo(t, files), row.Src, opts)
			if diff := cmp.Diff(render(got), render(duplicatePipelinesOf(again.Warnings))); diff != "" {
				t.Errorf("warnings differ between two runs (-first +second):\n%s", diff)
			}
		})
	}
}

func TestTypedDuplicatePipelinesStopAtTwentyFive(t *testing.T) {
	t.Parallel()

	build := func(n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "job%02d:\n  script: [make]\n  rules:\n    - when: always\n", i)
		}

		return b.String()
	}
	tests := []struct {
		name     string
		jobs     int
		wantHint string
	}{
		{name: "thirty jobs list twenty-five and the last carries the count", jobs: 30, wantHint: "GitLab lists at most 25 of these warnings for a configuration; 5 more jobs are not listed"},
		{name: "twenty-five jobs fill the limit and need no hint", jobs: 25},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			st := runDuplicates(t, repo(t, nil), build(tt.jobs), resolve.TypedPhaseOptions{})
			got := duplicatePipelinesOf(st.Warnings)
			var want, names []string
			for i := 1; i <= 25; i++ {
				want = append(want, fmt.Sprintf("job%02d", i))
			}
			for _, w := range got {
				names = append(names, strings.TrimPrefix(strings.SplitN(w.Msg, " ", 2)[0], "jobs:"))
			}
			if diff := cmp.Diff(want, names); diff != "" {
				t.Fatalf("listed jobs (-want +got):\n%s", diff)
			}
			for i, w := range got {
				wantHint := ""
				if i == len(got)-1 {
					wantHint = tt.wantHint
				}
				if w.Hint != wantHint {
					t.Errorf("warning %d (%s) hint %q, want %q", i+1, names[i], w.Hint, wantHint)
				}
			}
		})
	}
}
