package resolve_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
)

func jobField(job *model.Job, path string) (any, error) {
	v := reflect.ValueOf(job).Elem()
	walked := "Job"
	for part := range strings.SplitSeq(path, ".") {
		for v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return nil, fmt.Errorf("%s is nil, cannot read %s", walked, part)
			}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return nil, fmt.Errorf("%s is a %s, not a struct, cannot read %s", walked, v.Type(), part)
		}
		f := v.FieldByName(part)
		if !f.IsValid() {
			return nil, fmt.Errorf("%s (%s) has no field %s", walked, v.Type(), part)
		}
		v = f
		walked += "." + part
	}

	return v.Interface(), nil
}

func typeJob(t *testing.T, src, name string, withDefaults bool) *model.Job {
	t.Helper()

	st := stateOver(rootFile, parseFor(t, src), nil)
	if withDefaults {
		if diags := runPhase(t, resolve.NewDefaultsPhase(), st); !diags.IsEmpty() {
			t.Logf("phase 6: %v", diags.Error())
		}
	}
	if diags := runPhase(t, resolve.NewTypedPhase(resolve.TypedPhaseOptions{}), st); !diags.IsEmpty() {
		t.Logf("phase 8: %v", diags.Error())
	}
	if st.Typed == nil {
		t.Fatal("phase 8 left no model")
	}
	job, ok := st.Typed.Jobs[name]
	if !ok {
		t.Fatalf("job %s is missing from the model", name)
	}

	return job
}

