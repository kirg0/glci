package gitlabver_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
)

func TestDefaultLimitsAreTheDocumentedNumbers(t *testing.T) {
	t.Parallel()

	want := gitlabver.Limits{
		CIMaxIncludes:           150,
		CINeedsSizeLimit:        new(50),
		CIMaxTotalYAMLSizeBytes: 314_572_800,
		DotenvVariables:         new(20),
		DotenvSize:              new(int64(5120)),
		MaxArtifactsSize:        100,
		MaxYAMLSizeBytes:        2_097_152,
		MaxYAMLDepth:            100,
	}
	if diff := cmp.Diff(want, gitlabver.DefaultLimits()); diff != "" {
		t.Errorf("DefaultLimits() (-want +got): these are the defaults confirmed on the pinned instance 18.11.9, see testdata/limits/instance.json (SPEC §23 item 4), not numbers to adjust\n%s", diff)
	}
}

func TestLimitDefaultsCarryTheirClassAndTheirProvenance(t *testing.T) {
	t.Parallel()

	defaults := gitlabver.LimitDefaults()

	want := []gitlabver.LimitDefault{
		{Key: "ci_max_includes", Class: gitlabver.ClassInstanceSetting, Value: 150},
		{Key: "ci_needs_size_limit", Class: gitlabver.ClassPlanLimit, Value: 50},
		{Key: "ci_max_total_yaml_size_bytes", Class: gitlabver.ClassInstanceSetting, Value: 314_572_800},
		{Key: "dotenv_variables", Class: gitlabver.ClassPlanLimit, Value: 20},
		{Key: "dotenv_size", Class: gitlabver.ClassPlanLimit, Value: 5120},
		{Key: "max_artifacts_size", Class: gitlabver.ClassInstanceSetting, Value: 100},
		{Key: "max_yaml_size_bytes", Class: gitlabver.ClassInstanceSetting, Value: 2_097_152},
		{Key: "max_yaml_depth", Class: gitlabver.ClassInstanceSetting, Value: 100},
	}
	if diff := cmp.Diff(want, defaults, cmpopts.IgnoreFields(gitlabver.LimitDefault{}, "Source")); diff != "" {
		t.Errorf("LimitDefaults() (-want +got), Source ignored: the class decides which API request glci init makes (SPEC §9.9)\n%s", diff)
	}

	for _, d := range defaults {
		if strings.TrimSpace(d.Source) == "" {
			t.Errorf("the default of %s states no provenance; a default without one cannot be told from a number somebody remembered (ARCHITECTURE §2)", d.Key)
		}
		if d.Class == gitlabver.ClassPlanLimit && !strings.Contains(d.Source, "plan_limits") {
			t.Errorf("the provenance of %s reads %q, want it to name the plan_limits endpoint it is read from (SPEC §9.9)", d.Key, d.Source)
		}
	}

	byClass := map[gitlabver.LimitClass]int{}
	withProvenance := 0
	for _, d := range defaults {
		byClass[d.Class]++
		if strings.TrimSpace(d.Source) != "" {
			withProvenance++
		}
	}
	t.Logf("limit defaults: %d keys of gitlab.limits, %d with provenance, %d instance settings, %d plan limits, plus 1 constant of the GitLab source outside the section (SPEC §9.9)",
		len(defaults), withProvenance, byClass[gitlabver.ClassInstanceSetting], byClass[gitlabver.ClassPlanLimit])

	t.Run("the_table_and_the_struct_state_the_same_numbers", func(t *testing.T) {
		t.Parallel()

		limits := gitlabver.DefaultLimits()
		byKey := map[string]int64{
			"ci_max_includes":              int64(limits.CIMaxIncludes),
			"ci_needs_size_limit":          int64(*limits.CINeedsSizeLimit),
			"ci_max_total_yaml_size_bytes": limits.CIMaxTotalYAMLSizeBytes,
			"dotenv_variables":             int64(*limits.DotenvVariables),
			"dotenv_size":                  *limits.DotenvSize,
			"max_artifacts_size":           int64(limits.MaxArtifactsSize),
			"max_yaml_size_bytes":          limits.MaxYAMLSizeBytes,
			"max_yaml_depth":               int64(limits.MaxYAMLDepth),
		}
		for _, d := range defaults {
			if got, ok := byKey[d.Key]; !ok {
				t.Errorf("LimitDefaults() names %q, which is not a field of Limits", d.Key)
			} else if got != d.Value {
				t.Errorf("%s is %d in the table and %d in DefaultLimits(); the two would disagree in the report and in the check", d.Key, d.Value, got)
			}
		}
		if len(byKey) != len(defaults) {
			t.Errorf("Limits has %d fields and LimitDefaults() %d rows; a limit without a row has no provenance and no glci init support", len(byKey), len(defaults))
		}
	})

	t.Run("the_table_is_fresh_on_every_call", func(t *testing.T) {
		t.Parallel()

		first := gitlabver.LimitDefaults()
		first[0].Value = -1
		if gitlabver.LimitDefaults()[0].Value != 150 {
			t.Error("LimitDefaults() hands out a shared slice; a caller that writes to it changes the defaults for every other target in the process")
		}
	})
}

