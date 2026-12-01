package gitctx_test

import (
	"testing"

	"github.com/kirg0/glci/internal/gitctx"
)

func TestZeroValuesClaimNothing(t *testing.T) {
	t.Parallel()

	var state gitctx.ValueState
	if state != gitctx.ValueUnknown {
		t.Errorf("the zero ValueState is %s, want unknown", state)
	}
	var flag gitctx.Flag
	if flag != gitctx.FlagUnknown {
		t.Errorf("the zero Flag is %s, want unknown", flag)
	}
	var v gitctx.Value
	if v.OK() {
		t.Error("the zero Value reports itself present")
	}
	if v.Text != "" {
		t.Errorf("the zero Value carries the text %q", v.Text)
	}
	var s gitctx.Shallow
	if s.Incomplete != gitctx.FlagUnknown {
		t.Errorf("the zero Shallow says %s, want unknown", s.Incomplete)
	}
	for _, sign := range []gitctx.ShallowSign{gitctx.ShallowDepth, gitctx.ShallowBare, gitctx.ShallowNoDefaultBranch} {
		if s.Has(sign) {
			t.Errorf("the zero Shallow carries the sign %s", sign)
		}
	}
	if gitctx.ShallowDepth == 0 {
		t.Error("ShallowDepth is the zero ShallowSign; an unset sign would read as a depth limit")
	}
}

func TestConstructorsCarryStateAndReason(t *testing.T) {
	t.Parallel()

	present := gitctx.Present("main")
	if !present.OK() || present.State != gitctx.ValuePresent || present.Text != "main" || present.Reason != "" {
		t.Errorf("Present(\"main\") = %+v", present)
	}
	absent := gitctx.Absent("no tag points at HEAD")
	if absent.OK() || absent.State != gitctx.ValueAbsent || absent.Text != "" || absent.Reason == "" {
		t.Errorf("Absent(...) = %+v", absent)
	}
	unknown := gitctx.Unknown("git did not run")
	if unknown.OK() || unknown.State != gitctx.ValueUnknown || unknown.Text != "" || unknown.Reason == "" {
		t.Errorf("Unknown(...) = %+v", unknown)
	}
	if got := present.String(); got != "main" {
		t.Errorf("Value.String() = %q, want the text", got)
	}
	if got := absent.String(); got != "" {
		t.Errorf("a value that is not there renders as %q, want the empty string rather than its reason", got)
	}
}

func TestStatesRenderForDiagnostics(t *testing.T) {
	t.Parallel()

	states := map[gitctx.ValueState]string{
		gitctx.ValueUnknown:  "unknown",
		gitctx.ValuePresent:  "present",
		gitctx.ValueAbsent:   "absent",
		gitctx.ValueState(9): "invalid",
	}
	for state, want := range states {
		if got := state.String(); got != want {
			t.Errorf("ValueState(%d).String() = %q, want %q", state, got, want)
		}
	}

	flags := map[gitctx.Flag]string{
		gitctx.FlagUnknown: "unknown",
		gitctx.FlagYes:     "yes",
		gitctx.FlagNo:      "no",
		gitctx.Flag(9):     "invalid",
	}
	for flag, want := range flags {
		if got := flag.String(); got != want {
			t.Errorf("Flag(%d).String() = %q, want %q", flag, got, want)
		}
	}

	signs := map[gitctx.ShallowSign]string{
		gitctx.ShallowDepth:           "shallow-repository",
		gitctx.ShallowBare:            "bare-repository",
		gitctx.ShallowNoDefaultBranch: "no-default-branch",
		gitctx.ShallowSign(0):         "invalid",
		gitctx.ShallowSign(9):         "invalid",
	}
	for sign, want := range signs {
		if got := sign.String(); got != want {
			t.Errorf("ShallowSign(%d).String() = %q, want %q", sign, got, want)
		}
	}
}

func TestShallowHasFindsEverySignItWasGiven(t *testing.T) {
	t.Parallel()

	all := []gitctx.ShallowSign{gitctx.ShallowDepth, gitctx.ShallowBare, gitctx.ShallowNoDefaultBranch}
	cases := []struct {
		name  string
		signs []gitctx.ShallowSign
	}{
		{name: "none"},
		{name: "depth", signs: []gitctx.ShallowSign{gitctx.ShallowDepth}},
		{name: "bare", signs: []gitctx.ShallowSign{gitctx.ShallowBare}},
		{name: "no_default_branch", signs: []gitctx.ShallowSign{gitctx.ShallowNoDefaultBranch}},
		{name: "depth_and_no_default_branch", signs: []gitctx.ShallowSign{gitctx.ShallowDepth, gitctx.ShallowNoDefaultBranch}},
		{name: "all", signs: all},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := gitctx.Shallow{Incomplete: gitctx.FlagYes, Signs: tc.signs}
			for _, sign := range all {
				wantHas := false
				for _, held := range tc.signs {
					if held == sign {
						wantHas = true
					}
				}
				if got := s.Has(sign); got != wantHas {
					t.Errorf("Has(%s) = %v, want %v for signs %s", sign, got, wantHas, renderSigns(tc.signs))
				}
			}
		})
	}
}
