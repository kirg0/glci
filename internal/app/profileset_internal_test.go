package app

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestForkedProfileCarriesItsOwnVariables(t *testing.T) {
	t.Parallel()

	opts := LintOptions{
		File: ".gitlab-ci.yml",
		Root: writeProfileRepo(t, map[string]string{
			".gitlab-ci.yml": "include:\n  - local: a.yml\nbuild:\n  script: [echo $WHICH]\n",
			"a.yml":          "job_a:\n  script: [make a]\n",
			".glci/config.yml": "profiles:\n" +
				"  first:\n    source: push\n    ref: main\n    variables:\n      WHICH: a\n" +
				"  second:\n    source: web\n    ref: develop\n    variables:\n      WHICH: b\n",
		}),
		NoGit:   true,
		Environ: []string{},
	}
	got, err := ResolveProfiles(context.Background(), "lint", opts, []ProfileInput{{Profile: "first"}, {Profile: "second"}}, fixedEmitter())
	if err != nil {
		t.Fatalf("ResolveProfiles: %v", err)
	}
	if !got.Invariant || got.Resolves != 1 {
		t.Fatalf("Invariant = %v, Resolves = %d; the fixture is meant to be resolved once", got.Invariant, got.Resolves)
	}

	type seen struct {
		Which, Source, Branch string
	}
	want := []seen{
		{Which: "a", Source: "push", Branch: "main"},
		{Which: "b", Source: "web", Branch: "develop"},
	}
	var gotSeen []seen
	for _, p := range got.Profiles {
		if p.Result.variables == nil {
			t.Fatalf("profile %s: no variables", p.Profile.Profile)
		}
		c := p.Result.variables.collection()
		var s seen
		if v, ok := c.Lookup("WHICH"); ok {
			s.Which = v.Value
		}
		if v, ok := c.Lookup("CI_PIPELINE_SOURCE"); ok {
			s.Source = v.Value
		}
		if v, ok := c.Lookup("CI_COMMIT_BRANCH"); ok {
			s.Branch = v.Value
		}
		gotSeen = append(gotSeen, s)
	}
	if diff := cmp.Diff(want, gotSeen); diff != "" {
		t.Errorf("variables of the profiles (-want +got):\n%s\nthe second profile is forked from the first; "+
			"phases 9-12 read its own collection", diff)
	}
}
