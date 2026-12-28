package vars_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/vars"
)

// Ratchets: a row moving between groups is a decision, changed in the same diff as the table
const (
	wantEnvRows          = 145
	wantEnvFirstRows     = 73
	wantProfileFirstRows = 69
	wantDeclaredRefRows  = 3
)

var declaredRefRows = map[string]bool{
	"CI_COMMIT_BRANCH":   true,
	"CI_COMMIT_REF_SLUG": true,
	"CI_COMMIT_TAG":      true,
}

var modelledJobRows = []string{
	"CI_DISPOSABLE_ENVIRONMENT",
	"CI_ENVIRONMENT_ACTION",
	"CI_ENVIRONMENT_ID",
	"CI_ENVIRONMENT_NAME",
	"CI_ENVIRONMENT_SLUG",
	"CI_ENVIRONMENT_TIER",
	"CI_ENVIRONMENT_URL",
	"CI_JOB_GROUP_NAME",
	"CI_JOB_ID",
	"CI_JOB_IMAGE",
	"CI_JOB_MANUAL",
	"CI_JOB_NAME",
	"CI_JOB_NAME_SLUG",
	"CI_JOB_STAGE",
	"CI_JOB_STARTED_AT",
	"CI_JOB_STARTED_AT_SLUG",
	"CI_JOB_STATUS",
	"CI_JOB_TIMEOUT",
	"CI_JOB_URL",
	"CI_NODE_INDEX",
	"CI_NODE_TOTAL",
	"CI_SHARED_ENVIRONMENT",
}

var ciSources = []string{
	"push", "tag", "merge_request_event", "schedule", "api", "web", "trigger",
	"external_pull_request_event", "chat", "pipeline", "parent_pipeline",
}

const sentinelPrefix = "sentinel:"

func sentinelEnviron(source string) map[string]string {
	m := map[string]string{}
	for _, d := range vars.Table() {
		m[d.Name] = sentinelPrefix + d.Name
	}
	if source == "tag" {
		m["CI_PIPELINE_SOURCE"] = "push"
	} else {
		m["CI_PIPELINE_SOURCE"] = source
		delete(m, "CI_COMMIT_TAG")
	}
	return m
}

func withGitLabCI(m map[string]string, value string, set bool) map[string]string {
	out := make(map[string]string, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	delete(out, "GITLAB_CI")
	if set {
		out["GITLAB_CI"] = value
	}
	return out
}

func fullJob() *vars.Job {
	return &vars.Job{
		ID: 7, Name: "build 1/2", Stage: "test",
		StartedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		NodeIndex: 1, NodeTotal: 2,
		Environment: vars.Environment{Name: "review/x", URL: "https://review.example.com", Tier: "staging"},
	}
}

var fixedNow = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

func TestInsideCI(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  vars.Environ
		want bool
	}{
		{"nil environ", nil, false},
		{"absent", env(map[string]string{"CI": "true"}), false},
		{"true", env(map[string]string{"GITLAB_CI": "true"}), true},
		{"false", env(map[string]string{"GITLAB_CI": "false"}), false},
		{"upper case", env(map[string]string{"GITLAB_CI": "TRUE"}), false},
		{"title case", env(map[string]string{"GITLAB_CI": "True"}), false},
		{"empty", env(map[string]string{"GITLAB_CI": ""}), false},
		{"padded", env(map[string]string{"GITLAB_CI": " true"}), false},
		{"one", env(map[string]string{"GITLAB_CI": "1"}), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := vars.InsideCI(tt.env); got != tt.want {
				t.Errorf("InsideCI = %v, want %v", got, tt.want)
			}
			res, _ := vars.Synthesize(vars.Facts{Env: tt.env, Now: fixedNow}, vars.MomentRules)
			if res.InsideCI != tt.want {
				t.Errorf("Result.InsideCI = %v, want %v (the mode InsideCI decides)", res.InsideCI, tt.want)
			}
		})
	}
}

