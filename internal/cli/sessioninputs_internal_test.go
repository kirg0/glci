package cli

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/tui"
)

func TestSessionInputs(t *testing.T) {
	t.Parallel()
	table := []struct {
		name string
		in   []tui.Answer
		want map[string]string
		why  string
	}{
		{"nil", nil, nil, "no answers, no inputs"},
		{"session input", []tui.Answer{{Store: "session", Field: "inputs.count", Value: "5"}}, map[string]string{"count": "5"}, "ADR-0297 D2: a session answer of an inputs. field is an input answer"},
		{"two inputs", []tui.Answer{{Store: "session", Field: "inputs.b", Value: "2"}, {Store: "session", Field: "inputs.a", Value: "1"}}, map[string]string{"a": "1", "b": "2"}, "one entry per name"},
		{"variables are not inputs", []tui.Answer{{Store: "session", Field: "ZZZ_A", Value: "v"}, {Store: "session", Field: "@master_password", Value: "v"}}, nil, "a field without the prefix is no input"},
		{"prefix without a name dropped", []tui.Answer{{Store: "session", Field: "inputs.", Value: "v"}}, nil, "an empty name never reaches the source"},
		{"prefix is case sensitive", []tui.Answer{{Store: "session", Field: "Inputs.count", Value: "v"}}, nil, "only the exact prefix counts"},
		{"other stores dropped", []tui.Answer{{Store: "config", Field: "inputs.a", Value: "v"}, {Store: "secrets", Field: "inputs.b", Value: "v"}, {Store: "local", Field: "inputs.c", Value: "v"}, {Store: "", Field: "inputs.d", Value: "v"}, {Store: "session", Field: "inputs.e", Value: "v"}}, map[string]string{"e": "v"}, "ADR-0297 D2: an input answer lives in the session only"},
		{"value kept verbatim", []tui.Answer{{Store: "session", Field: "inputs.a", Value: " [\"x\"] "}}, map[string]string{"a": " [\"x\"] "}, "the text is not trimmed or parsed here: phase 3b reads it"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := sessionInputs(c.in)
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("why: %s\ninputs (-want +got):\n%s", c.why, diff)
			}
			if again := sessionInputs(c.in); !cmp.Equal(got, again) {
				t.Errorf("a second call differs:\n%s", cmp.Diff(got, again))
			}
		})
	}
}

func TestSessionVarsTakeNoInputAnswer(t *testing.T) {
	t.Parallel()

	in := []tui.Answer{
		{Store: "session", Field: "inputs.count", Value: "5"},
		{Store: "secrets", Field: "inputs.stage", Value: "build"},
		{Store: "session", Field: "ZZZ_KEEP", Value: "v"},
	}

	got := sessionVars(in)

	if len(got) != 1 || got[0].Name != "ZZZ_KEEP" {
		t.Fatalf("sessionVars = %+v, want ZZZ_KEEP alone", got)
	}
	for _, v := range got {
		if v.Name == "inputs.count" || v.Name == "inputs.stage" || v.Name == "count" || v.Name == "stage" {
			t.Errorf("sessionVars carried the input answer %q: an input is no variable", v.Name)
		}
	}
}
