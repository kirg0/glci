package app

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

func fixtureRun(t *testing.T, fx config.Fixture, flags ProfileInput) *runVariables {
	t.Helper()

	return newRunVariables(context.Background(), testfs.TempDir(t), LintOptions{
		ProfileInput: FixtureProfile(fx, flags, nil),
		NoGit:        true,
	}, vars.Local{})
}

func TestProfileCarriesTheFixtureFields(t *testing.T) {
	t.Parallel()

	fx := config.Fixture{
		Path:      "fixtures/mr.yml",
		Source:    "merge_request_event",
		Ref:       "feature/x",
		Protected: new(true),
		BaseRef:   "origin/develop",
		Variables: config.FlatVariables{Entries: []config.FlatVariable{{Name: "CI_MERGE_REQUEST_LABELS", Value: "bug"}}},
	}
	got := fixtureRun(t, fx, ProfileInput{Profile: defaultProfileName, Ref: "main"}).profile()

	want := vars.Profile{
		Name:      defaultProfileName,
		Source:    "merge_request_event",
		Ref:       "feature/x",
		Protected: true,
		BaseRef:   "origin/develop",
		Variables: map[string]string{"CI_MERGE_REQUEST_LABELS": "bug"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("profile (-want +got):\n%s", diff)
	}

	tagged := fixtureRun(t, config.Fixture{Path: "fixtures/tag.yml", Ref: "v1", Tag: new(true)}, ProfileInput{}).profile()
	if tagged.Ref != "v1" || !tagged.Tag {
		t.Errorf("profile of a tag fixture: ref %q, tag %v, want v1 and a tag", tagged.Ref, tagged.Tag)
	}
	if none := fixtureRun(t, config.Fixture{Path: "fixtures/a.yml"}, ProfileInput{}).profile(); none.Variables != nil {
		t.Errorf("profile variables without variables: = %v, want nil", none.Variables)
	}
}

func TestChangesBaseTakesTheProfileChanges(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		fx          config.Fixture
		flags       ProfileInput
		wantProfile []string
		wantChanged []string
		wantBaseRef string
	}{
		{name: "no changes: is nil, not empty",
			fx: config.Fixture{Path: "a.yml"}, flags: ProfileInput{Changed: []string{"src/a.go"}, BaseRef: "main"},
			wantProfile: nil, wantChanged: []string{"src/a.go"}, wantBaseRef: "main"},
		{name: "changes: [] says nothing changed",
			fx: config.Fixture{Path: "a.yml", Changes: []string{}}, flags: ProfileInput{},
			wantProfile: []string{}, wantChanged: nil},
		{name: "changes: next to --changed, base_ref over --base-ref",
			fx:          config.Fixture{Path: "a.yml", Changes: []string{"docs/a.md"}, BaseRef: "origin/main"},
			flags:       ProfileInput{Changed: []string{"src/a.go"}, BaseRef: "develop"},
			wantProfile: []string{"docs/a.md"}, wantChanged: []string{"src/a.go"}, wantBaseRef: "origin/main"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			base := fixtureRun(t, tt.fx, tt.flags).changesBase()
			// No EquateEmpty: nil changes is "not stated", an empty list "nothing changed", ADR-0169
			if diff := cmp.Diff(tt.wantProfile, base.Profile); diff != "" {
				t.Errorf("Base.Profile (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantChanged, base.Changed); diff != "" {
				t.Errorf("Base.Changed (-want +got):\n%s", diff)
			}
			if base.BaseRef != tt.wantBaseRef {
				t.Errorf("Base.BaseRef = %q, want %q", base.BaseRef, tt.wantBaseRef)
			}
		})
	}
}

func TestCollectionHoldsTheProfileAtLevel3(t *testing.T) {
	t.Parallel()

	fx := config.Fixture{
		Path: "fixtures/mr.yml",
		Variables: config.FlatVariables{Entries: []config.FlatVariable{
			{Name: "DEPLOY", Value: "staging"},
			{Name: "CI_PIPELINE_SOURCE", Value: "profile"},
			{Name: "OVERRIDDEN", Value: "profile"},
		}},
	}
	r := newRunVariables(context.Background(), testfs.TempDir(t), LintOptions{
		ProfileInput: FixtureProfile(fx, ProfileInput{Profile: defaultProfileName}, nil),
		NoGit:        true,
		Vars:         []vars.Var{{Name: "OVERRIDDEN", Value: "cli", Level: vars.LevelCLI, Source: vars.SourceFlag}},
	}, vars.Local{})
	c := r.collection()

	tests := []struct {
		name   string
		value  string
		level  vars.Level
		origin string
	}{
		{"DEPLOY", "staging", vars.LevelProfile, "fixture fixtures/mr.yml"},
		{"CI_PIPELINE_SOURCE", "profile", vars.LevelProfile, "fixture fixtures/mr.yml"},
		{"OVERRIDDEN", "cli", vars.LevelCLI, ""},
	}
	for _, tt := range tests {
		v, ok := c.Lookup(tt.name)
		if !ok {
			t.Errorf("%s is not in the collection", tt.name)

			continue
		}
		if v.Value != tt.value || v.Level != tt.level || v.Origin != tt.origin {
			t.Errorf("%s = %q at %v from %q, want %q at %v from %q",
				tt.name, v.Value, v.Level, v.Origin, tt.value, tt.level, tt.origin)
		}
	}
}