func TestMatrixLimitIsAConstantOfGitLabAndNotAKeyOfGitlabLimits(t *testing.T) {
	t.Parallel()

	t.Run("the_number_follows_the_release_that_raised_it", func(t *testing.T) {
		t.Parallel()

		t.Log("the tags of gitlab-org/gitlab: PARALLEL_LIMIT is 50 at v15.7.0-ee and 200 at v15.8.0-ee")
		for _, tc := range []struct {
			version string
			want    int
		}{
			{"12.0", 50},
			{"14.0", 50},
			{"15.7", 50},
			{"15.8", 200},
			{"15.9", 200},
			{"16.11", 200},
			{"17.5", 200},
			{"19.2", 200},
			{"25.0", 200},
		} {
			if got := targetAt(t, tc.version).MatrixLimit(); got != tc.want {
				t.Errorf("target %s allows %d combinations of parallel:matrix and as many in parallel:, want %d", tc.version, got, tc.want)
			}
		}

		var zero gitlabver.Target
		if got := zero.MatrixLimit(); got != 200 {
			t.Errorf("the zero Target allows %d matrix combinations, want 200", got)
		}
	})

	t.Run("gitlab_limits_has_no_key_for_it", func(t *testing.T) {
		t.Parallel()

		wantFields := []string{"CIMaxIncludes", "CINeedsSizeLimit", "CIMaxTotalYAMLSizeBytes", "DotenvVariables", "DotenvSize", "MaxArtifactsSize", "MaxYAMLSizeBytes", "MaxYAMLDepth"}
		limits := reflect.TypeOf(gitlabver.Limits{})
		var gotFields []string
		for i := range limits.NumField() {
			gotFields = append(gotFields, limits.Field(i).Name)
		}
		if diff := cmp.Diff(wantFields, gotFields); diff != "" {
			t.Errorf("the fields of Limits (-want +got): these are the keys of gitlab.limits, and the matrix combination limit is deliberately not one of them (SPEC §9.9)\n%s", diff)
		}
		for _, name := range gotFields {
			if strings.Contains(strings.ToLower(name), "matrix") {
				t.Errorf("Limits has the field %s; the combination limit of parallel:matrix is a constant of the GitLab source and cannot be stated per project (SPEC §9.9)", name)
			}
		}
		for _, d := range gitlabver.LimitDefaults() {
			if strings.Contains(d.Key, "matrix") || strings.Contains(d.Key, "parallel") {
				t.Errorf("LimitDefaults() offers the key %q; it would appear in the gitlab.limits section glci init writes", d.Key)
			}
		}
	})

	t.Run("a_project_cannot_override_it_through_the_configuration", func(t *testing.T) {
		t.Parallel()

		target, failures := gitlabver.Resolve(gitlabver.Sources{
			Flag:   "17.11",
			Limits: gitlabver.Limits{CIMaxIncludes: 1, CINeedsSizeLimit: new(1), CIMaxTotalYAMLSizeBytes: 1},
		})
		if len(failures) != 0 {
			t.Fatalf("Resolve reported %s", renderFailures(failures))
		}
		if got := target.MatrixLimit(); got != 200 {
			t.Errorf("a configuration that squeezed every stated limit changed the matrix limit to %d, want 200", got)
		}
	})
}

func TestRulePathsLimitIsAConstantOfGitLabAndNotAKeyOfGitlabLimits(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"12.0", "14.0", "16.11", "17.5", "18.11", "25.0"} {
		if got := targetAt(t, version).RulePathsLimit(); got != 50 {
			t.Errorf("target %s allows %d paths in one rules:exists or rules:changes, want 50 (one row: no boundary is established, SPEC §9.9)", version, got)
		}
	}

	var zero gitlabver.Target
	if got := zero.RulePathsLimit(); got != 50 {
		t.Errorf("the zero Target allows %d paths, want 50", got)
	}

	target, failures := gitlabver.Resolve(gitlabver.Sources{
		Flag:   "17.11",
		Limits: gitlabver.Limits{CIMaxIncludes: 1, CINeedsSizeLimit: new(1), CIMaxTotalYAMLSizeBytes: 1},
	})
	if len(failures) != 0 {
		t.Fatalf("Resolve reported %s", renderFailures(failures))
	}
	if got := target.RulePathsLimit(); got != 50 {
		t.Errorf("a configuration that squeezed every stated limit changed the paths limit to %d, want 50", got)
	}
	if got := target.MatrixLimit(); got != 200 {
		t.Errorf("MatrixLimit = %d next to RulePathsLimit, want 200: the shared table reader mixed the two tables", got)
	}

	for _, d := range gitlabver.LimitDefaults() {
		if strings.Contains(d.Key, "paths") || strings.Contains(d.Key, "rules") {
			t.Errorf("LimitDefaults() offers the key %q; the paths limit of a rule is a constant of the GitLab source, not a setting", d.Key)
		}
	}
}

