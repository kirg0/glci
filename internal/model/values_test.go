package model_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
)

func TestOriginKindLabels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind  model.OriginKind
		label string
	}{
		{model.OriginRoot, "root"},
		{model.OriginIncludeLocal, "include:local"},
		{model.OriginIncludeRemote, "include:remote"},
		{model.OriginTemplate, "include:template"},
		{model.OriginExtend, "extends"},
		{model.OriginReference, "!reference"},
		{model.OriginDefault, "default"},
		{model.OriginGlobal, "global"},
		{model.OriginFlag, "flag"},
		{model.OriginEnv, "env"},
		{model.OriginIncludeProject, "include:project"},
		{model.OriginWorkflow, "workflow:rules:variables"},
	}

	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			t.Parallel()

			if got := tt.kind.String(); got != tt.label {
				t.Errorf("OriginKind(%d).String() = %q, want %q", int(tt.kind), got, tt.label)
			}
		})
	}

	want := make([]string, 0, len(tests))
	for _, tt := range tests {
		want = append(want, tt.label)
	}
	if diff := cmp.Diff(want, model.OriginKindLabels()); diff != "" {
		t.Errorf("OriginKindLabels() mismatch (-want +got):\n%s", diff)
	}
}

func TestOriginKindStringOnAValueOutsideTheEnum(t *testing.T) {
	t.Parallel()

	outside := []model.OriginKind{-1, -7, model.OriginKind(len(model.OriginKindLabels())), model.OriginKind(1 << 20)}
	for _, kind := range outside {
		if got := kind.String(); got != "unknown" {
			t.Errorf("OriginKind(%d).String() = %q, want %q", int(kind), got, "unknown")
		}
	}
}

func TestValueListsHandOutCopies(t *testing.T) {
	t.Parallel()

	t.Run("OriginKindLabels", func(t *testing.T) {
		t.Parallel()

		first := model.OriginKindLabels()
		if len(first) == 0 {
			t.Fatal("OriginKindLabels() is empty")
		}
		first[0] = "clobbered"
		if got := model.OriginKindLabels()[0]; got != "root" {
			t.Errorf("after writing to the returned slice, OriginKindLabels()[0] = %q, want %q", got, "root")
		}
	})

	t.Run("Whens", func(t *testing.T) {
		t.Parallel()

		first := model.Whens()
		if len(first) == 0 {
			t.Fatal("Whens() is empty")
		}
		first[0] = "clobbered"
		if !model.WhenOnSuccess.Valid() {
			t.Error("writing to the slice Whens() returned made on_success invalid")
		}
	})

	t.Run("InputTypes", func(t *testing.T) {
		t.Parallel()

		first := model.InputTypes()
		if len(first) == 0 {
			t.Fatal("InputTypes() is empty")
		}
		first[0] = "clobbered"
		if !model.InputTypeString.Valid() {
			t.Error("writing to the slice InputTypes() returned made string invalid")
		}
	})
}