type workflowRecorder struct {
	name     string
	hasName  bool
	included []string
}

func (r *workflowRecorder) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	switch id {
	case resolve.PhaseWorkflow:
		if st.Workflow != nil {
			r.name, r.hasName = st.Workflow.Name, st.Workflow.HasName
		}
	case resolve.PhaseGraph:
		for _, j := range st.Jobs {
			if j.Included {
				r.included = append(r.included, j.Name)
			}
		}
	}
}

const mergeRequestConfig = `workflow:
  name: "!$CI_MERGE_REQUEST_IID $CI_MERGE_REQUEST_SOURCE_BRANCH_NAME into $CI_MERGE_REQUEST_TARGET_BRANCH_NAME"
into-develop:
  script: make
  rules:
    - if: $CI_MERGE_REQUEST_TARGET_BRANCH_NAME == "develop"
detached:
  script: make
  rules:
    - if: $CI_MERGE_REQUEST_EVENT_TYPE == "detached"
protected:
  script: make
  rules:
    - if: $CI_COMMIT_REF_PROTECTED == "true" && $CI_MERGE_REQUEST_TARGET_BRANCH_PROTECTED == "true"
docs:
  script: make docs
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
      changes: [docs/**/*]
deploy:
  script: make deploy
  rules:
    - if: $DEPLOY == "yes"
`

func TestFixtureProfileDecidesPhases9And11(t *testing.T) {
	t.Parallel()

	mr := config.Fixture{
		Path:      "fixtures/mr.yml",
		Source:    "merge_request_event",
		Ref:       "feature/x",
		BaseRef:   "refs/heads/develop",
		Protected: new(true),
		Changes:   []string{"docs/a.md"},
		Variables: config.FlatVariables{Entries: []config.FlatVariable{{Name: "DEPLOY", Value: "yes"}}},
	}
	tests := []struct {
		name     string
		fx       config.Fixture
		flags    ProfileInput
		wantName string
		included []string
	}{
		{name: "every field of the fixture",
			fx: mr, flags: ProfileInput{},
			wantName: "!1 feature/x into develop",
			included: []string{"into-develop", "detached", "protected", "docs", "deploy"}},
		{name: "the fixture over contradicting flags",
			fx:       mr,
			flags:    ProfileInput{Source: "push", Ref: "main", BaseRef: "release", Changed: []string{"src/a.go"}},
			wantName: "!1 feature/x into develop",
			included: []string{"into-develop", "detached", "protected", "docs", "deploy"}},
		{name: "flags alone: the default branch is the target, nothing is protected",
			fx:       config.Fixture{Path: "fixtures/plain.yml"},
			flags:    ProfileInput{Source: "merge_request_event", Ref: "topic", Changed: []string{"src/a.go"}},
			wantName: "!1 topic into main",
			included: []string{"detached"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			flags := tt.flags
			flags.Profile = defaultProfileName
			opts := LintOptions{
				File:         ".gitlab-ci.yml",
				Root:         writeProfileRepo(t, map[string]string{".gitlab-ci.yml": mergeRequestConfig}),
				ProfileInput: FixtureProfile(tt.fx, flags, nil),
				NoGit:        true,
			}

			rec := &workflowRecorder{}
			res, err := resolveRun(context.Background(), "lint", opts, fixedEmitter(), rec, "")
			if err != nil {
				t.Fatalf("resolveRun: %v", err)
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if !rec.hasName || rec.name != tt.wantName {
				t.Errorf("workflow:name = %q (set %v), want %q", rec.name, rec.hasName, tt.wantName)
			}
			if diff := cmp.Diff(tt.included, rec.included); diff != "" {
				t.Errorf("jobs phase 11 kept (-want +got):\n%s", diff)
			}
		})
	}
}
