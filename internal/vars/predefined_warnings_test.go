package vars_test

import (
	"slices"
	"testing"

	"github.com/kirg0/glci/internal/vars"
)

func TestPredefinedCarriesTheWarningOfItsGuess(t *testing.T) {
	t.Parallel()

	script := fullClone("title", "2026-01-01T00:00:00+00:00", "a <a@example.com>")
	delete(script, "symbolic-ref --quiet refs/remotes/origin/HEAD")
	facts := vars.Facts{Git: readGit(t, script), Profile: vars.Profile{Source: "merge_request_event", Ref: "feature/x"}}

	res, list := synth(t, facts, vars.MomentRules)

	if len(messagesAbout(list, "CI_DEFAULT_BRANCH could not be determined")) == 0 {
		t.Fatalf("control: the facts must make the branch a guess: %v", list.Errs)
	}
	carried := func(name string) []string {
		var out []string
		for _, e := range predef(t, res, name).Warnings.Errs {
			out = append(out, e.Msg)
		}

		return out
	}
	want := []string{"CI_DEFAULT_BRANCH could not be determined, assuming main"}
	for _, name := range []string{"CI_DEFAULT_BRANCH", "CI_DEFAULT_BRANCH_SLUG", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME"} {
		if got := carried(name); !slices.Equal(got, want) {
			t.Errorf("%s warnings = %q, want %q", name, got, want)
		}
	}
	if got := carried("CI_COMMIT_REF_NAME"); len(got) != 0 {
		t.Errorf("CI_COMMIT_REF_NAME warnings = %q, want none", got)
	}
}