func TestTypedFillsTheJob(t *testing.T) {
	t.Parallel()

	const job = "build:\n  script: [make]\n"

	yes, no := true, false
	manual, delayed := model.WhenManual, model.WhenDelayed
	tenMinutes := 10 * time.Minute
	none, aAndB := []string{}, []string{"a", "b"}

	for _, tc := range []struct {
		name         string
		src          string
		job          string
		withDefaults bool
		field        string
		want         any
	}{
		{name: "name_is_the_key", src: job, field: "Name", want: "build"},
		{name: "stage_absent_is_test", src: job, field: "Stage", want: "test"},
		{name: "stage_written", src: job + "  stage: deploy\n", field: "Stage", want: "deploy"},

		{name: "when_absent_is_empty", src: job, field: "When", want: model.When("")},
		{name: "when_written", src: job + "  when: manual\n", field: "When", want: model.WhenManual},
		{name: "start_in", src: job + "  when: delayed\n  start_in: 30 minutes\n", field: "StartIn", want: 30 * time.Minute},

		{name: "allow_failure_absent_is_nil", src: job, field: "AllowFailure", want: (*model.AllowFailure)(nil)},
		{name: "allow_failure_false_is_written", src: job + "  allow_failure: false\n", field: "AllowFailure", want: &model.AllowFailure{Allowed: false}},
		{name: "allow_failure_true", src: job + "  allow_failure: true\n", field: "AllowFailure", want: &model.AllowFailure{Allowed: true}},
		{name: "allow_failure_exit_code_scalar", src: job + "  allow_failure:\n    exit_codes: 1\n", field: "AllowFailure.ExitCodes", want: []int{1}},
		{name: "allow_failure_exit_codes_list", src: job + "  allow_failure:\n    exit_codes: [1, 137]\n", field: "AllowFailure.ExitCodes", want: []int{1, 137}},

		{name: "image_absent_is_nil", src: job, field: "Image", want: (*model.Image)(nil)},
		{name: "image_string_is_name", src: job + "  image: alpine:3\n", field: "Image", want: &model.Image{Name: "alpine:3"}},
		{
			name:  "image_hash",
			src:   job + "  image:\n    name: alpine:3\n    entrypoint: ['']\n",
			field: "Image", want: &model.Image{Name: "alpine:3", Entrypoint: []string{""}},
		},
		{name: "services_strings_are_names", src: job + "  services: [postgres, redis]\n", field: "Services", want: []model.Service{{Name: "postgres"}, {Name: "redis"}}},
		{
			name:  "services_hash",
			src:   job + "  services:\n    - name: redis\n      command: [redis-server]\n",
			field: "Services", want: []model.Service{{Name: "redis", Command: []string{"redis-server"}}},
		},

		{name: "needs_string_fetches_artifacts", src: job + "  needs: [a]\n", field: "Needs", want: []model.Need{{Job: "a", Artifacts: &yes, Optional: false}}},
		{
			name:  "needs_hash",
			src:   job + "  needs:\n    - job: a\n      artifacts: false\n      optional: true\n",
			field: "Needs", want: []model.Need{{Job: "a", Artifacts: &no, Optional: true}},
		},
		{name: "needs_absent_is_nil", src: job, field: "Needs", want: []model.Need(nil)},
		{name: "needs_empty_is_not_absent", src: job + "  needs: []\n", field: "Needs", want: []model.Need{}},
		{name: "dependencies_absent_is_nil", src: job, field: "Dependencies", want: (*[]string)(nil)},
		{name: "dependencies_empty_is_not_absent", src: job + "  dependencies: []\n", field: "Dependencies", want: &none},
		{name: "dependencies_written", src: job + "  dependencies: [a, b]\n", field: "Dependencies", want: &aAndB},

		{name: "cache_map_is_a_list_of_one", src: job + "  cache:\n    key: k\n    paths: [vendor/]\n", field: "Cache.Len", want: 1},
		{name: "cache_map_paths", src: job + "  cache:\n    key: k\n    paths: [vendor/]\n", field: "Cache.0.Paths", want: []string{"vendor/"}},
		{name: "retry_number_is_max", src: job + "  retry: 2\n", field: "Retry.Max", want: 2},
		{name: "retry_hash", src: job + "  retry:\n    max: 1\n    when: [script_failure]\n", field: "Retry", want: &model.Retry{Max: 1, When: []string{"script_failure"}}},
		{name: "interruptible_absent_is_nil", src: job, field: "Interruptible", want: (*bool)(nil)},
		{name: "interruptible_false_is_written", src: job + "  interruptible: false\n", field: "Interruptible", want: &no},
		{name: "extends_string_is_a_list", src: job + "  extends: .x\n", field: "Extends", want: []string{".x"}},
		{name: "extends_list", src: job + "  extends: [.x, .y]\n", field: "Extends", want: []string{".x", ".y"}},

		{name: "script_scalar_is_a_list", src: "build:\n  script: make\n", field: "Script", want: []string{"make"}},
		{name: "script_nested_is_flattened", src: "build:\n  script: [a, [b, c], d]\n", field: "Script", want: []string{"a", "b", "c", "d"}},
		{name: "before_script_nested_is_flattened", src: job + "  before_script: [a, [b]]\n", field: "BeforeScript", want: []string{"a", "b"}},
		{name: "after_script_scalar_is_a_list", src: job + "  after_script: cleanup\n", field: "AfterScript", want: []string{"cleanup"}},

		{name: "timeout_absent_is_zero", src: job, field: "Timeout", want: time.Duration(0)},
		{name: "timeout_chronic_string", src: job + "  timeout: 1h 30m\n", field: "Timeout", want: 90 * time.Minute},
		{name: "timeout_number_string_is_seconds", src: job + "  timeout: '3600'\n", field: "Timeout", want: time.Hour},
		{name: "timeout_yaml_number_is_no_timeout", src: job + "  timeout: 3600\n", field: "Timeout", want: time.Duration(0)},

		{name: "coverage_keeps_the_slashes", src: job + "  coverage: '/\\d+%/'\n", field: "Coverage", want: `/\d+%/`},
		{name: "trigger_string_is_project", src: "bridge:\n  trigger: group/proj\n", job: "bridge", field: "Trigger.Project", want: "group/proj"},
		{name: "type_key_is_not_job_kind", src: job + "  type: deploy\n", field: "Kind", want: ""},

		{name: "rules_absent_is_nil", src: job, field: "Rules", want: []model.Rule(nil)},
		{name: "rules_null_is_nil_rules", src: job + "  rules:\n", field: "Rules", want: []model.Rule(nil)},
		{name: "rules_absent_is_no_written_key", src: job, field: "HasRules", want: false},
		{name: "rules_null_is_a_written_key", src: job + "  rules:\n", field: "HasRules", want: true},
		{name: "rules_list_is_a_written_key", src: job + "  rules:\n    - when: always\n", field: "HasRules", want: true},
		{
			name:  "rules_if_and_when",
			src:   job + "  rules:\n    - if: '$CI_COMMIT_BRANCH == \"main\"'\n      when: manual\n",
			field: "Rules",
			want: []model.Rule{{
				If: `$CI_COMMIT_BRANCH == "main"`, Clauses: []model.ClauseKind{model.ClauseIf},
				When: &manual,
			}},
		},
		{
			name:  "rules_changes_and_exists_hash_forms",
			src:   job + "  rules:\n    - changes:\n        paths: [src/**/*]\n        compare_to: main\n      exists:\n        paths: [Dockerfile]\n        project: group/proj\n        ref: main\n",
			field: "Rules",
			want: []model.Rule{{
				Changes: &model.Changes{Paths: []string{"src/**/*"}, CompareTo: new("main")},
				Exists:  &model.Exists{Paths: []string{"Dockerfile"}, Project: "group/proj", Ref: "main"},
				Clauses: []model.ClauseKind{model.ClauseChanges, model.ClauseExists},
			}},
		},
		{
			name:  "rules_clauses_in_written_order",
			src:   job + "  rules:\n    - exists: [Dockerfile]\n      if: $DEPLOY\n",
			field: "Rules",
			want: []model.Rule{{
				If: "$DEPLOY", Exists: &model.Exists{Paths: []string{"Dockerfile"}},
				Clauses: []model.ClauseKind{model.ClauseExists, model.ClauseIf},
			}},
		},
		{
			name: "rules_overrides",
			src: job + "  rules:\n    - if: $DEPLOY\n      when: delayed\n      start_in: 10 minutes\n" +
				"      allow_failure: true\n      interruptible: false\n      needs: [prep]\n",
			field: "Rules",
			want: []model.Rule{{
				If: "$DEPLOY", Clauses: []model.ClauseKind{model.ClauseIf},
				When:          &delayed,
				StartIn:       &tenMinutes,
				AllowFailure:  &model.AllowFailure{Allowed: true},
				Interruptible: &no,
				Needs:         []model.Need{{Job: "prep", Artifacts: &yes}},
			}},
		},

		{name: "default_image_reaches_the_job", src: "default:\n  image: alpine:3\n" + job, withDefaults: true, field: "Image.Name", want: "alpine:3"},
		{
			name: "inherit_default_false_keeps_it_out", withDefaults: true,
			src:   "default:\n  image: alpine:3\n" + job + "  inherit:\n    default: false\n",
			field: "Image", want: (*model.Image)(nil),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			name := tc.job
			if name == "" {
				name = "build"
			}
			j := typeJob(t, tc.src, name, tc.withDefaults)

			got, err := cacheField(j, tc.field)
			if err != nil {
				t.Fatalf("reading %s: %v", tc.field, err)
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.IgnoreFields(model.Rule{}, "IfPos", "Pos")); diff != "" {
				t.Errorf("%s (-want +got):\n%s", tc.field, diff)
			}
		})
	}
}

// "Cache.Len" is the length, "Cache.0.<rest>" walks the first entry
func cacheField(job *model.Job, path string) (any, error) {
	switch {
	case path == "Cache.Len":
		return len(job.Cache), nil
	case strings.HasPrefix(path, "Cache.0."):
		if len(job.Cache) == 0 {
			return nil, fmt.Errorf("Job.Cache is empty, cannot read %s", path)
		}
		v := reflect.ValueOf(job.Cache[0])
		f := v.FieldByName(strings.TrimPrefix(path, "Cache.0."))
		if !f.IsValid() {
			return nil, fmt.Errorf("model.Cache has no field %s", strings.TrimPrefix(path, "Cache.0."))
		}

		return f.Interface(), nil
	}

	return jobField(job, path)
}