func TestWhensAreTheSixGitLabDeclares(t *testing.T) {
	t.Parallel()

	want := []model.When{"on_success", "on_failure", "always", "manual", "delayed", "never"}
	if diff := cmp.Diff(want, model.Whens()); diff != "" {
		t.Errorf("Whens() mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]model.When{"always", "never"}, model.WorkflowWhens()); diff != "" {
		t.Errorf("WorkflowWhens() mismatch (-want +got):\n%s", diff)
	}
}

func TestPolymorphicKeysKeepTheirShape(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		owner reflect.Type
		field string
		want  string
		why   string
	}{
		{
			name:  "image pull_policy",
			owner: reflect.TypeFor[model.Image](),
			field: "PullPolicy",
			want:  "[]string",
			why:   "pull_policy: is a list, not a scalar (SPEC §10.5); as a string, pull_policy: [always, if-not-present] loses every value but one",
		},
		{
			name:  "service pull_policy",
			owner: reflect.TypeFor[model.Service](),
			field: "PullPolicy",
			want:  "[]string",
			why:   "services: takes the same pull_policy as image: (SPEC §10.5, §14.4)",
		},
		{
			name:  "id_tokens aud",
			owner: reflect.TypeFor[model.IDToken](),
			field: "Audience",
			want:  "[]string",
			why:   "aud: takes one audience or several, and the plural form is the one a string cannot hold",
		},
		{
			name:  "trigger include",
			owner: reflect.TypeFor[model.Trigger](),
			field: "Include",
			want:  "[]model.TriggerInclude",
			why:   "trigger:include: is the include syntax itself - local, project with file, remote, template, component, artifact with job - and a list of strings holds only the first of them (SPEC §13.4)",
		},
		{
			name:  "cache key",
			owner: reflect.TypeFor[model.Cache](),
			field: "Key",
			want:  "*model.CacheKey",
			why:   "cache:key: is a string or a map with files: and prefix: (SPEC §15.2); a string cannot hold the second form, and the pointer tells an absent key: from an empty one",
		},
		{
			name:  "job dependencies",
			owner: reflect.TypeFor[model.Job](),
			field: "Dependencies",
			want:  "*[]string",
			why:   "an empty dependencies: means download no artifacts at all, while no dependencies: at all means take the artifacts of the earlier stages; a plain slice spells both as nil (SPEC §13.2)",
		},
		{
			name:  "secrets file",
			owner: reflect.TypeFor[model.Secret](),
			field: "File",
			want:  "*bool",
			why:   "secrets:file: says whether the secret arrives as a file or as a variable and defaults to true, so a stated false has to be distinguishable from an absent key (SPEC §14.9)",
		},
		{
			name:  "environment kubernetes",
			owner: reflect.TypeFor[model.Environment](),
			field: "Kubernetes",
			want:  "model.Opaque",
			why:   "environment:kubernetes: is a map glci does not interpret; Opaque states that on purpose, while a string would quietly drop everything but one field (SPEC §10.2, §14.7)",
		},
		{
			name:  "rule start_in",
			owner: reflect.TypeFor[model.Rule](),
			field: "StartIn",
			want:  "*time.Duration",
			why:   "start_in: is a period - 30 minutes - and a rule that does not override it must stay distinguishable from one that sets it to zero (SPEC §10.3)",
		},
		{
			name:  "job start_in",
			owner: reflect.TypeFor[model.Job](),
			field: "StartIn",
			want:  "time.Duration",
			why:   "the job-level start_in: is the same period, parsed once (SPEC §10.2)",
		},
		{
			name:  "job timeout",
			owner: reflect.TypeFor[model.Job](),
			field: "Timeout",
			want:  "time.Duration",
			why:   "timeout: is a period as well - 3 hours 30 minutes - and an int64 leaves the unit to whoever reads the field (SPEC §10.2)",
		},
		{
			name:  "default timeout",
			owner: reflect.TypeFor[model.Defaults](),
			field: "Timeout",
			want:  "time.Duration",
			why:   "default:timeout: is the same period a job inherits (SPEC §10.1)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			field, ok := tt.owner.FieldByName(tt.field)
			if !ok {
				t.Fatalf("%s has no field %s: %s", tt.owner, tt.field, tt.why)
			}
			if got := field.Type.String(); got != tt.want {
				t.Errorf("%s.%s is %s, want %s: %s", tt.owner.Name(), tt.field, got, tt.want, tt.why)
			}
		})
	}
}

func TestRuleOverridesDistinguishUnsetFromZero(t *testing.T) {
	t.Parallel()

	rule := reflect.TypeFor[model.Rule]()
	for _, name := range []string{"When", "StartIn", "AllowFailure", "Interruptible"} {
		field, ok := rule.FieldByName(name)
		if !ok {
			t.Errorf("model.Rule has no field %s; SPEC §10.3 lists it among the four values a rule overrides", name)

			continue
		}
		if field.Type.Kind() != reflect.Pointer {
			t.Errorf("model.Rule.%s is %s, not a pointer; a rule that says nothing about %s and a rule that sets it to the zero value are different, and only the pointer tells them apart (SPEC §10.3)", name, field.Type, name)
		}
	}

	never := model.WhenNever
	delay := 30 * time.Minute
	stated := model.Rule{When: &never, StartIn: &delay}
	silent := model.Rule{}

	if silent.When != nil || silent.StartIn != nil {
		t.Errorf("a rule that overrides nothing = %+v, want both overrides nil", silent)
	}
	if stated.When == nil || *stated.When != model.WhenNever {
		t.Errorf("a rule with when: never = %v, want the value kept", stated.When)
	}
	if stated.StartIn == nil || *stated.StartIn != 30*time.Minute {
		t.Errorf("a rule with start_in: 30 minutes = %v, want 30m as a duration", stated.StartIn)
	}
}

func TestJobDependenciesTellEmptyFromAbsent(t *testing.T) {
	t.Parallel()

	none := []string{}
	one := []string{"build"}
	tests := []struct {
		name     string
		job      model.Job
		stated   bool
		declared int
	}{
		{name: "absent", job: model.Job{}, stated: false},
		{name: "empty list", job: model.Job{Dependencies: &none}, stated: true, declared: 0},
		{name: "one job", job: model.Job{Dependencies: &one}, stated: true, declared: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if stated := tt.job.Dependencies != nil; stated != tt.stated {
				t.Fatalf("dependencies stated = %v, want %v", stated, tt.stated)
			}
			if !tt.stated {
				return
			}
			if got := len(*tt.job.Dependencies); got != tt.declared {
				t.Errorf("dependencies hold %d names, want %d", got, tt.declared)
			}
		})
	}
}

