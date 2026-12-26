package resolve_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
)

func TestJobRulesJobFacts(t *testing.T) {
	t.Parallel()

	runJobRulesTable(t, loadJobRulesCases(t, "../../testdata/jobrules/jobfacts.yaml", false))
}

func TestJobRulesRecordsTheValueOfAJobFact(t *testing.T) {
	t.Parallel()

	st := jobRulesState(t, jobRulesCase{Src: "" +
		"build:\n" +
		"  script: [make]\n" +
		"  rules:\n" +
		"    - if: $CI_JOB_NAME == \"zzz\" || $CI_JOB_ID\n" +
		"    - if: $CI_JOB_STAGE\n"})
	if diags := runPhase(t, resolve.NewJobRulesPhase(resolve.JobRulesOptions{}), st); !diags.IsEmpty() {
		t.Fatalf("phase 11 reported: %v", diagMessages(diags))
	}

	got := map[string]model.ConditionVariable{}
	for _, ev := range resolvedJobNamed(t, st.Jobs, "build").Decision.Evaluations {
		for _, cv := range ev.Variables {
			got[cv.Name] = cv
		}
	}
	want := map[string]model.ConditionVariable{
		"CI_JOB_NAME":  {Name: "CI_JOB_NAME", Defined: true, Value: "build"},
		"CI_JOB_ID":    {Name: "CI_JOB_ID"},
		"CI_JOB_STAGE": {Name: "CI_JOB_STAGE", Defined: true, Value: "test"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("variables of the conditions (-want +got):\n%s", diff)
	}
}

func TestJobRulesExistsPathTakesTheJobName(t *testing.T) {
	t.Parallel()

	st := jobRulesState(t, jobRulesCase{Src: "" +
		"build:\n" +
		"  script: [make]\n" +
		"  rules:\n" +
		"    - exists: [\"src/$CI_JOB_NAME.go\"]\n" +
		"docs:\n" +
		"  script: [make]\n" +
		"  rules:\n" +
		"    - exists: [\"src/$CI_JOB_NAME.go\"]\n"})
	tree := fakeTree{"src/build.go"}
	opts := resolve.JobRulesOptions{Exists: func() *rules.Exists { return rules.NewExists(tree, "") }}
	if diags := runPhase(t, resolve.NewJobRulesPhase(opts), st); !diags.IsEmpty() {
		t.Fatalf("phase 11 reported: %v", diagMessages(diags))
	}

	got := map[string]bool{}
	for _, rj := range st.Jobs {
		got[rj.Name] = rj.Included
	}
	if diff := cmp.Diff(map[string]bool{"build": true, "docs": false}, got); diff != "" {
		t.Errorf("included (-want +got):\n%s", diff)
	}
}
