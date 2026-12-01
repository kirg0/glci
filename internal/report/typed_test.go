package report_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/report"
)

func TestTypedPrintsWhatTheModelCarries(t *testing.T) {
	t.Parallel()

	yes, no := true, false

	tests := []struct {
		name string
		pipe *model.Pipeline
		want string
	}{
		{
			name: "an empty model is an empty mapping",
			pipe: &model.Pipeline{},
			want: "{}\n",
		},
		{
			name: "a pipeline with no job leaves the jobs key out",
			pipe: &model.Pipeline{Stages: []string{"build", "test"}},
			want: "stages:\n- build\n- test\n",
		},
		{
			name: "a stage that spells a boolean or a number stays a string",
			pipe: &model.Pipeline{Stages: []string{"on", "1.0", "build"}},
			want: "stages:\n- \"on\"\n- \"1.0\"\n- build\n",
		},
		{
			name: "a variable the model knows only a value for is its value",
			pipe: &model.Pipeline{Variables: vars(
				entry{"A", model.Variable{Value: "1"}},
				entry{"B", model.Variable{Value: "yes"}},
			)},
			want: "variables:\n  A: \"1\"\n  B: \"yes\"\n",
		},
		{
			name: "a description turns the variable into the object form",
			pipe: &model.Pipeline{Variables: vars(
				entry{"A", model.Variable{Value: "nightly", Description: "what to run"}},
			)},
			want: "variables:\n  A:\n    value: nightly\n    description: what to run\n",
		},
		{
			name: "expand is a boolean and not the string true",
			pipe: &model.Pipeline{Variables: vars(
				entry{"A", model.Variable{Value: "x", Expand: &yes}},
				entry{"B", model.Variable{Value: "y", Expand: &no}},
			)},
			want: "variables:\n  A:\n    value: x\n    expand: true\n  B:\n    value: \"y\"\n    expand: false\n",
		},
		{
			name: "options are strings, whatever they spell",
			pipe: &model.Pipeline{Variables: vars(
				entry{"A", model.Variable{Value: "1", Options: []string{"1", "2", "x"}}},
			)},
			want: "variables:\n  A:\n    value: \"1\"\n    options:\n    - \"1\"\n    - \"2\"\n    - x\n",
		},
		{
			name: "a variables block with nothing in it is no key at all",
			pipe: &model.Pipeline{
				Stages:    []string{"build"},
				Variables: model.Variables{Values: map[string]model.Variable{}},
			},
			want: "stages:\n- build\n",
		},
		{
			name: "a job with no key of its own is an empty mapping",
			pipe: &model.Pipeline{Order: []string{"build"}, Jobs: jobs("build")},
			want: "jobs:\n  build: {}\n",
		},
		{
			// Three names: two would pass on a reverse sort
			name: "jobs come out in Pipeline.Order",
			pipe: &model.Pipeline{Order: []string{"zeta", "alpha", "beta"}, Jobs: jobs("alpha", "beta", "zeta")},
			want: "jobs:\n  zeta: {}\n  alpha: {}\n  beta: {}\n",
		},
		{
			name: "a name in Order with no job behind it is skipped",
			pipe: &model.Pipeline{Order: []string{"ghost", "build"}, Jobs: jobs("build")},
			want: "jobs:\n  build: {}\n",
		},
		{
			name: "a job prints its own variables",
			pipe: &model.Pipeline{
				Order: []string{"build"},
				Jobs: map[string]*model.Job{"build": {
					Name:      "build",
					Variables: vars(entry{"OWN", model.Variable{Value: "1"}}),
				}},
			},
			want: "jobs:\n  build:\n    variables:\n      OWN: \"1\"\n",
		},
		{
			name: "positions and the spec header are not part of the form",
			pipe: &model.Pipeline{
				Spec:   &model.Spec{},
				Stages: []string{"build"},
				Order:  []string{"build"},
				Jobs: map[string]*model.Job{"build": {
					Name: "build",
					Pos:  model.At("ci.yml", 7, 3),
				}},
			},
			want: "stages:\n- build\njobs:\n  build: {}\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := report.Typed(tt.pipe)
			if err != nil {
				t.Fatalf("Typed: %v", err)
			}
			if diff := cmp.Diff(tt.want, string(got)); diff != "" {
				t.Errorf("document (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTypedRefusesAModelThatIsNotThere(t *testing.T) {
	t.Parallel()

	doc, err := report.Typed(nil)
	if err == nil {
		t.Fatalf("Typed(nil) printed %q, want an error", doc)
	}
	if doc != nil {
		t.Errorf("document = %q, want nil", doc)
	}
	if !strings.Contains(err.Error(), "typed") {
		t.Errorf("error = %q, want it to name the form it could not print", err)
	}
}

func TestTypedIsAFunctionOfTheModelAlone(t *testing.T) {
	t.Parallel()

	// Eight jobs and eight variables: fewer let map order repeat by chance
	names := []string{"h", "g", "f", "e", "d", "c", "b", "a"}
	pipe := &model.Pipeline{Order: names, Jobs: jobs(names...)}
	for _, name := range names {
		pipe.Variables = vars(append(entriesOf(pipe.Variables), entry{name, model.Variable{Value: name}})...)
	}

	first, err := report.Typed(pipe)
	if err != nil {
		t.Fatalf("Typed: %v", err)
	}
	for i := range 20 {
		again, err := report.Typed(pipe)
		if err != nil {
			t.Fatalf("Typed, call %d: %v", i+2, err)
		}
		if diff := cmp.Diff(string(first), string(again)); diff != "" {
			t.Fatalf("call %d differs from the first (-first +again):\n%s", i+2, diff)
		}
	}
}

type entry struct {
	name  string
	value model.Variable
}

func vars(entries ...entry) model.Variables {
	out := model.Variables{Values: make(map[string]model.Variable, len(entries))}
	for _, e := range entries {
		out.Order = append(out.Order, e.name)
		out.Values[e.name] = e.value
	}

	return out
}

func entriesOf(v model.Variables) []entry {
	out := make([]entry, 0, len(v.Order))
	for _, name := range v.Order {
		out = append(out, entry{name, v.Values[name]})
	}

	return out
}

func jobs(names ...string) map[string]*model.Job {
	out := make(map[string]*model.Job, len(names))
	for _, name := range names {
		out[name] = &model.Job{Name: name}
	}

	return out
}
