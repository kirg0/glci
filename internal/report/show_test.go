package report_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/yamlutil"
)

const shownCasesFile = "../../testdata/show/plain.yaml"

type shownCase struct {
	Name   string   `yaml:"name"`
	Events []string `yaml:"events"`
	Want   string   `yaml:"want"`
	Why    string   `yaml:"why"`
}

func TestPlainRendersAShownJob(t *testing.T) {
	t.Parallel()

	for _, tc := range loadShownCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			shown := make([]events.JobShown, 0, len(tc.Events))
			for i, src := range tc.Events {
				dec := json.NewDecoder(strings.NewReader(src))
				dec.DisallowUnknownFields()
				var j events.JobShown
				if err := dec.Decode(&j); err != nil {
					t.Fatalf("event %d of the row: %v", i+1, err)
				}
				shown = append(shown, j)
			}

			render := func() (string, string) {
				var out, errOut strings.Builder
				plain := report.NewPlain(&out, &errOut, report.Symbols)
				for _, j := range shown {
					emit(plain, events.TypeJobShown, j)
				}

				return out.String(), errOut.String()
			}
			got, stderr := render()
			again, _ := render()

			if diff := cmp.Diff(tc.Want, got); diff != "" {
				t.Errorf("stdout (-want +got):\n%s\nthe row is for: %s", diff, tc.Why)
			}
			if got != again {
				t.Errorf("two renders of the same events differ:\n%s\n---\n%s", got, again)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want nothing; the block is the result", stderr)
			}
			for i, line := range strings.Split(got, "\n") {
				if line != strings.TrimRight(line, " ") {
					t.Errorf("stdout line %d %q ends in spaces", i+1, line)
				}
			}
		})
	}
}

func TestPlainStartsTheCountOfBlocksPerRenderer(t *testing.T) {
	t.Parallel()

	j := events.JobShown{Name: "build", Job: "build", Stage: "build", Included: true, When: "on_success",
		Needs: []string{}, Config: "stage: build\n", RuleDecision: events.ShownDecision{Kind: events.DecisionDefault, Matched: true, Index: -1}}

	var first, second strings.Builder
	emit(report.NewPlain(&first, &strings.Builder{}, report.Symbols), events.TypeJobShown, j)
	emit(report.NewPlain(&second, &strings.Builder{}, report.Symbols), events.TypeJobShown, j)

	if !strings.HasPrefix(first.String(), "job: build\n") || first.String() != second.String() {
		t.Errorf("the first block of a renderer opens with an empty line or depends on another renderer:\nfirst:\n%s\nsecond:\n%s", first.String(), second.String())
	}
}

func loadShownCases(t *testing.T) []shownCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(shownCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []shownCase
	dec, err := yamlutil.Decode(shownCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", shownCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", shownCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", shownCasesFile)
	}
	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || len(row.Events) == 0 || row.Want == "" || row.Why == "":
			t.Fatalf("row %d lacks a name, events, a want or a why", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func TestTypedJobIsTheEntryOfTheTypedForm(t *testing.T) {
	t.Parallel()

	expand := true
	tests := []struct {
		name string
		job  *model.Job
	}{
		{
			name: "stage and script",
			job:  &model.Job{Name: "build", Stage: "build", Script: []string{"make", "make install"}},
		},
		{
			name: "variables in their order, the object form beside the plain one",
			job: &model.Job{Name: "test", Stage: "test", Script: []string{"make test"}, Variables: vars(
				entry{"Z", model.Variable{Value: "on"}},
				entry{"A", model.Variable{Value: "x", Expand: &expand}},
			)},
		},
		{
			name: "a script line with an empty line inside",
			job:  &model.Job{Name: "doc", Script: []string{"echo one\n\necho two\n"}, Pos: model.At("ci.yml", 4, 1)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			entry, err := report.TypedJob(tt.job)
			if err != nil {
				t.Fatalf("TypedJob: %v", err)
			}
			doc, err := report.Typed(&model.Pipeline{Order: []string{tt.job.Name}, Jobs: map[string]*model.Job{tt.job.Name: tt.job}})
			if err != nil {
				t.Fatalf("Typed: %v", err)
			}

			var want bytes.Buffer
			want.WriteString("jobs:\n  " + tt.job.Name + ":\n")
			for line := range strings.SplitSeq(strings.TrimSuffix(entry, "\n"), "\n") {
				if line != "" {
					line = "    " + line
				}
				want.WriteString(line + "\n")
			}
			if diff := cmp.Diff(want.String(), string(doc)); diff != "" {
				t.Errorf("Typed against TypedJob indented under jobs (-TypedJob +Typed):\n%s\nTypedJob:\n%s", diff, entry)
			}
		})
	}
}

func TestTypedJobOfAJobWithNoKeyIsAnEmptyMapping(t *testing.T) {
	t.Parallel()

	entry, err := report.TypedJob(&model.Job{Name: "build"})
	if err != nil {
		t.Fatalf("TypedJob: %v", err)
	}
	if entry != "{}\n" {
		t.Errorf("TypedJob = %q, want %q, the value of build: {} in the typed form", entry, "{}\n")
	}
}

func TestTypedJobRefusesAJobThatIsNotThere(t *testing.T) {
	t.Parallel()

	entry, err := report.TypedJob(nil)
	if err == nil {
		t.Fatalf("TypedJob(nil) printed %q, want an error", entry)
	}
	if entry != "" {
		t.Errorf("entry = %q, want nothing beside the error", entry)
	}
	if !strings.Contains(err.Error(), "typed") {
		t.Errorf("error = %q, want it to name the form it could not print", err)
	}
}
