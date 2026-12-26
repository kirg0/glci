package app_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/profile"
	"github.com/kirg0/glci/internal/vars"
)

func TestNamedProfileLiesOverTheFlags(t *testing.T) {
	t.Parallel()

	flags := app.ProfileInput{
		Profile: "mr-to-main",
		Named:   true,
		Source:  "push",
		Ref:     "main",
		BaseRef: "develop",
		Changed: []string{"src/flag.go"},
	}
	tagFlags := app.ProfileInput{Profile: "p", Named: true, Ref: "v1", RefTag: true}

	tests := []struct {
		name  string
		p     profile.Profile
		flags app.ProfileInput
		want  app.ProfileInput
		why   string
	}{
		{name: "a profile that states nothing leaves the flags",
			p: profile.Profile{Name: "mr-to-main"}, flags: flags,
			want: app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "push", Ref: "main",
				BaseRef: "develop", Changed: []string{"src/flag.go"}},
			why: "ADR-0250 D2: the flags decide what the profile does not state"},
		{name: "source over --source",
			p: profile.Profile{Name: "mr-to-main", Source: "merge_request_event"}, flags: flags,
			want: app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "merge_request_event", SourceOrigin: `profile "mr-to-main"`, Ref: "main",
				BaseRef: "develop", Changed: []string{"src/flag.go"}},
			why: "ADR-0250 D2: a field stated wins over the flag"},
		{name: "ref before --ref, which stays a link of the chain",
			p: profile.Profile{Name: "mr-to-main", Ref: "feature/x"}, flags: flags,
			want: app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "push", Ref: "main", ProfileRef: "feature/x",
				BaseRef: "develop", Changed: []string{"src/flag.go"}},
			why: "SPEC §11.4: profile ref -> --ref -> environment -> git, ADR-0183 D3"},
		{name: "base_ref over --base-ref",
			p: profile.Profile{Name: "mr-to-main", BaseRef: "origin/main"}, flags: flags,
			want: app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "push", Ref: "main",
				BaseRef: "origin/main", BaseRefOrigin: `profile "mr-to-main"`, Changed: []string{"src/flag.go"}},
			why: "ADR-0250 D2: base_ref of the profile overrides the flag"},
		{name: "changes next to --changed",
			p: profile.Profile{Name: "mr-to-main", Changes: []string{"docs/a.md"}}, flags: flags,
			want: app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "push", Ref: "main", BaseRef: "develop",
				Changes: []string{"docs/a.md"}, Changed: []string{"src/flag.go"}},
			why: "SPEC §12.3: profile changes -> --changed are links of their own"},
		{name: "an empty changes list is kept, not dropped",
			p: profile.Profile{Name: "mr-to-main", Changes: []string{}}, flags: flags,
			want: app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "push", Ref: "main", BaseRef: "develop",
				Changes: []string{}, Changed: []string{"src/flag.go"}},
			why: "ADR-0250 D2: changes: [] states that nothing changed, nil states nothing"},
		{name: "protected stated",
			p: profile.Profile{Name: "mr-to-main", Protected: new(true)}, flags: flags,
			want: app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "push", Ref: "main", Protected: true,
				BaseRef: "develop", Changed: []string{"src/flag.go"}},
			why: "SPEC §7.1: protected of the profile"},
		{name: "protected: false over a protected input",
			p:     profile.Profile{Name: "p", Protected: new(false)},
			flags: app.ProfileInput{Profile: "p", Named: true, Protected: true},
			want:  app.ProfileInput{Profile: "p", Named: true, Protected: false},
			why:   "ADR-0250 D2: protected is three-valued, false stated is a value"},
		{name: "protected unstated keeps the input",
			p:     profile.Profile{Name: "p"},
			flags: app.ProfileInput{Profile: "p", Named: true, Protected: true},
			want:  app.ProfileInput{Profile: "p", Named: true, Protected: true},
			why:   "ADR-0250 D2: nil does not override"},

		{name: "tag unstated keeps --ref refs/tags/",
			p: profile.Profile{Name: "p"}, flags: tagFlags, want: tagFlags,
			why: "ADR-0250 D2: a nil tag does not override --ref refs/tags/x"},
		{name: "tag: false without ref makes --ref refs/tags/ a branch",
			p: profile.Profile{Name: "p", Tag: new(false)}, flags: tagFlags,
			want: app.ProfileInput{Profile: "p", Named: true, Ref: "v1", RefTag: false},
			why:  "ADR-0250 D2: tag stated false is a value"},
		{name: "tag: true marks the ref of --ref",
			p:     profile.Profile{Name: "p", Tag: new(true)},
			flags: app.ProfileInput{Profile: "p", Named: true, Ref: "v1"},
			want:  app.ProfileInput{Profile: "p", Named: true, Ref: "v1", RefTag: true, TagOrigin: `profile "p"`},
			why:   "SPEC §7.1: tag defines CI_COMMIT_TAG"},
		{name: "the profile's ref, a branch, over --ref refs/tags/",
			p: profile.Profile{Name: "p", Ref: "main"}, flags: tagFlags,
			want: app.ProfileInput{Profile: "p", Named: true, Ref: "v1", ProfileRef: "main", RefTag: false},
			why:  "ADR-0250 D2: the ref of the profile is a branch unless the profile says tag"},
		{name: "the profile's ref and tag: true",
			p:     profile.Profile{Name: "p", Ref: "v2", Tag: new(true)},
			flags: app.ProfileInput{Profile: "p", Named: true, Ref: "main"},
			want:  app.ProfileInput{Profile: "p", Named: true, Ref: "main", ProfileRef: "v2", RefTag: true, TagOrigin: `profile "p"`},
			why:   "SPEC §7.1: ref and tag of one profile"},

		{name: "the name of the profile names the run, the flags notwithstanding",
			p:     profile.Profile{Name: "nightly", Source: "schedule", Ref: "main"},
			flags: app.ProfileInput{Profile: "nightly", Named: true, Source: "web", Ref: "topic"},
			want: app.ProfileInput{Profile: "nightly", Named: true, Source: "schedule", SourceOrigin: `profile "nightly"`,
				Ref: "topic", ProfileRef: "main"},
			why: "ADR-0250 D2: CanonicalName of a named profile is its name"},
		{name: "manual reaches the input",
			p:     profile.Profile{Name: "p", Manual: []string{"deploy", "release"}},
			flags: app.ProfileInput{Profile: "p", Named: true},
			want:  app.ProfileInput{Profile: "p", Named: true, Manual: []string{"deploy", "release"}},
			why:   "ADR-0250 D4: manual is delivered; nothing consumes it yet"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := app.NamedProfile(tt.p, tt.flags)
			if len(got.Unset) != 0 {
				t.Errorf("Unset = %v, want none: the profile unsets nothing\nwhy: %s", got.Unset, tt.why)
			}
			got.Unset = nil
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("NamedProfile (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
			if tt.want.Changes == nil && got.Changes != nil {
				t.Errorf("Changes = %#v, want nil\nwhy: %s", got.Changes, tt.why)
			}
			if tt.want.Changes != nil && got.Changes == nil {
				t.Errorf("Changes = nil, want %#v\nwhy: %s", tt.want.Changes, tt.why)
			}
			if name := got.CanonicalName(); name != tt.p.Name {
				t.Errorf("CanonicalName() = %q, want %q\nwhy: %s", name, tt.p.Name, tt.why)
			}
		})
	}
}