func TestCacheKeyKeepsBothForms(t *testing.T) {
	t.Parallel()

	scalar := model.Cache{Key: &model.CacheKey{Name: "build-$CI_COMMIT_REF_SLUG"}}
	files := model.Cache{Key: &model.CacheKey{Files: []string{"go.sum"}, Prefix: "deps"}}
	absent := model.Cache{Paths: []string{"vendor/"}}

	if scalar.Key == nil || scalar.Key.Name == "" || scalar.Key.Files != nil {
		t.Errorf("the scalar form of cache:key = %+v, want a name and no files", scalar.Key)
	}
	if files.Key == nil || len(files.Key.Files) != 1 || files.Key.Prefix != "deps" {
		t.Errorf("the files form of cache:key = %+v, want both parts kept", files.Key)
	}
	if files.Key != nil && files.Key.Name != "" {
		t.Error("the files form must leave Name empty; a cache key is a name or a set of files, not both")
	}
	if absent.Key != nil {
		t.Error("a cache without key: must leave Key nil, so that the default key is chosen by the resolver and not by an empty string")
	}
}

func TestResolvedJobsShareTheirJobAndDecideApart(t *testing.T) {
	t.Parallel()

	job := &model.Job{Name: "test", Stage: "test", When: model.WhenOnSuccess}
	first := model.ResolvedJob{Job: job, Instance: 1, Included: true, EffectiveWhen: model.WhenManual}
	second := model.ResolvedJob{Job: job, Instance: 2, Included: false, EffectiveWhen: model.WhenNever}

	if first.Job.Name != "test" || second.Stage != "test" {
		t.Errorf("the embedded job is not promoted: name %q, stage %q", first.Job.Name, second.Stage)
	}
	if first.Job != second.Job {
		t.Error("two instances of one job must share the typed job rather than copy it (SPEC §10.6)")
	}
	if job.When != model.WhenOnSuccess {
		t.Errorf("job.When = %q after two instances decided; a per-profile decision must not be written back into the typed job", job.When)
	}
	if first.EffectiveWhen == second.EffectiveWhen {
		t.Errorf("both instances resolved to when: %q; the effective when is per instance (SPEC §10.6)", first.EffectiveWhen)
	}
	if first.Included == second.Included {
		t.Error("an excluded instance and an included one must be distinguishable")
	}
	if first.Instance == second.Instance {
		t.Errorf("both instances report ordinal %d; CI_NODE_INDEX is what this field feeds (SPEC §13.3)", first.Instance)
	}
}

func TestRuleDecisionNamesTheRuleThatRan(t *testing.T) {
	t.Parallel()

	sameCondition := `$CI_COMMIT_BRANCH == "main"`
	job := &model.Job{
		Name:  "deploy",
		Rules: []model.Rule{{If: sameCondition}, {If: sameCondition}},
	}

	matched := model.ResolvedJob{
		Job:      job,
		Included: true,
		Decision: model.RuleDecision{Matched: true, Index: 1, Rule: &job.Rules[1]},
	}
	if !matched.Decision.Matched {
		t.Error("a job included by a rule must record that a rule matched")
	}
	if matched.Decision.Index != 1 {
		t.Errorf("Decision.Index = %d, want 1: the two rules are written identically and the report names the one that ran", matched.Decision.Index)
	}
	if matched.Decision.Rule != &job.Rules[1] {
		t.Error("Decision.Rule must point into the job's own rules, not at a copy")
	}

	fell := model.ResolvedJob{Job: job, Included: false, Decision: model.RuleDecision{Index: -1}}
	silent := model.ResolvedJob{Job: &model.Job{Name: "build"}, Included: true, Decision: model.RuleDecision{Index: -1}}

	if fell.Decision.Matched || silent.Decision.Matched {
		t.Error("no rule matched in either job; both decisions must say so")
	}
	if fell.Decision.Rule != nil || silent.Decision.Rule != nil {
		t.Error("a decision that matched nothing must carry no rule")
	}
	if len(fell.Rules) == 0 || len(silent.Rules) != 0 {
		t.Error("the rules of the job are what tells an exhausted rules: list from a job that wrote none")
	}
}

func TestClauseKindLabels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind  model.ClauseKind
		label string
	}{
		{model.ClauseIf, "if"},
		{model.ClauseChanges, "changes"},
		{model.ClauseExists, "exists"},
		{0, "unknown"},
		{model.ClauseExists + 1, "unknown"},
		{255, "unknown"},
	}
	for _, tt := range tests {
		if got := tt.kind.String(); got != tt.label {
			t.Errorf("ClauseKind(%d).String() = %q, want %q", uint8(tt.kind), got, tt.label)
		}
	}
}

func TestPolicyKindLabels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind  model.PolicyKind
		label string
	}{
		{model.PolicyRefs, "refs"},
		{model.PolicyVariables, "variables"},
		{model.PolicyChanges, "changes"},
		{model.PolicyKubernetes, "kubernetes"},
		{0, "unknown"},
		{model.PolicyKubernetes + 1, "unknown"},
		{255, "unknown"},
	}
	for _, tt := range tests {
		if got := tt.kind.String(); got != tt.label {
			t.Errorf("PolicyKind(%d).String() = %q, want %q", uint8(tt.kind), got, tt.label)
		}
	}
	if model.PolicyRefs != 1 {
		t.Errorf("PolicyRefs = %d, want 1: zero must stay \"no sub-key\"", uint8(model.PolicyRefs))
	}
}
