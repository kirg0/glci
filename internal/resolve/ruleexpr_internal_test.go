package resolve

import (
	"testing"

	"github.com/kirg0/glci/internal/schema"
)

func TestRuleParentsStandInTheDictionary(t *testing.T) {
	t.Parallel()

	dict := schema.New()
	for _, path := range ruleParents() {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			parent, ok := dict.Lookup(path)
			if !ok {
				t.Fatalf("%s is not a key of the dictionary; ruleParents names a path keys.yaml does not have", path)
			}

			cond, ok := parent.Child(ifKey)
			if !ok {
				t.Errorf("%s has no child %q in the dictionary", path, ifKey)
			} else if !ruleClause(cond) {
				t.Errorf("%s is not recognised as a clause of a rule", cond.Path)
			}

			when, ok := parent.Child(whenKey)
			if !ok {
				t.Fatalf("%s has no child %q in the dictionary", path, whenKey)
			}
			if len(when.Values) == 0 {
				t.Errorf("%s carries no closed list in the dictionary", when.Path)
			}
			if got := valuesCheck(when); got != checkRules {
				t.Errorf("valuesCheck(%s) = %q, want %q", when.Path, got, checkRules)
			}
		})
	}
}
