package app_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/profile"
	"github.com/kirg0/glci/internal/vars"
)

func TestFixtureProfile(t *testing.T) {
	t.Parallel()

	flags := app.ProfileInput{
		Profile: "default",
		Source:  "push",
		Ref:     "main",
		BaseRef: "develop",
		Changed: []string{"src/flag.go"},
	}
	tagFlags := app.ProfileInput{Profile: "default", Ref: "v1", RefTag: true}

	tests := []struct {
		name  string
		fx    config.Fixture
		flags app.ProfileInput
		want  app.ProfileInput
	}{
		{name: "a fixture that sets nothing leaves the flags",
			fx: config.Fixture{Path: "fixtures/a.yml"}, flags: flags, want: flags},
		{name: "source over --source",
			fx: config.Fixture{Path: "fixtures/a.yml", Source: "merge_request_event"}, flags: flags,
			want: app.ProfileInput{Profile: "default", Source: "merge_request_event", SourceOrigin: "fixture fixtures/a.yml", Ref: "main",
				BaseRef: "develop", Changed: []string{"src/flag.go"}}},
		{name: "ref before --ref, which stays for the chain",
			fx: config.Fixture{Path: "fixtures/a.yml", Ref: "feature/x"}, flags: flags,
			want: app.ProfileInput{Profile: "default", Source: "push", Ref: "main", ProfileRef: "feature/x",
				BaseRef: "develop", Changed: []string{"src/flag.go"}}},
		{name: "base_ref over --base-ref",
			fx: config.Fixture{Path: "fixtures/a.yml", BaseRef: "origin/main"}, flags: flags,
			want: app.ProfileInput{Profile: "default", Source: "push", Ref: "main",
				BaseRef: "origin/main", BaseRefOrigin: "fixture fixtures/a.yml", Changed: []string{"src/flag.go"}}},
		{name: "protected has no flag",
			fx: config.Fixture{Path: "fixtures/a.yml", Protected: new(true)}, flags: flags,
			want: app.ProfileInput{Profile: "default", Source: "push", Ref: "main", Protected: true,
				BaseRef: "develop", Changed: []string{"src/flag.go"}}},
		{name: "changes next to --changed",
			fx: config.Fixture{Path: "fixtures/a.yml", Changes: []string{"docs/a.md"}}, flags: flags,
			want: app.ProfileInput{Profile: "default", Source: "push", Ref: "main", BaseRef: "develop",
				Changes: []string{"docs/a.md"}, Changed: []string{"src/flag.go"}}},
		{name: "an empty changes list is kept, not dropped",
			fx: config.Fixture{Path: "fixtures/a.yml", Changes: []string{}}, flags: flags,
			want: app.ProfileInput{Profile: "default", Source: "push", Ref: "main", BaseRef: "develop",
				Changes: []string{}, Changed: []string{"src/flag.go"}}},

		{name: "the fixture's ref, a tag",
			fx: config.Fixture{Path: "fixtures/a.yml", Ref: "v2", Tag: new(true)}, flags: app.ProfileInput{Ref: "main"},
			want: app.ProfileInput{Ref: "main", ProfileRef: "v2", RefTag: true, TagOrigin: "fixture fixtures/a.yml"}},
		{name: "the fixture's ref, a branch, over --ref refs/tags/",
			fx: config.Fixture{Path: "fixtures/a.yml", Ref: "main"}, flags: tagFlags,
			want: app.ProfileInput{Profile: "default", Ref: "v1", ProfileRef: "main", RefTag: false}},
		{name: "tag: marks the ref of --ref",
			fx: config.Fixture{Path: "fixtures/a.yml", Tag: new(true)}, flags: app.ProfileInput{Ref: "v1"},
			want: app.ProfileInput{Ref: "v1", RefTag: true, TagOrigin: "fixture fixtures/a.yml"}},
		{name: "no tag: keeps --ref refs/tags/",
			fx: config.Fixture{Path: "fixtures/a.yml"}, flags: tagFlags, want: tagFlags},

		{name: "tag: false without ref: makes --ref refs/tags/ a branch",
			fx: config.Fixture{Path: "fixtures/a.yml", Tag: new(false)}, flags: tagFlags,
			want: app.ProfileInput{Profile: "default", Ref: "v1", RefTag: false}},
		{name: "tag: true without ref: over --ref refs/tags/ stays a tag",
			fx: config.Fixture{Path: "fixtures/a.yml", Tag: new(true)}, flags: tagFlags,
			want: app.ProfileInput{Profile: "default", Ref: "v1", RefTag: true, TagOrigin: "fixture fixtures/a.yml"}},
		{name: "tag: false with the fixture's ref over --ref refs/tags/",
			fx: config.Fixture{Path: "fixtures/a.yml", Ref: "v2", Tag: new(false)}, flags: tagFlags,
			want: app.ProfileInput{Profile: "default", Ref: "v1", ProfileRef: "v2", RefTag: false}},
		{name: "tag: false and no --ref is a branch",
			fx: config.Fixture{Path: "fixtures/a.yml", Tag: new(false)}, flags: app.ProfileInput{Ref: "main"},
			want: app.ProfileInput{Ref: "main", RefTag: false}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := app.FixtureProfile(tt.fx, tt.flags, nil)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("FixtureProfile (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFixtureProfileVariables(t *testing.T) {
	t.Parallel()

	fx := config.Fixture{
		Path: "fixtures/mr.yml",
		Variables: config.FlatVariables{Entries: []config.FlatVariable{
			{Name: "DEPLOY", Value: "010"},
			{Name: "CI_MERGE_REQUEST_IID", Value: "42"},
			{Name: "EMPTY", Value: ""},
		}},
	}
	got := app.FixtureProfile(fx, app.ProfileInput{Profile: "default"}, nil)

	want := []vars.Var{
		{Name: "DEPLOY", Value: "010", Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "fixture fixtures/mr.yml"},
		{Name: "CI_MERGE_REQUEST_IID", Value: "42", Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "fixture fixtures/mr.yml"},
		{Name: "EMPTY", Value: "", Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "fixture fixtures/mr.yml"},
	}
	if diff := cmp.Diff(want, got.Variables); diff != "" {
		t.Errorf("variables (-want +got):\n%s", diff)
	}

	if none := app.FixtureProfile(config.Fixture{Path: "fixtures/a.yml"}, app.ProfileInput{}, nil); none.Variables != nil {
		t.Errorf("variables of a fixture without variables: = %v, want nil", none.Variables)
	}
}

func TestFixtureProfileByName(t *testing.T) {
	t.Parallel()

	mr := profile.Profile{
		Name: "mr-to-main", Source: "merge_request_event", Ref: "feature/tui", BaseRef: "origin/main",
		Variables: map[string]string{"DEPLOY_ENV": "prod"}, Unset: []string{"CI_COMMIT_BRANCH", "FOO"}, Manual: []string{"deploy"},
	}
	quiet := profile.Profile{Name: "quiet", Variables: map[string]string{"ZZZ_MARK": "one"}}
	declared := map[string]profile.Profile{"mr-to-main": mr, "quiet": quiet}
	withDefault := map[string]profile.Profile{"mr-to-main": mr, "default": {Name: "default", Source: "web"}}

	value := func(name, val, of string) vars.Var {
		return vars.Var{Name: name, Value: val, Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "profile " + of}
	}
	unset := func(name, of string) vars.Var {
		return vars.Var{Name: name, Level: vars.LevelProfile, Source: vars.SourceProfile, Origin: "profile " + of}
	}
	mrVariables := []vars.Var{value("DEPLOY_ENV", "prod", "mr-to-main")}
	mrUnset := []vars.Var{unset("CI_COMMIT_BRANCH", "mr-to-main"), unset("FOO", "mr-to-main")}

	tests := []struct {
		name      string
		fx        config.Fixture
		flags     app.ProfileInput
		profiles  map[string]profile.Profile
		want      app.ProfileInput
		canonical string
		why       string
	}{
		{name: "the profile of the fixture lies over the flags",
			fx:       config.Fixture{Path: "fx/a.yml", Profile: "mr-to-main"},
			flags:    app.ProfileInput{Profile: "default", Source: "push", Ref: "main", BaseRef: "develop", Changed: []string{"src/flag.go"}},
			profiles: declared,
			want: app.ProfileInput{Profile: "mr-to-main", Source: "merge_request_event", SourceOrigin: `profile "mr-to-main"`, Ref: "main", ProfileRef: "feature/tui",
				BaseRef: "origin/main", BaseRefOrigin: `profile "mr-to-main"`, Changed: []string{"src/flag.go"}, Variables: mrVariables, Unset: mrUnset, Manual: []string{"deploy"}},
			canonical: "mr-to-main",
			why:       "ADR-0257 D2 over ADR-0250 D2: a field of the profile wins over the flag; ref stays a link of its chain; ADR-0250 D3 for variables and unset"},
		{name: "the profile of the fixture replaces --profile whole",
			fx:        config.Fixture{Path: "fx/a.yml", Profile: "quiet"},
			flags:     app.ProfileInput{Profile: "mr-to-main", Named: true, Ref: "main"},
			profiles:  declared,
			want:      app.ProfileInput{Profile: "quiet", Ref: "main", Variables: []vars.Var{value("ZZZ_MARK", "one", "quiet")}},
			canonical: "quiet",
			why:       "ADR-0257 D2, tail 335: no source, ref, unset or manual of --profile mr-to-main reaches a fixture naming quiet"},
		{name: "the fixture names the profile of --profile",
			fx:       config.Fixture{Path: "fx/a.yml", Profile: "mr-to-main"},
			flags:    app.ProfileInput{Profile: "mr-to-main", Named: true, Ref: "main"},
			profiles: declared,
			want: app.ProfileInput{Profile: "mr-to-main", Source: "merge_request_event", SourceOrigin: `profile "mr-to-main"`, Ref: "main", ProfileRef: "feature/tui",
				BaseRef: "origin/main", BaseRefOrigin: `profile "mr-to-main"`, Variables: mrVariables, Unset: mrUnset, Manual: []string{"deploy"}},
			canonical: "mr-to-main",
			why:       "ADR-0257 D2: the profile is laid over the flags once, not over itself: one unset per name"},
		{name: "an undefined default under --profile and the flags",
			fx:        config.Fixture{Path: "fx/a.yml", Profile: "default"},
			flags:     app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "push", Ref: "main"},
			profiles:  declared,
			want:      app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
			canonical: "src=push,ref=main",
			why:       "ADR-0257 D1, ADR-0183: an undefined default is the implicit profile, named by the flags as --profile default is"},
		{name: "an undefined default without flags",
			fx:        config.Fixture{Path: "fx/a.yml", Profile: "default"},
			flags:     app.ProfileInput{Profile: "mr-to-main", Named: true},
			profiles:  declared,
			want:      app.ProfileInput{Profile: "default"},
			canonical: "default",
			why:       "ADR-0257 D1: the implicit profile replaces --profile mr-to-main and is named default"},
		{name: "a declared default under --source",
			fx:        config.Fixture{Path: "fx/a.yml", Profile: "default"},
			flags:     app.ProfileInput{Profile: "mr-to-main", Named: true, Source: "push", Ref: "main"},
			profiles:  withDefault,
			want:      app.ProfileInput{Profile: "default", Source: "web", SourceOrigin: `profile "default"`, Ref: "main"},
			canonical: "default",
			why:       "ADR-0257 D1 and ADR-0256 D6: a declared default is a named profile, its name survives --source and --ref"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for run := range 2 {
				got := app.FixtureProfile(tt.fx, tt.flags, tt.profiles)
				if diff := cmp.Diff(tt.want, got, cmpopts.IgnoreFields(app.ProfileInput{}, "Named", "Unset")); diff != "" {
					t.Errorf("run %d, why: %s\nFixtureProfile (-want +got):\n%s", run+1, tt.why, diff)
				}
				if diff := cmp.Diff(tt.want.Unset, got.Unset, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("run %d, why: %s\nUnset (-want +got):\n%s", run+1, tt.why, diff)
				}
				if name := got.CanonicalName(); name != tt.canonical {
					t.Errorf("run %d, why: %s\nCanonicalName() = %q, want %q", run+1, tt.why, name, tt.canonical)
				}
			}
		})
	}
}

func TestFixtureProfileDoesNotAliasTheFixture(t *testing.T) {
	t.Parallel()

	fx := config.Fixture{Path: "fixtures/a.yml", Changes: []string{"docs/a.md"}}
	got := app.FixtureProfile(fx, app.ProfileInput{}, nil)
	got.Changes[0] = "edited"
	if fx.Changes[0] != "docs/a.md" {
		t.Errorf("the fixture's changes became %v after the profile was edited, want them untouched", fx.Changes)
	}
}