func TestNamedProfileVariablesAndUnset(t *testing.T) {
	t.Parallel()

	p := profile.Profile{
		Name:      "mr-to-main",
		Variables: map[string]string{"DEPLOY_ENV": "prod", "CI_MERGE_REQUEST_IID": "42", "EMPTY": ""},
		Unset:     []string{"FOO", "CI_COMMIT_BRANCH"},
	}

	for run := range 2 {
		got := app.NamedProfile(p, app.ProfileInput{Profile: "mr-to-main", Named: true})

		wantVars := []vars.Var{
			{Name: "CI_MERGE_REQUEST_IID", Value: "42", Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "profile mr-to-main"},
			{Name: "DEPLOY_ENV", Value: "prod", Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "profile mr-to-main"},
			{Name: "EMPTY", Value: "", Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "profile mr-to-main"},
		}
		if diff := cmp.Diff(wantVars, got.Variables); diff != "" {
			t.Errorf("run %d: Variables (-want +got):\n%s", run+1, diff)
		}
		wantUnset := []vars.Var{
			{Name: "FOO", Level: vars.LevelProfile, Source: vars.SourceProfile, Origin: "profile mr-to-main"},
			{Name: "CI_COMMIT_BRANCH", Level: vars.LevelProfile, Source: vars.SourceProfile, Origin: "profile mr-to-main"},
		}
		if diff := cmp.Diff(wantUnset, got.Unset); diff != "" {
			t.Errorf("run %d: Unset (-want +got):\n%s", run+1, diff)
		}
	}
}

func TestNamedProfileDoesNotAliasTheProfile(t *testing.T) {
	t.Parallel()

	p := profile.Profile{Name: "p", Changes: []string{"docs/a.md"}, Manual: []string{"deploy"}}
	got := app.NamedProfile(p, app.ProfileInput{})
	got.Changes[0] = "edited"
	got.Manual[0] = "edited"
	if p.Changes[0] != "docs/a.md" || p.Manual[0] != "deploy" {
		t.Errorf("the profile became changes %v, manual %v after the input was edited, want them untouched", p.Changes, p.Manual)
	}
}

