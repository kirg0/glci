package cli

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/tui"
	"github.com/kiril/glci/internal/vars"
)

func TestSessionVars(t *testing.T) {
	t.Parallel()
	asked := func(name, value string) vars.Var {
		return vars.Var{Name: name, Value: value, Level: vars.LevelCLI, Source: vars.SourceAsked, Origin: "session"}
	}
	table := []struct {
		name string
		in   []tui.Answer
		want []vars.Var
		why  string
	}{
		{"nil", nil, nil, "no answers, no variables"},
		{"session value", []tui.Answer{{Store: "session", Field: "ZZZ_A", Value: "v"}}, []vars.Var{asked("ZZZ_A", "v")}, "ADR-0294 D2: a session answer is a --var level variable"},
		{"order is kept", []tui.Answer{{Store: "session", Field: "ZZZ_B", Value: "2"}, {Store: "session", Field: "ZZZ_A", Value: "1"}}, []vars.Var{asked("ZZZ_B", "2"), asked("ZZZ_A", "1")}, "the form already sorts; sessionVars must not reorder"},
		{"invalid name dropped", []tui.Answer{{Store: "session", Field: "1ZZZ", Value: "v"}, {Store: "session", Field: "ZZZ-A", Value: "v"}, {Store: "session", Field: "", Value: "v"}, {Store: "session", Field: "ZZZ A", Value: "v"}, {Store: "session", Field: "ZZZ_OK", Value: "v"}}, []vars.Var{asked("ZZZ_OK", "v")}, "a field that is no variable name never reaches the chain"},
		{"other stores dropped", []tui.Answer{{Store: "config", Field: "ZZZ_A", Value: "v"}, {Store: "secrets", Field: "ZZZ_B", Value: "v"}, {Store: "local", Field: "ZZZ_C", Value: "v"}, {Store: "zzz", Field: "ZZZ_D", Value: "v"}, {Store: "", Field: "ZZZ_E", Value: "v"}, {Store: "session", Field: "ZZZ_F", Value: "v"}}, []vars.Var{{Name: "ZZZ_B", Value: "v", Level: vars.LevelCLI, Source: vars.SourceAsked, Origin: "secrets"}, asked("ZZZ_F", "v")}, "a value to be saved is supplied too: until the store opens it lives in the session only"},
		{"value kept verbatim", []tui.Answer{{Store: "session", Field: "ZZZ_A", Value: " a=b\tc "}}, []vars.Var{asked("ZZZ_A", " a=b\tc ")}, "a value is not trimmed or parsed"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := sessionVars(c.in)
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("why: %s\nvars (-want +got):\n%s", c.why, diff)
			}
			if again := sessionVars(c.in); !cmp.Equal(got, again) {
				t.Errorf("a second call differs:\n%s", cmp.Diff(got, again))
			}
		})
	}
}
