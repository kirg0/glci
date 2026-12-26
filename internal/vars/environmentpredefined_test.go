package vars_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/vars"
)

type envVar struct {
	Name    string
	Value   string
	Defined bool
}

func TestEnvironmentPredefinedByMoment(t *testing.T) {
	t.Parallel()

	full := vars.Environment{Name: "probe", URL: "https://x.example.com/$A", Tier: "staging", Action: "prepare"}
	bare := vars.Environment{Name: "probe"}
	prod := vars.Environment{Name: "production"}

	rows := []struct {
		name   string
		why    string
		env    vars.Environment
		moment vars.Moment
		want   []envVar
	}{
		{
			name: "rules, every key written", why: "tier and url of the YAML are job-stated, slug and id do not exist before the environment is saved",
			env: full, moment: vars.MomentRules,
			want: []envVar{
				{"CI_ENVIRONMENT_ACTION", "prepare", true},
				{"CI_ENVIRONMENT_NAME", "probe", true},
				{"CI_ENVIRONMENT_TIER", "staging", true},
				{"CI_ENVIRONMENT_URL", "https://x.example.com/$A", true},
			},
		},
		{
			name: "rules, name only", why: "the tier is not derived from the name on rules, action defaults to start, no url is null",
			env: bare, moment: vars.MomentRules,
			want: []envVar{
				{"CI_ENVIRONMENT_ACTION", "start", true},
				{"CI_ENVIRONMENT_NAME", "probe", true},
				{"CI_ENVIRONMENT_TIER", "", false},
				{"CI_ENVIRONMENT_URL", "", false},
			},
		},
		{
			name: "rules, name production", why: "a tier derived from the name is cut on rules as for any other name",
			env: prod, moment: vars.MomentRules,
			want: []envVar{
				{"CI_ENVIRONMENT_ACTION", "start", true},
				{"CI_ENVIRONMENT_NAME", "production", true},
				{"CI_ENVIRONMENT_TIER", "", false},
				{"CI_ENVIRONMENT_URL", "", false},
			},
		},
		{
			name: "rules, no environment", why: "a job without environment: sees none of the keys defined",
			env: vars.Environment{}, moment: vars.MomentRules,
			want: []envVar{
				{"CI_ENVIRONMENT_ACTION", "", false},
				{"CI_ENVIRONMENT_NAME", "", false},
				{"CI_ENVIRONMENT_TIER", "", false},
				{"CI_ENVIRONMENT_URL", "", false},
			},
		},
		{
			name: "job, name production", why: "control run of the row above: at the job moment the tier comes from the name, and slug and id exist",
			env: prod, moment: vars.MomentJob,
			want: []envVar{
				{"CI_ENVIRONMENT_ACTION", "start", true},
				{"CI_ENVIRONMENT_ID", "9764123", true},
				{"CI_ENVIRONMENT_NAME", "production", true},
				{"CI_ENVIRONMENT_SLUG", "production", true},
				{"CI_ENVIRONMENT_TIER", "production", true},
				{"CI_ENVIRONMENT_URL", "", false},
			},
		},
		{
			name: "job, name only", why: "control run: an unmatched name gives tier other",
			env: bare, moment: vars.MomentJob,
			want: []envVar{
				{"CI_ENVIRONMENT_ACTION", "start", true},
				{"CI_ENVIRONMENT_ID", "112007602", true},
				{"CI_ENVIRONMENT_NAME", "probe", true},
				{"CI_ENVIRONMENT_SLUG", "probe", true},
				{"CI_ENVIRONMENT_TIER", "other", true},
				{"CI_ENVIRONMENT_URL", "", false},
			},
		},
		{
			name: "job, every key written", why: "an explicit tier outranks the one derived from the name; url stays as written",
			env: full, moment: vars.MomentJob,
			want: []envVar{
				{"CI_ENVIRONMENT_ACTION", "prepare", true},
				{"CI_ENVIRONMENT_ID", "112007602", true},
				{"CI_ENVIRONMENT_NAME", "probe", true},
				{"CI_ENVIRONMENT_SLUG", "probe", true},
				{"CI_ENVIRONMENT_TIER", "staging", true},
				{"CI_ENVIRONMENT_URL", "https://x.example.com/$A", true},
			},
		},
		{
			name: "job, no environment", why: "control run: none of the six is defined",
			env: vars.Environment{}, moment: vars.MomentJob,
			want: []envVar{
				{"CI_ENVIRONMENT_ACTION", "", false},
				{"CI_ENVIRONMENT_ID", "", false},
				{"CI_ENVIRONMENT_NAME", "", false},
				{"CI_ENVIRONMENT_SLUG", "", false},
				{"CI_ENVIRONMENT_TIER", "", false},
				{"CI_ENVIRONMENT_URL", "", false},
			},
		},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			got, _ := synth(t, vars.Facts{Profile: vars.Profile{Source: "push", Ref: "main"}, Job: &vars.Job{Name: "a", Environment: row.env}}, row.moment)
			var have []envVar
			for _, p := range got.Vars {
				if !slices.ContainsFunc(row.want, func(w envVar) bool { return w.Name == p.Name }) {
					continue
				}
				value := p.Value
				if !p.Defined {
					value = ""
				}
				have = append(have, envVar{p.Name, value, p.Defined})
			}
			if diff := cmp.Diff(row.want, have); diff != "" {
				t.Errorf("CI_ENVIRONMENT_* (-want +got), why: %s\n%s", row.why, diff)
			}
		})
	}
}
