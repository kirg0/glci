package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
)

func TestJobTableResolvesAReferenceToAnyLevel(t *testing.T) {
	t.Parallel()

	const pass = "zzz-pass-value"
	tests := []struct {
		name string
		why  string
		put  func(*jobTables)
	}{
		{"saved", "tail 537: a saved default declared after the job variable", func(t *jobTables) {
			t.saved = []vars.Var{{Name: "ZZZ_PASS", Value: pass, Level: vars.LevelSaved}}
		}},
		{"secret", "tail 537: a secret declared in config.yml", func(t *jobTables) {
			t.secrets = []vars.Var{{Name: "ZZZ_PASS", Value: pass, Masked: true, Level: vars.LevelSecret}}
		}},
		{"--var", "tail 537: a variable of the command line", func(t *jobTables) {
			t.cli = []vars.Var{{Name: "ZZZ_PASS", Value: pass, Level: vars.LevelCLI}}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tables := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}
			tc.put(&tables)
			rj := zzzJob(nil)
			rj.Env = zzzVars("ZZZ_URL", "u:$ZZZ_PASS")

			got, _ := tables.of(rj, 1, time.Time{})
			want := "ZZZ_URL=u:" + pass
			if !slices.Contains(got.env, want) {
				t.Errorf("why: %s\nenv lacks %q (the job variable is read before the lower level is put in): %q", tc.why, want, got.env)
			}
			if !slices.Contains(got.serviceEnv, want) {
				t.Errorf("why: %s\nservice env lacks %q: %q", tc.why, want, got.serviceEnv)
			}
		})
	}
}

func TestRunJobStartsOverACycleOutsideTheRulesStore(t *testing.T) {
	t.Parallel()

	for name, setup := range map[string]jobSetup{
		"a secret closes it": {
			rj: func(rj *model.ResolvedJob) { rj.Env = zzzVars("A", "$B") },
			rc: func(c *jobRunContext) {
				c.tables.secrets = []vars.Var{{Name: "B", Value: "$A", Level: vars.LevelSecret}}
			},
		},
		"a rule variable closes it": {
			rj: func(rj *model.ResolvedJob) { rj.Env = zzzVars("A", "$B", "B", "$A") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			checkJobStartsOverACycle(t, setup)
		})
	}
}

func checkJobStartsOverACycle(t *testing.T, setup jobSetup) {
	t.Helper()

	got := runFake(t, setup)
	if got.err != nil || len(got.jobs.created) != 1 {
		t.Fatalf("err = %v, containers = %d, want nil and 1: a cycle is a warning, the job starts", got.err, len(got.jobs.created))
	}
	var mine []string
	for _, e := range got.jobs.created[0].Spec.Env {
		if strings.HasPrefix(e, "A=") || strings.HasPrefix(e, "B=") {
			mine = append(mine, e)
		}
	}
	if diff := cmp.Diff([]string{"A=$A", "B=$B"}, mine); diff != "" {
		t.Errorf("A and B in env (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{`job "build": circular variable reference detected: ["A", "B"]`}, got.warns); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
}

func TestJobTableExpandsTheEnvironmentURLAtTheRunnerStep(t *testing.T) {
	t.Parallel()

	tables := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}
	rj := zzzJob(func(rj *model.ResolvedJob) {
		rj.Environment = &model.Environment{Name: "zzz-env", URL: "https://$APP_HOST/x"}
	})
	rj.Env = zzzVars("APP_HOST", "example.com", "LINK", "$CI_ENVIRONMENT_URL")

	got, _ := tables.of(rj, 1, time.Time{})
	for _, want := range []string{
		"CI_ENVIRONMENT_URL=https://example.com/x",
		"LINK=https://$APP_HOST/x",
	} {
		if !slices.Contains(got.env, want) {
			t.Errorf("env lacks %q: the URL is expanded once, by the runner step, and a reference to it is not scanned again\nenv: %q", want, got.env)
		}
	}
}
