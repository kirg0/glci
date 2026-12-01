package resolve

import (
	"testing"

	"github.com/kirg0/glci/internal/vars"
)

func TestNestedIncludesInheritTheCollectionByForm(t *testing.T) {
	t.Parallel()

	env := ConfigVariables(func() vars.Collection {
		return vars.NewCollection([]vars.Var{{Name: "A", Value: "a", Level: vars.LevelPredefined}})
	})
	tests := []struct {
		form     Form
		inherits bool
	}{
		{FormLocal, true},
		{FormProject, true},
		{FormComponent, true},
		{FormRemote, false},
		{FormTemplate, false},
	}
	if len(tests) != len(forms()) {
		t.Fatalf("the table covers %d forms, the lookup has %d: state the rule for every form", len(tests), len(forms()))
	}
	for _, tt := range tests {
		t.Run(string(tt.form), func(t *testing.T) {
			t.Parallel()

			got := nestedVariables(tt.form, env).get()
			_, has := got.Value("A")
			if has != tt.inherits {
				t.Errorf("nestedVariables(%s) holds A: %v, want %v", tt.form, has, tt.inherits)
			}
			if !tt.inherits && got.Len() != 0 {
				t.Errorf("nestedVariables(%s) holds %d variables, want an empty collection", tt.form, got.Len())
			}
		})
	}
}