func TestWithDefaultsFillsInWhatTheProjectDidNotState(t *testing.T) {
	t.Parallel()

	defaults := gitlabver.DefaultLimits()

	cases := []struct {
		name   string
		stated gitlabver.Limits
		want   gitlabver.Limits
	}{
		{
			name:   "nothing_stated",
			stated: gitlabver.Limits{},
			want:   defaults,
		},
		{
			name:   "everything_stated",
			stated: gitlabver.Limits{CIMaxIncludes: 30, CINeedsSizeLimit: new(10), CIMaxTotalYAMLSizeBytes: 1024, DotenvVariables: new(5), DotenvSize: new(int64(2048)), MaxArtifactsSize: 7, MaxYAMLSizeBytes: 4096, MaxYAMLDepth: 20},
			want:   gitlabver.Limits{CIMaxIncludes: 30, CINeedsSizeLimit: new(10), CIMaxTotalYAMLSizeBytes: 1024, DotenvVariables: new(5), DotenvSize: new(int64(2048)), MaxArtifactsSize: 7, MaxYAMLSizeBytes: 4096, MaxYAMLDepth: 20},
		},
		{
			name:   "dotenv_keys_stated_the_rest_defaulted",
			stated: gitlabver.Limits{DotenvVariables: new(40), DotenvSize: new(int64(10240)), MaxArtifactsSize: defaults.MaxArtifactsSize, MaxYAMLSizeBytes: defaults.MaxYAMLSizeBytes, MaxYAMLDepth: defaults.MaxYAMLDepth},
			want:   gitlabver.Limits{CIMaxIncludes: defaults.CIMaxIncludes, CINeedsSizeLimit: defaults.CINeedsSizeLimit, CIMaxTotalYAMLSizeBytes: defaults.CIMaxTotalYAMLSizeBytes, DotenvVariables: new(40), DotenvSize: new(int64(10240)), MaxArtifactsSize: defaults.MaxArtifactsSize, MaxYAMLSizeBytes: defaults.MaxYAMLSizeBytes, MaxYAMLDepth: defaults.MaxYAMLDepth},
		},
		{
			name:   "one_key_stated_the_rest_defaulted",
			stated: gitlabver.Limits{CINeedsSizeLimit: new(7)},
			want:   gitlabver.Limits{CIMaxIncludes: defaults.CIMaxIncludes, CINeedsSizeLimit: new(7), CIMaxTotalYAMLSizeBytes: defaults.CIMaxTotalYAMLSizeBytes, DotenvVariables: defaults.DotenvVariables, DotenvSize: defaults.DotenvSize, MaxArtifactsSize: defaults.MaxArtifactsSize, MaxYAMLSizeBytes: defaults.MaxYAMLSizeBytes, MaxYAMLDepth: defaults.MaxYAMLDepth},
		},
		{
			name:   "a_larger_number_than_the_default_is_the_corporate_instance_case",
			stated: gitlabver.Limits{CIMaxIncludes: 1000},
			want:   gitlabver.Limits{CIMaxIncludes: 1000, CINeedsSizeLimit: defaults.CINeedsSizeLimit, CIMaxTotalYAMLSizeBytes: defaults.CIMaxTotalYAMLSizeBytes, DotenvVariables: defaults.DotenvVariables, DotenvSize: defaults.DotenvSize, MaxArtifactsSize: defaults.MaxArtifactsSize, MaxYAMLSizeBytes: defaults.MaxYAMLSizeBytes, MaxYAMLDepth: defaults.MaxYAMLDepth},
		},
		{
			name:   "a_negative_number_is_not_stated",
			stated: gitlabver.Limits{CIMaxIncludes: -1, CINeedsSizeLimit: new(-50), CIMaxTotalYAMLSizeBytes: -1, DotenvVariables: new(-1), DotenvSize: new(int64(-1)), MaxArtifactsSize: -1, MaxYAMLSizeBytes: -1, MaxYAMLDepth: -1},
			want:   defaults,
		},
		{
			name:   "a_stated_artifact_limit_wins",
			stated: gitlabver.Limits{MaxArtifactsSize: 1},
			want:   gitlabver.Limits{CIMaxIncludes: defaults.CIMaxIncludes, CINeedsSizeLimit: defaults.CINeedsSizeLimit, CIMaxTotalYAMLSizeBytes: defaults.CIMaxTotalYAMLSizeBytes, DotenvVariables: defaults.DotenvVariables, DotenvSize: defaults.DotenvSize, MaxArtifactsSize: 1, MaxYAMLSizeBytes: defaults.MaxYAMLSizeBytes, MaxYAMLDepth: defaults.MaxYAMLDepth},
		},
		{
			name:   "zero_is_not_stated_for_the_instance_settings",
			stated: gitlabver.Limits{CIMaxIncludes: 0, CIMaxTotalYAMLSizeBytes: 0, MaxArtifactsSize: 0, MaxYAMLSizeBytes: 0, MaxYAMLDepth: 0},
			want:   defaults,
		},
		{
			name:   "zero_forbids_the_three_plan_limits",
			stated: gitlabver.Limits{CINeedsSizeLimit: new(0), DotenvVariables: new(0), DotenvSize: new(int64(0))},
			want:   gitlabver.Limits{CIMaxIncludes: defaults.CIMaxIncludes, CINeedsSizeLimit: new(0), CIMaxTotalYAMLSizeBytes: defaults.CIMaxTotalYAMLSizeBytes, DotenvVariables: new(0), DotenvSize: new(int64(0)), MaxArtifactsSize: defaults.MaxArtifactsSize, MaxYAMLSizeBytes: defaults.MaxYAMLSizeBytes, MaxYAMLDepth: defaults.MaxYAMLDepth},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, tc.stated.WithDefaults()); diff != "" {
				t.Errorf("WithDefaults() of %+v (-want +got): what the project stated wins, the rest comes from the defaults (SPEC §9.9)\n%s", tc.stated, diff)
			}
			once := tc.stated.WithDefaults()
			if diff := cmp.Diff(once, once.WithDefaults()); diff != "" {
				t.Errorf("WithDefaults() is not idempotent (-once +twice)\n%s", diff)
			}
		})
	}
}

