package app

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
)

func TestJobTableEnvironmentVariables(t *testing.T) {
	t.Parallel()

	names := []string{"CI_ENVIRONMENT_NAME", "CI_ENVIRONMENT_ACTION", "CI_ENVIRONMENT_TIER", "CI_ENVIRONMENT_URL"}
	rows := []struct {
		name string
		why  string
		env  *model.Environment
		want map[string]string
		slug string
	}{
		{
			name: "name with a variable",
			why:  "the name is expanded by the job store, and the slug is computed from the expanded name",
			env:  &model.Environment{Name: "review/$CI_COMMIT_REF_SLUG"},
			want: map[string]string{
				"CI_ENVIRONMENT_NAME":   "review/feature-x",
				"CI_ENVIRONMENT_ACTION": "start",
				"CI_ENVIRONMENT_TIER":   "development",
			},
			slug: "review-feature-x-",
		},
		{
			name: "action written",
			why:  "environment:action reaches CI_ENVIRONMENT_ACTION",
			env:  &model.Environment{Name: "probe", Action: "prepare"},
			want: map[string]string{
				"CI_ENVIRONMENT_NAME":   "probe",
				"CI_ENVIRONMENT_ACTION": "prepare",
				"CI_ENVIRONMENT_TIER":   "other",
			},
			slug: "probe",
		},
		{
			name: "unknown variable in the name",
			why:  "an unknown $ZZZ_UNKNOWN expands to nothing",
			env:  &model.Environment{Name: "review/$ZZZ_UNKNOWN"},
			want: map[string]string{
				"CI_ENVIRONMENT_NAME":   "review/",
				"CI_ENVIRONMENT_ACTION": "start",
				"CI_ENVIRONMENT_TIER":   "development",
			},
			slug: "review-",
		},
		{
			name: "tier and url written",
			why:  "deployment_tier and url are passed as written, the url left for the runner to expand",
			env:  &model.Environment{Name: "probe", URL: "https://$CI_COMMIT_REF_SLUG.example.com", DeploymentTier: "staging"},
			want: map[string]string{
				"CI_ENVIRONMENT_NAME":   "probe",
				"CI_ENVIRONMENT_ACTION": "start",
				"CI_ENVIRONMENT_TIER":   "staging",
				"CI_ENVIRONMENT_URL":    "https://$CI_COMMIT_REF_SLUG.example.com",
			},
			slug: "probe",
		},
		{
			name: "no environment",
			why:  "a job without environment: gets none of the six",
			env:  nil,
			want: map[string]string{},
		},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			tables := jobTables{
				facts: vars.Facts{ProjectDir: zzzProjectDir},
				cli:   []vars.Var{{Name: "CI_COMMIT_REF_SLUG", Value: "feature-x", Level: vars.LevelCLI}},
			}
			got, _ := tables.of(zzzJob(func(rj *model.ResolvedJob) { rj.Environment = row.env }), 1, time.Time{})
			have := map[string]string{}
			for _, n := range names {
				if v, ok := got.values.Value(n); ok {
					have[n] = v
				}
			}
			if diff := cmp.Diff(row.want, have); diff != "" {
				t.Errorf("CI_ENVIRONMENT_* of the job (-want +got), why: %s\n%s", row.why, diff)
			}
			slug, hasSlug := got.values.Value("CI_ENVIRONMENT_SLUG")
			_, hasID := got.values.Value("CI_ENVIRONMENT_ID")
			if hasSlug != (row.slug != "") || hasID != (row.slug != "") {
				t.Errorf("slug defined %v, id defined %v, want both %v", hasSlug, hasID, row.slug != "")
			}
			if !strings.HasPrefix(slug, row.slug) {
				t.Errorf("CI_ENVIRONMENT_SLUG = %q, want prefix %q: it is computed from the expanded name", slug, row.slug)
			}
		})
	}
}
