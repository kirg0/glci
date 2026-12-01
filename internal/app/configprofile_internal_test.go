package app

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/errs"
)

const twoProfiles = "profiles:\n  b:\n    source: push\n  a:\n    source: web\n"

type loadedError struct {
	Code, Msg, Hint string
	Pos             errs.Position
}

func loadedErrors(list errs.List) []loadedError {
	var out []loadedError
	for _, e := range list.Errs {
		out = append(out, loadedError{Code: e.Code, Msg: e.Msg, Hint: e.Hint, Pos: e.Pos})
	}

	return out
}

func TestLoadConfigRefusesAProfileNameItDoesNotDefine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		config   string
		profile  string
		want     []loadedError
		profiles []string
		why      string
	}{
		{name: "a name no profile carries lists the defined ones, sorted",
			config: twoProfiles, profile: "nope",
			want: []loadedError{{Msg: `profile "nope" is not defined in .glci/config.yml`,
				Hint: "Profiles defined there: a, b."}},
			profiles: []string{"a", "b"},
			why:      "ADR-0250 D1: an unknown name is an environment error with the names to choose from"},
		{name: "a name with no config.yml gives no hint",
			profile: "nope",
			want:    []loadedError{{Msg: `profile "nope" is not defined in .glci/config.yml`}},
			why:     "ADR-0250 D1: there is nothing to list"},
		{name: "a config.yml without profiles gives no hint",
			config: "checks:\n  skip: []\n", profile: "nope",
			want: []loadedError{{Msg: `profile "nope" is not defined in .glci/config.yml`}},
			why:  "ADR-0250 D1: there is nothing to list"},
		{name: "a defined name",
			config: twoProfiles, profile: "a", profiles: []string{"a", "b"},
			why: "ADR-0250 D1: a defined profile is applied"},
		{name: "default without a definition is the implicit profile",
			config: twoProfiles, profile: "default", profiles: []string{"a", "b"},
			why: "ADR-0250 D1: default needs no definition"},
		{name: "default without config.yml is the implicit profile",
			profile: "default",
			why:     "ADR-0250 D1: default needs no definition"},
		{name: "default defined is a profile like any other",
			config: "profiles:\n  default:\n    source: web\n", profile: "default", profiles: []string{"default"},
			why: "SPEC §7.1: the example defines default"},
		{name: "a name that differs in case is another name",
			config: twoProfiles, profile: "A",
			want: []loadedError{{Msg: `profile "A" is not defined in .glci/config.yml`,
				Hint: "Profiles defined there: a, b."}},
			profiles: []string{"a", "b"},
			why:      "ADR-0250 D1: names are compared as written"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": "build:\n  script: make\n"}
			if tt.config != "" {
				files[".glci/config.yml"] = tt.config
			}
			root := writeProfileRepo(t, files)
			opts := LintOptions{Root: root, NoGit: true, ProfileInput: ProfileInput{Profile: tt.profile}}

			for run := range 2 {
				_, profiles, list := loadConfig(context.Background(), root, opts)
				if diff := cmp.Diff(tt.want, loadedErrors(list)); diff != "" {
					t.Errorf("run %d: errors (-want +got):\n%s\nwhy: %s", run+1, diff, tt.why)
				}
				if got := slices.Sorted(maps.Keys(profiles)); !slices.Equal(got, tt.profiles) {
					t.Errorf("run %d: profiles = %v, want %v\nwhy: %s", run+1, got, tt.profiles, tt.why)
				}
			}
		})
	}
}

func TestLoadConfigLeavesABrokenProfileToItsOwnError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		config  string
		profile string
		why     string
	}{
		{name: "a missing parent",
			config: "profiles:\n  ok:\n    source: push\n  broken:\n    extends: absent\n", profile: "broken",
			why: "ADR-0250 D1: a profile dropped by a broken extends is defined; its error is the extends error"},
		{name: "a cycle",
			config: "profiles:\n  alpha:\n    extends: bravo\n  bravo:\n    extends: alpha\n", profile: "alpha",
			why: "ADR-0250 D1: a profile dropped by a cycle is defined; its error is the cycle"},
		{name: "a config.yml that does not parse",
			config: "profiles: [\n", profile: "nope",
			why: "ADR-0250 D1: an unread config.yml says nothing about which names it defines"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeProfileRepo(t, map[string]string{
				".gitlab-ci.yml":   "build:\n  script: make\n",
				".glci/config.yml": tt.config,
			})
			_, _, control := loadConfig(context.Background(), root, LintOptions{Root: root, NoGit: true, ProfileInput: ProfileInput{Profile: defaultProfile}})
			if control.IsEmpty() {
				t.Fatalf("the control load under the default profile reports nothing; the fixture must be broken\nwhy: %s", tt.why)
			}
			_, _, got := loadConfig(context.Background(), root, LintOptions{Root: root, NoGit: true, ProfileInput: ProfileInput{Profile: tt.profile}})

			if diff := cmp.Diff(loadedErrors(control), loadedErrors(got)); diff != "" {
				t.Errorf("errors under --profile %s (-default +got):\n%s\nwhy: %s", tt.profile, diff, tt.why)
			}
			for _, e := range got.Errs {
				if strings.Contains(e.Msg, "is not defined in") {
					t.Errorf("error %q, want none naming the profile undefined\nwhy: %s", e.Msg, tt.why)
				}
			}
		})
	}
}
