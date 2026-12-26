package vars

import (
	"slices"
	"testing"
)

func TestPredefinedWarningsDoNotDependOnTheBuildOrder(t *testing.T) {
	t.Parallel()

	names := []string{"CI_DEFAULT_BRANCH", "CI_DEFAULT_BRANCH_SLUG", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "CI_COMMIT_REF_NAME"}
	build := func(order []string) map[string]int {
		s := newSynth(Facts{Profile: Profile{Source: "merge_request_event", Ref: "feature/x"}})
		out := map[string]int{}
		for _, name := range order {
			out[name] = len(s.get(name).Warnings.Errs)
		}

		return out
	}

	backwards := slices.Clone(names)
	slices.Reverse(backwards)
	for _, order := range [][]string{names, backwards} {
		got := build(order)
		for _, name := range names {
			want := 1
			if name == "CI_COMMIT_REF_NAME" {
				want = 0
			}
			if got[name] != want {
				t.Errorf("built as %q: %s carries %d warnings, want %d", order, name, got[name], want)
			}
		}
	}
}