func TestInsideCIEnvironmentAnswersTheTable(t *testing.T) {
	t.Parallel()
	isJobRow := map[string]bool{}
	for _, n := range modelledJobRows {
		isJobRow[n] = true
	}
	names := vars.Names()
	var notInTable []string
	for _, n := range modelledJobRows {
		if _, found := slices.BinarySearch(names, n); !found {
			notInTable = append(notInTable, n)
		}
	}
	if len(notInTable) > 0 {
		t.Fatalf("job rows not in the table: %v", notInTable)
	}

	fromEnv := map[string]bool{}
	cells, filtered := 0, 0
	for _, source := range ciSources {
		for _, moment := range []vars.Moment{vars.MomentRules, vars.MomentJob} {
			for _, job := range []*vars.Job{nil, fullJob()} {
				m := withGitLabCI(sentinelEnviron(source), "true", true)
				res, _ := vars.Synthesize(vars.Facts{Env: env(m), Job: job, Now: fixedNow}, moment)
				if !res.InsideCI {
					t.Fatalf("%s: Result.InsideCI is false under GITLAB_CI=true", source)
				}
				for _, p := range res.Vars {
					cells++
					if isJobRow[p.Name] {
						if p.Source == vars.SourceEnv || (p.Defined && p.Value == m[p.Name]) {
							t.Errorf("%s/%v/job=%v: job row %s = %q from %s, want never the environment",
								source, moment, job != nil, p.Name, p.Value, p.Source)
						}
						continue
					}
					if !p.Defined {
						filtered++
						continue
					}
					if p.Source != vars.SourceEnv || p.Value != m[p.Name] {
						t.Errorf("%s/%v/job=%v: %s = %q from %s, want %q from %s",
							source, moment, job != nil, p.Name, p.Value, p.Source, m[p.Name], vars.SourceEnv)
						continue
					}
					fromEnv[p.Name] = true
				}
			}
		}
	}

	if len(fromEnv) != wantEnvRows {
		t.Errorf("%d rows answered by the environment, want %d", len(fromEnv), wantEnvRows)
	}
	if len(modelledJobRows) != len(names)-wantEnvRows {
		t.Errorf("%d job rows + %d environment rows != %d rows in the table",
			len(modelledJobRows), wantEnvRows, len(names))
	}
	var unreached []string
	for _, n := range names {
		if !fromEnv[n] && !isJobRow[n] {
			unreached = append(unreached, n)
		}
	}
	if diff := cmp.Diff([]string(nil), unreached); diff != "" {
		t.Errorf("rows the filter never let through in any source (-want +got):\n%s", diff)
	}
	t.Logf("%d/%d rows from the environment, %d job rows; %d cells, %d removed by the filter",
		len(fromEnv), len(names), len(modelledJobRows), cells, filtered)
}

func TestProfileOutranksTheEnvironment(t *testing.T) {
	t.Parallel()
	isJobRow := map[string]bool{}
	for _, n := range modelledJobRows {
		isJobRow[n] = true
	}
	sourcesOf := map[string]map[vars.Source]bool{}
	for _, source := range ciSources {
		for _, moment := range []vars.Moment{vars.MomentRules, vars.MomentJob} {
			for _, job := range []*vars.Job{nil, fullJob()} {
				m := withGitLabCI(sentinelEnviron(source), "true", true)
				stated := map[string]string{}
				for _, d := range vars.Table() {
					stated[d.Name] = "profile:" + d.Name
				}
				delete(stated, "CI_PIPELINE_SOURCE")
				delete(stated, "CI_COMMIT_REF_NAME")
				delete(stated, "CI_COMMIT_REF_PROTECTED")
				prof := vars.Profile{Source: source, Ref: "main", Variables: stated}
				if source == "tag" {
					prof = vars.Profile{Source: "push", Ref: "v1.0.0", Tag: true, Variables: stated}
				}
				res, _ := vars.Synthesize(vars.Facts{Env: env(m), Profile: prof, Job: job, Now: fixedNow}, moment)
				for _, p := range res.Vars {
					if !p.Defined {
						continue
					}
					if isJobRow[p.Name] {
						if p.Source == vars.SourceEnv {
							t.Errorf("%s: job row %s read the environment", source, p.Name)
						}
						continue
					}
					switch p.Source {
					case vars.SourceEnv:
						if p.Value != m[p.Name] {
							t.Errorf("%s: %s = %q from the environment, want %q", source, p.Name, p.Value, m[p.Name])
						}
					case vars.SourceProfile:
						if want, ok := stated[p.Name]; ok && p.Value != want {
							t.Errorf("%s: %s = %q from the profile, want %q", source, p.Name, p.Value, want)
						}
					case vars.SourceDerived:
						want := prof.Ref
						if p.Name == "CI_COMMIT_REF_SLUG" {
							want = vars.Slug(prof.Ref)
						}
						if !declaredRefRows[p.Name] || p.Value != want {
							t.Errorf("%s: %s = %q derived, want only a row of the declared ref, %q", source, p.Name, p.Value, want)
						}
					default:
						t.Errorf("%s: %s = %q from %s, want the profile, the environment or the declared ref",
							source, p.Name, p.Value, p.Source)
					}
					if sourcesOf[p.Name] == nil {
						sourcesOf[p.Name] = map[vars.Source]bool{}
					}
					sourcesOf[p.Name][p.Source] = true
				}
			}
		}
	}
	envFirst, profileFirst, fromRef := 0, 0, 0
	for name, s := range sourcesOf {
		switch {
		case len(s) != 1:
			t.Errorf("%s came from %v across runs, want one source", name, s)
		case s[vars.SourceEnv]:
			envFirst++
		case s[vars.SourceProfile]:
			profileFirst++
		case s[vars.SourceDerived]:
			fromRef++
		}
	}
	if envFirst != wantEnvFirstRows || profileFirst != wantProfileFirstRows || fromRef != wantDeclaredRefRows {
		t.Errorf("%d rows environment first, %d profile first, %d from the declared ref, want %d, %d and %d",
			envFirst, profileFirst, fromRef, wantEnvFirstRows, wantProfileFirstRows, wantDeclaredRefRows)
	}
	if envFirst+profileFirst+fromRef != wantEnvRows {
		t.Errorf("%d + %d + %d rows != %d environment rows", envFirst, profileFirst, fromRef, wantEnvRows)
	}
	t.Logf("%d rows environment first, %d profile first, %d from the declared ref", envFirst, profileFirst, fromRef)
}

