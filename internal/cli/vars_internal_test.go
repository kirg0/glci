package cli

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/vars"
)

func cliVar(name, value string) vars.Var {
	return vars.Var{
		Name:   name,
		Value:  value,
		Level:  vars.LevelCLI,
		Source: vars.SourceFlag,
		Origin: vars.LevelCLI.String(),
	}
}

func TestVarValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want []vars.Var
	}{
		{"none", nil, nil},
		{"one", []string{"A=1"}, []vars.Var{cliVar("A", "1")}},
		{"order is kept", []string{"Z=1", "A=2"}, []vars.Var{cliVar("Z", "1"), cliVar("A", "2")}},
		{"split on the first equals", []string{"OPTS=a=b=c"}, []vars.Var{cliVar("OPTS", "a=b=c")}},
		{"empty value", []string{"E="}, []vars.Var{cliVar("E", "")}},
		{"value keeps its spaces", []string{"S= a b "}, []vars.Var{cliVar("S", " a b ")}},
		{"value keeps its quotes", []string{`Q="x"`}, []vars.Var{cliVar("Q", `"x"`)}},
		{"value is a template, not expanded here", []string{"R=$B${C}%D%"}, []vars.Var{cliVar("R", "$B${C}%D%")}},
		{"a repeated name is passed twice", []string{"A=1", "A=2"}, []vars.Var{cliVar("A", "1"), cliVar("A", "2")}},
		{"underscore and digits", []string{"_X9=1"}, []vars.Var{cliVar("_X9", "1")}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := varValues(tt.args)
			if err != nil {
				t.Fatalf("varValues(%q) = %v, want no error", tt.args, err)
			}
			if diff := cmp.Diff(tt.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("varValues(%q) (-want +got):\n%s", tt.args, diff)
			}
		})
	}
}

func TestVarValuesRefusesAMalformedArgument(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		bad  string
	}{
		{"no equals", []string{"A"}, "A"},
		{"empty argument", []string{""}, ""},
		{"empty name", []string{"=x"}, "=x"},
		{"name starting with a digit", []string{"1A=x"}, "1A=x"},
		{"name with a dash", []string{"A-B=x"}, "A-B=x"},
		{"name with a leading space", []string{" A=x"}, " A=x"},
		{"name with a trailing space", []string{"A =x"}, "A =x"},
		{"name with a dot", []string{"a.b=x"}, "a.b=x"},
		{"a bad one after good ones", []string{"A=1", "B=2", "3C=3"}, "3C=3"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := varValues(tt.args)
			if err == nil {
				t.Fatalf("varValues(%q) = %v, want a usage error", tt.args, got)
			}
			if got != nil {
				t.Errorf("varValues(%q) also returned %v, want nothing", tt.args, got)
			}
			var usage UsageError
			if !errors.As(err, &usage) {
				t.Errorf("varValues(%q) = %T, want UsageError", tt.args, err)
			}
			if code := Report(io.Discard, err); code != 3 {
				t.Errorf("exit code = %d, want 3", code)
			}
			if want := "--var"; !strings.Contains(err.Error(), want) {
				t.Errorf("message = %q, want it to name %s", err.Error(), want)
			}
			if quoted := `"` + tt.bad + `"`; !strings.Contains(err.Error(), quoted) {
				t.Errorf("message = %q, want it to quote the argument %s", err.Error(), quoted)
			}
		})
	}
}