func TestFixtureFieldsLieOverTheNamedProfile(t *testing.T) {
	t.Parallel()

	profiles := map[string]profile.Profile{"mr-to-main": {
		Name:    "mr-to-main",
		Source:  "merge_request_event",
		Ref:     "feature/tui",
		BaseRef: "origin/main",
		Unset:   []string{"CI_COMMIT_BRANCH"},
	}}
	flags := app.ProfileInput{Profile: "mr-to-main", Named: true, Ref: "main"}
	profileUnset := []vars.Var{{Name: "CI_COMMIT_BRANCH", Level: vars.LevelProfile, Source: vars.SourceProfile, Origin: "profile mr-to-main"}}

	tests := []struct {
		name      string
		fx        config.Fixture
		source    string
		ref       string
		canonical string
		why       string
	}{
		{name: "a fixture that states nothing keeps the profile and its name",
			fx: config.Fixture{Path: "fixtures/a.yml"}, source: "merge_request_event", ref: "feature/tui",
			canonical: "mr-to-main",
			why:       "ADR-0250 D2: the profile is applied once for the whole fixture set"},
		{name: "the fixture's source over the profile's",
			fx: config.Fixture{Path: "fixtures/a.yml", Source: "schedule"}, source: "schedule", ref: "feature/tui",
			canonical: "src=schedule,ref=feature/tui",
			why:       "ADR-0250 D2: fields of a fixture lie over the profile, and the run is no longer the profile"},
		{name: "the fixture's ref over the profile's",
			fx: config.Fixture{Path: "fixtures/a.yml", Ref: "release"}, source: "merge_request_event", ref: "release",
			canonical: "src=merge_request_event,ref=release",
			why:       "ADR-0250 D2: fields of a fixture lie over the profile"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := app.FixtureProfile(tt.fx, flags, profiles)
			if got.Source != tt.source || got.ProfileRef != tt.ref {
				t.Errorf("source %q, ref %q; want %q, %q\nwhy: %s", got.Source, got.ProfileRef, tt.source, tt.ref, tt.why)
			}
			if got.BaseRef != "origin/main" {
				t.Errorf("BaseRef = %q, want the profile's origin/main: the fixture does not state it\nwhy: %s", got.BaseRef, tt.why)
			}
			if name := got.CanonicalName(); name != tt.canonical {
				t.Errorf("CanonicalName() = %q, want %q\nwhy: %s", name, tt.canonical, tt.why)
			}
			if diff := cmp.Diff(profileUnset, got.Unset); diff != "" {
				t.Errorf("Unset (-profile +got):\n%s\nwhy: the fixture states no unset, the profile's stays", diff)
			}
		})
	}
}