func TestDeclaredRefOutranksTheEnvironment(t *testing.T) {
	t.Parallel()
	around := map[string]string{
		"GITLAB_CI":               "true",
		"CI_PIPELINE_SOURCE":      "push",
		"CI_COMMIT_REF_NAME":      "main",
		"CI_COMMIT_BRANCH":        "main",
		"CI_COMMIT_REF_SLUG":      "main",
		"CI_COMMIT_REF_PROTECTED": "true",
	}
	type want struct {
		value   string
		defined bool
		source  vars.Source
	}
	absent := want{}
	tests := []struct {
		name    string
		profile vars.Profile
		refFlag string
		want    map[string]want
	}{
		{"profile ref", vars.Profile{Ref: "feature"}, "", map[string]want{
			"CI_COMMIT_REF_NAME":      {"feature", true, vars.SourceProfile},
			"CI_COMMIT_BRANCH":        {"feature", true, vars.SourceDerived},
			"CI_COMMIT_REF_SLUG":      {"feature", true, vars.SourceDerived},
			"CI_COMMIT_TAG":           absent,
			"CI_COMMIT_REF_PROTECTED": {"false", true, vars.SourceProfile},
		}},
		{"profile ref protected", vars.Profile{Ref: "Feature/X", Protected: true}, "", map[string]want{
			"CI_COMMIT_REF_NAME":      {"Feature/X", true, vars.SourceProfile},
			"CI_COMMIT_BRANCH":        {"Feature/X", true, vars.SourceDerived},
			"CI_COMMIT_REF_SLUG":      {"feature-x", true, vars.SourceDerived},
			"CI_COMMIT_TAG":           absent,
			"CI_COMMIT_REF_PROTECTED": {"true", true, vars.SourceProfile},
		}},
		{"ref flag", vars.Profile{}, "feature", map[string]want{
			"CI_COMMIT_REF_NAME":      {"feature", true, vars.SourceFlag},
			"CI_COMMIT_BRANCH":        {"feature", true, vars.SourceDerived},
			"CI_COMMIT_REF_SLUG":      {"feature", true, vars.SourceDerived},
			"CI_COMMIT_TAG":           absent,
			"CI_COMMIT_REF_PROTECTED": {"false", true, vars.SourceProfile},
		}},
		{"ref flag over a HEAD profile", vars.Profile{Ref: "HEAD"}, "feature", map[string]want{
			"CI_COMMIT_REF_NAME": {"feature", true, vars.SourceFlag},
			"CI_COMMIT_BRANCH":   {"feature", true, vars.SourceDerived},
			"CI_COMMIT_REF_SLUG": {"feature", true, vars.SourceDerived},
		}},
		{"profile tag", vars.Profile{Source: "push", Ref: "v1.2.3", Tag: true}, "", map[string]want{
			"CI_COMMIT_REF_NAME":      {"v1.2.3", true, vars.SourceProfile},
			"CI_COMMIT_TAG":           {"v1.2.3", true, vars.SourceDerived},
			"CI_COMMIT_REF_SLUG":      {"v1-2-3", true, vars.SourceDerived},
			"CI_COMMIT_BRANCH":        absent,
			"CI_COMMIT_REF_PROTECTED": {"false", true, vars.SourceProfile},
		}},
		{"no ref declared", vars.Profile{}, "", map[string]want{
			"CI_COMMIT_REF_NAME":      {"main", true, vars.SourceEnv},
			"CI_COMMIT_BRANCH":        {"main", true, vars.SourceEnv},
			"CI_COMMIT_REF_SLUG":      {"main", true, vars.SourceEnv},
			"CI_COMMIT_TAG":           absent,
			"CI_COMMIT_REF_PROTECTED": {"true", true, vars.SourceEnv},
		}},
		{"HEAD is not a declared ref", vars.Profile{Ref: "HEAD"}, "", map[string]want{
			"CI_COMMIT_REF_NAME":      {"main", true, vars.SourceEnv},
			"CI_COMMIT_BRANCH":        {"main", true, vars.SourceEnv},
			"CI_COMMIT_REF_SLUG":      {"main", true, vars.SourceEnv},
			"CI_COMMIT_TAG":           absent,
			"CI_COMMIT_REF_PROTECTED": {"true", true, vars.SourceEnv},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, _ := vars.Synthesize(vars.Facts{
				Env: env(around), Profile: tt.profile, RefFlag: tt.refFlag, Now: fixedNow,
			}, vars.MomentRules)
			got := map[string]want{}
			for name := range tt.want {
				p := predef(t, res, name)
				if p.Defined {
					got[name] = want{p.Value, true, p.Source}
				} else {
					got[name] = absent
				}
			}
			if diff := cmp.Diff(tt.want, got, cmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("ref variables (-want +got):\n%s", diff)
			}
		})
	}
}