func TestTagsLimitAppearsInItsRelease(t *testing.T) {
	t.Parallel()

	tests := []struct {
		version string
		want    int
		limited bool
	}{
		{"14.2", 0, false},
		{"14.3", 50, true},
		{"25.0", 50, true},
	}
	for _, tt := range tests {
		if got, limited := targetAt(t, tt.version).TagsLimit(); got != tt.want || limited != tt.limited {
			t.Errorf("target %s: TagsLimit = %d, %v, want %d, %v", tt.version, got, limited, tt.want, tt.limited)
		}
	}

	var zero gitlabver.Target
	if got, limited := zero.TagsLimit(); got != 50 || !limited {
		t.Errorf("the zero Target: TagsLimit = %d, %v, want 50, true", got, limited)
	}
}

func TestCommandsNestingLimitFollowsTheVersionOfTheTarget(t *testing.T) {
	t.Parallel()

	for version, want := range map[string]int{"12.0": 2, "13.8": 2, "13.9": 10, "25.0": 10} {
		if got := targetAt(t, version).CommandsNestingLimit(); got != want {
			t.Errorf("target %s: CommandsNestingLimit = %d, want %d", version, got, want)
		}
	}

	var zero gitlabver.Target
	if got := zero.CommandsNestingLimit(); got != 10 {
		t.Errorf("the zero Target: CommandsNestingLimit = %d, want 10", got)
	}
}

func TestComponentsLimitFollowsTheVersionOfTheTarget(t *testing.T) {
	t.Parallel()

	tests := []struct {
		version string
		want    int
		why     string
	}{
		{"12.0", 10, "COMPONENTS_LIMIT is 10 before v16.9.0"},
		{"16.8", 10, "the last version below v16.9.0"},
		{"16.9", 30, "the first version with 30"},
		{"18.4", 30, "the last version below v18.5.0"},
		{"18.5", 100, "the first version with 100"},
		{"25.0", 100, "newer than every row"},
	}
	for _, tt := range tests {
		if got := targetAt(t, tt.version).ComponentsLimit(); got != tt.want {
			t.Errorf("target %s: ComponentsLimit = %d, want %d (%s)", tt.version, got, tt.want, tt.why)
		}
	}

	var zero gitlabver.Target
	if got := zero.ComponentsLimit(); got != 100 {
		t.Errorf("the zero Target: ComponentsLimit = %d, want 100", got)
	}
}