func TestFixtureVariablesMergeIntoTheNamedProfile(t *testing.T) {
	t.Parallel()

	profiles := map[string]profile.Profile{"mr-to-main": {
		Name:      "mr-to-main",
		Variables: map[string]string{"A_KEEP": "kept", "DEPLOY_ENV": "staging", "Z_LAST": "z"},
		Unset:     []string{"CI_COMMIT_BRANCH", "FOO"},
	}}
	flags := app.ProfileInput{Profile: "mr-to-main", Named: true}

	fromProfile := func(name, value string) vars.Var {
		return vars.Var{Name: name, Value: value, Level: vars.LevelProfile, Source: vars.SourceDeclared,
			Origin: "profile mr-to-main"}
	}
	fromFixture := func(name, value string) vars.Var {
		return vars.Var{Name: name, Value: value, Level: vars.LevelProfile, Source: vars.SourceDeclared,
			Origin: "fixture fixtures/a.yml"}
	}
	unsetBy := func(name string) vars.Var {
		return vars.Var{Name: name, Level: vars.LevelProfile, Source: vars.SourceProfile, Origin: "profile mr-to-main"}
	}

	tests := []struct {
		name      string
		entries   []config.FlatVariable
		variables []vars.Var
		unset     []vars.Var
		why       string
	}{
		{name: "no fixture variables keep the profile's",
			variables: []vars.Var{fromProfile("A_KEEP", "kept"), fromProfile("DEPLOY_ENV", "staging"), fromProfile("Z_LAST", "z")},
			unset:     []vars.Var{unsetBy("CI_COMMIT_BRANCH"), unsetBy("FOO")},
			why:       "control: the fixture states no variables"},
		{name: "a fixture variable of another name leaves the profile's",
			entries: []config.FlatVariable{{Name: "EXTRA", Value: "x"}},
			variables: []vars.Var{fromProfile("A_KEEP", "kept"), fromProfile("DEPLOY_ENV", "staging"), fromProfile("Z_LAST", "z"),
				fromFixture("EXTRA", "x")},
			unset: []vars.Var{unsetBy("CI_COMMIT_BRANCH"), unsetBy("FOO")},
			why:   "ADR-0250 D2: by name, as extends merges them (ADR-0244 D4a); a new name goes last"},
		{name: "the same name takes the fixture's value in the profile's place",
			entries:   []config.FlatVariable{{Name: "DEPLOY_ENV", Value: "prod"}},
			variables: []vars.Var{fromProfile("A_KEEP", "kept"), fromFixture("DEPLOY_ENV", "prod"), fromProfile("Z_LAST", "z")},
			unset:     []vars.Var{unsetBy("CI_COMMIT_BRANCH"), unsetBy("FOO")},
			why:       "ADR-0250 D2: the fixture wins per name, the name keeps its place"},
		{name: "a name the profile unsets is set by the fixture",
			entries: []config.FlatVariable{{Name: "FOO", Value: "from-fixture"}},
			variables: []vars.Var{fromProfile("A_KEEP", "kept"), fromProfile("DEPLOY_ENV", "staging"), fromProfile("Z_LAST", "z"),
				fromFixture("FOO", "from-fixture")},
			unset: []vars.Var{unsetBy("CI_COMMIT_BRANCH")},
			why:   "ADR-0250 D2: the fixture wins over the profile's unset of the name"},
		{name: "all three at once, new names in the fixture's order",
			entries: []config.FlatVariable{
				{Name: "NEW_B", Value: "b"}, {Name: "Z_LAST", Value: "fixture-z"},
				{Name: "CI_COMMIT_BRANCH", Value: "main"}, {Name: "NEW_A", Value: "a"},
			},
			variables: []vars.Var{fromProfile("A_KEEP", "kept"), fromProfile("DEPLOY_ENV", "staging"), fromFixture("Z_LAST", "fixture-z"),
				fromFixture("NEW_B", "b"), fromFixture("CI_COMMIT_BRANCH", "main"), fromFixture("NEW_A", "a")},
			unset: []vars.Var{unsetBy("FOO")},
			why:   "ADR-0250 D2: the profile's names keep their place, the fixture-only ones follow in the fixture's order"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fx := config.Fixture{Path: "fixtures/a.yml", Variables: config.FlatVariables{Entries: tt.entries}}
			for run := range 2 {
				got := app.FixtureProfile(fx, flags, profiles)
				if diff := cmp.Diff(tt.variables, got.Variables); diff != "" {
					t.Errorf("run %d: Variables (-want +got):\n%s\nwhy: %s", run+1, diff, tt.why)
				}
				if diff := cmp.Diff(tt.unset, got.Unset); diff != "" {
					t.Errorf("run %d: Unset (-want +got):\n%s\nwhy: %s", run+1, diff, tt.why)
				}
			}
			if p := profiles["mr-to-main"]; len(p.Variables) != 3 || p.Variables["DEPLOY_ENV"] != "staging" || len(p.Unset) != 2 {
				t.Errorf("the profile became variables %v, unset %v after a fixture lay over it, want it untouched",
					p.Variables, p.Unset)
			}
		})
	}
}

func TestOriginOfTheTagFollowsTheLayerThatStatesIt(t *testing.T) {
	t.Parallel()

	profiles := map[string]profile.Profile{"rel": {Name: "rel", Source: "schedule", Tag: new(true)}}
	flags := app.ProfileInput{Profile: "rel", Named: true, Ref: "v1"}
	type origins struct {
		Tag             bool
		SourceOf, TagOf string
	}

	for _, tc := range []struct {
		name string
		fx   config.Fixture
		want origins
	}{
		{name: "the profile states both", fx: config.Fixture{Path: "fx/a.yml"},
			want: origins{Tag: true, SourceOf: `profile "rel"`, TagOf: `profile "rel"`}},
		{name: "a ref of the fixture without tag: drops the tag and its origin",
			fx: config.Fixture{Path: "fx/a.yml", Ref: "main"}, want: origins{SourceOf: `profile "rel"`}},
		{name: "tag: false of the fixture leaves no origin",
			fx: config.Fixture{Path: "fx/a.yml", Tag: new(false)}, want: origins{SourceOf: `profile "rel"`}},
		{name: "source and tag of the fixture name the fixture",
			fx:   config.Fixture{Path: "fx/a.yml", Source: "web", Tag: new(true)},
			want: origins{Tag: true, SourceOf: "fixture fx/a.yml", TagOf: "fixture fx/a.yml"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := app.FixtureProfile(tc.fx, flags, profiles)
			if diff := cmp.Diff(tc.want, origins{got.RefTag, got.SourceOrigin, got.TagOrigin}); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}
