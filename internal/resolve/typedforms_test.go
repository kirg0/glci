package resolve_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/schema"
)

const retryWhenValueCount = 53

func retryWhenValues(t *testing.T) []string {
	t.Helper()

	k, ok := schema.New().Lookup("job.retry.when")
	if !ok {
		t.Fatal("job.retry.when is not in the dictionary")
	}

	return k.Values
}

func typeBody(t *testing.T, src string) ([]string, int) {
	t.Helper()

	parsed, diags := resolve.Parse("ci.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("parse: %v", diags.Error())
	}
	_, got := runTyped(t, "ci.yml", parsed.Body, typedOptions{})

	return typedTexts(got), got.Len()
}

func TestRetryWhenAcceptsEveryListedValue(t *testing.T) {
	t.Parallel()

	values := retryWhenValues(t)
	if len(values) != retryWhenValueCount {
		t.Fatalf("job:retry:when lists %d values, want %d (52 failure reasons and always)", len(values), retryWhenValueCount)
	}
	if !slices.Contains(values, "always") {
		t.Error("job:retry:when does not list always")
	}

	for _, v := range values {
		for _, shape := range []string{"scalar", "list"} {
			arg := v
			if shape == "list" {
				arg = "[" + v + "]"
			}
			texts, n := typeBody(t, "build:\n  script: [make]\n  retry: {max: 1, when: "+arg+"}\n")
			if n != 0 {
				t.Errorf("%s %s is refused: %v", shape, v, texts)
			}
		}
	}

	all := "[" + strings.Join(values, ", ") + "]"
	if texts, n := typeBody(t, "build:\n  script: [make]\n  retry: {max: 1, when: "+all+"}\n"); n != 0 {
		t.Errorf("the whole list at once is refused: %v", texts)
	}
}

func TestRetryWhenOfAnIntegerIsNotInTheList(t *testing.T) {
	t.Parallel()

	texts, _ := typeBody(t, "build:\n  script: [make]\n  retry: {max: 1, when: 1}\n")
	if len(texts) == 0 {
		t.Fatal("retry when: 1 is accepted")
	}
	if !slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, "not included in the list") }) {
		t.Errorf("no sentence says the value is not included in the list: %v", texts)
	}
}

func TestJobRulesExistsOfAStringMatchesTheFile(t *testing.T) {
	t.Parallel()

	const src = "build:\n  script: [make]\n  rules:\n    - exists: Dockerfile\n"

	cases := []struct {
		name string
		tree fakeTree
		want bool
	}{
		{name: "the file is in the tree", tree: fakeTree{"Dockerfile", "main.go"}, want: true},
		{name: "the file is not in the tree", tree: fakeTree{"main.go"}, want: false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			st := jobRulesState(t, jobRulesCase{Src: src})
			opts := resolve.JobRulesOptions{Exists: func() *rules.Exists { return rules.NewExists(c.tree, "") }}
			if diags := runPhase(t, resolve.NewJobRulesPhase(opts), st); !diags.IsEmpty() {
				t.Fatalf("phase 11 reported: %v", diags.Error())
			}
			if len(st.Jobs) != 1 {
				t.Fatalf("State.Jobs holds %d entries, want 1", len(st.Jobs))
			}
			if got := st.Jobs[0].Included; got != c.want {
				t.Errorf("Included = %v, want %v (decision %+v, err %v)", got, c.want, st.Jobs[0].Decision, st.Jobs[0].Err)
			}
		})
	}
}