func TestOutsideCIEnvironmentIsNotASource(t *testing.T) {
	t.Parallel()
	modes := []struct {
		name  string
		value string
		set   bool
	}{
		{"absent", "", false},
		{"false", "false", true},
		{"upper case", "TRUE", true},
		{"empty", "", true},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			for _, source := range ciSources {
				for _, moment := range []vars.Moment{vars.MomentRules, vars.MomentJob} {
					m := withGitLabCI(sentinelEnviron(source), mode.value, mode.set)
					res, _ := vars.Synthesize(vars.Facts{Env: env(m), Job: fullJob(), Now: fixedNow}, moment)
					if res.InsideCI {
						t.Errorf("%s: Result.InsideCI is true", source)
					}
					for _, p := range res.Vars {
						if p.Source == vars.SourceEnv || strings.Contains(p.Value, sentinelPrefix) {
							t.Errorf("%s/%v: %s = %q from %s, want nothing from the environment",
								source, moment, p.Name, p.Value, p.Source)
						}
					}
				}
			}
		})
	}
}

func TestInsideCIAddsNoNamesBeyondTheTable(t *testing.T) {
	t.Parallel()
	extra := []string{"CI_NOT_A_PREDEFINED", "CI_SERVER_SECRET_EXTRA", "GITLAB_NOT_A_PREDEFINED"}
	m := map[string]string{"GITLAB_CI": "true", "CI_COMMIT_SHA": headSHA}
	for _, n := range extra {
		if slices.Contains(vars.Names(), n) {
			t.Fatalf("%s is in the table; pick a name that is not", n)
		}
		m[n] = "leaked"
	}
	res, _ := vars.Synthesize(vars.Facts{Env: env(m), Now: fixedNow}, vars.MomentJob)
	if len(res.Vars) != len(vars.Table()) {
		t.Errorf("result has %d variables, want one per row of the table (%d)", len(res.Vars), len(vars.Table()))
	}
	store := vars.NewStore()
	res.Put(store)
	for _, n := range extra {
		if p, ok := res.Lookup(n); ok {
			t.Errorf("%s is in the predefined set: %+v", n, p)
		}
		if v, ok := store.Lookup(n); ok {
			t.Errorf("%s reached the store: %+v", n, v)
		}
	}
	for _, p := range res.Vars {
		if p.Value == "leaked" {
			t.Errorf("%s carries the value of a name outside the table", p.Name)
		}
	}
	if p := predef(t, res, "CI_COMMIT_SHA"); p.Source != vars.SourceEnv || p.Value != headSHA {
		t.Errorf("control: CI_COMMIT_SHA = %q from %s, want the environment", p.Value, p.Source)
	}
}
