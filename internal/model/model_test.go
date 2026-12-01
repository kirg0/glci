package model_test

import (
	"testing"

	"github.com/kiril/glci/internal/model"
)

func TestPosition(t *testing.T) {
	tests := []struct {
		name string
		pos  model.Position
		zero bool
	}{
		{"zero value", model.Position{}, true},
		{"file only", model.At("a.yml", 0, 0), false},
		{"file and line", model.At("a.yml", 3, 0), false},
		{"full", model.At("a.yml", 3, 5), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.pos.IsZero(); got != tt.zero {
				t.Errorf("Position%+v.IsZero() = %v, want %v", tt.pos, got, tt.zero)
			}
		})
	}

	if got := model.At("a.yml", 3, 5); got.File != "a.yml" || got.Line != 3 || got.Col != 5 {
		t.Errorf("At(a.yml, 3, 5) = %+v, want all three fields set", got)
	}
}

func TestInputTypeValid(t *testing.T) {
	for _, tt := range model.InputTypes() {
		if !tt.Valid() {
			t.Errorf("InputType(%q).Valid() = false, want true", tt)
		}
	}
	for _, bad := range []model.InputType{"", "int", "String", "boolean "} {
		if bad.Valid() {
			t.Errorf("InputType(%q).Valid() = true, want false", bad)
		}
	}
}

func TestInputTypesAreTheFourGitLabDeclares(t *testing.T) {
	want := []model.InputType{"string", "number", "boolean", "array"}
	got := model.InputTypes()
	if len(got) != len(want) {
		t.Fatalf("InputTypes() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("InputTypes()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestWhenValid(t *testing.T) {
	for _, w := range model.Whens() {
		if !w.Valid() {
			t.Errorf("When(%q).Valid() = false, want true", w)
		}
	}
	for _, bad := range []model.When{"", "on-success", "Always", "never "} {
		if bad.Valid() {
			t.Errorf("When(%q).Valid() = true, want false", bad)
		}
	}
}

func TestWorkflowWhens(t *testing.T) {
	for _, w := range model.WorkflowWhens() {
		if !w.ValidWorkflow() {
			t.Errorf("When(%q).ValidWorkflow() = false, want true", w)
		}
		if !w.Valid() {
			t.Errorf("When(%q).Valid() = false; every workflow value is also a job value", w)
		}
	}

	for _, w := range []model.When{model.WhenOnSuccess, model.WhenOnFailure, model.WhenManual, model.WhenDelayed} {
		if w.ValidWorkflow() {
			t.Errorf("When(%q).ValidWorkflow() = true, want false", w)
		}
	}
}

func TestAllowFailureRepresentsBothForms(t *testing.T) {
	scalar := model.AllowFailure{Allowed: true}
	if !scalar.Allowed {
		t.Error("allow_failure: true is not representable")
	}
	if scalar.ExitCodes != nil {
		t.Error("the scalar form must leave ExitCodes nil, meaning the key was absent")
	}

	object := model.AllowFailure{ExitCodes: []int{137}}
	if len(object.ExitCodes) != 1 || object.ExitCodes[0] != 137 {
		t.Errorf("allow_failure: {exit_codes: [137]} = %+v, want the code kept", object)
	}
}

func TestParallelMatrixKeepsVariableNames(t *testing.T) {
	p := model.Parallel{
		Matrix: []model.MatrixEntry{{
			Values: map[string][]string{"OS": {"linux", "windows"}, "ARCH": {"amd64"}},
			Order:  []string{"OS", "ARCH"},
		}},
	}

	entry := p.Matrix[0]
	if got := entry.Values["OS"]; len(got) != 2 {
		t.Errorf("matrix OS = %v, want two values", got)
	}
	if got := entry.Values["ARCH"]; len(got) != 1 {
		t.Errorf("matrix ARCH = %v, want one value", got)
	}
	if len(entry.Order) != len(entry.Values) {
		t.Errorf("Order = %v covers %d of %d names", entry.Order, len(entry.Order), len(entry.Values))
	}
}

func TestJobInterruptibleDistinguishesUnset(t *testing.T) {
	no := false
	stated := model.Job{Interruptible: &no}
	silent := model.Job{}

	if silent.Interruptible != nil {
		t.Error("a job that did not state interruptible must leave the field nil")
	}
	if stated.Interruptible == nil || *stated.Interruptible {
		t.Error("interruptible: false must be representable as a stated false")
	}
}

func TestInheritKeepsBothForms(t *testing.T) {
	no := false
	scalar := model.Inherit{Default: &no}
	list := model.Inherit{DefaultKeys: []string{"image", "tags"}}

	if scalar.Default == nil || *scalar.Default {
		t.Error("inherit: {default: false} is not representable")
	}
	if scalar.DefaultKeys != nil {
		t.Error("the scalar form must leave DefaultKeys nil")
	}
	if list.Default != nil {
		t.Error("the list form must leave Default nil, not false")
	}
	if len(list.DefaultKeys) != 2 {
		t.Errorf("inherit: {default: [image, tags]} = %v, want both names", list.DefaultKeys)
	}
}

func TestFilterVariablesAreExpressions(t *testing.T) {
	f := model.Filter{
		Refs:      []string{"main", "tags"},
		Variables: []string{`$FOO == "bar"`},
	}
	if len(f.Variables) != 1 || f.Variables[0] != `$FOO == "bar"` {
		t.Errorf("Filter.Variables = %v, want the whole expression kept", f.Variables)
	}
	if len(f.Refs) != 2 {
		t.Errorf("Filter.Refs = %v, want both refs", f.Refs)
	}
}

func TestVariableKeepsExpand(t *testing.T) {
	no := false
	v := model.Variables{
		Values: map[string]model.Variable{
			"LITERAL": {Value: "costs $100", Expand: &no},
			"PLAIN":   {Value: "hello"},
		},
		Order: []string{"LITERAL", "PLAIN"},
	}

	lit := v.Values["LITERAL"]
	if lit.Expand == nil || *lit.Expand {
		t.Error("expand: false is not representable")
	}
	if plain := v.Values["PLAIN"]; plain.Expand != nil {
		t.Error("a variable that did not state expand must leave the field nil")
	}
	if len(v.Order) != len(v.Values) {
		t.Errorf("Order = %v covers %d of %d names", v.Order, len(v.Order), len(v.Values))
	}
}
