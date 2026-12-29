package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

func TestRunJobWarnsOfAnUndeclaredSecretThatGetsNoValue(t *testing.T) {
	t.Parallel()

	const warning = `job "build": secret DB_PASS gets no value: config.yml declares no secret DB_PASS`
	stored := []vars.Var{{Name: "DB_PASS", Value: zzzSecret, Masked: true, Level: vars.LevelSecret}}
	declared := []config.Secret{{Name: "DB_PASS"}}
	given := vars.Var{Name: "DB_PASS", Value: "zzz-given", Level: vars.LevelCLI}
	tests := []struct {
		name     string
		why      string
		declared []config.Secret
		stored   []vars.Var
		cli      []vars.Var
		yaml     string
		want     []string
	}{
		{name: "not declared", why: "ADR-0462 D4", want: []string{warning}},
		{name: "not declared, in the store", why: "an entry of secrets.enc that config.yml does not declare reaches no job", stored: stored, want: []string{warning}},
		{name: "declared with a value", why: "control", declared: declared, stored: stored},
		{name: "declared without a value", why: "that is the business of sec.missing", declared: declared},
		{name: "given by the YAML", why: "somebody gave a value", yaml: "zzz-yaml"},
		{name: "given by --var", why: "somebody gave a value", cli: []vars.Var{given}},
		{name: "declared protected on an unprotected ref", why: "the value is hidden, the name is declared", declared: []config.Secret{{Name: "DB_PASS", Protected: true}}, stored: stored},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var res CheckResult
			res.loaded.Config.Secrets = tc.declared
			res.stored = tc.stored
			res.variables = newRunVariables(context.Background(), testfs.TempDir(t), LintOptions{}, vars.Local{DefaultBranch: "main"})
			opts := LintOptions{Vars: tc.cli}
			opts.Ref, opts.Source = "feature", "push"

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Secrets = map[string]model.Secret{"DB_PASS": {}}
					if tc.yaml != "" {
						rj.Env = zzzVars("DB_PASS", tc.yaml)
					}
				},
				rc: func(rc *jobRunContext) { rc.tables = newJobTables(res, opts, vars.Facts{ProjectDir: zzzProjectDir}) },
			})

			if got.err != nil {
				t.Errorf("why: %s\nthe job ends in %v, the warning changes no code", tc.why, got.err)
			}
			warns := slices.DeleteFunc(slices.Clone(got.warns), func(w string) bool { return !strings.Contains(w, "DB_PASS") })
			if diff := cmp.Diff(tc.want, warns, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("why: %s\nwarnings about DB_PASS (-want +got):\n%s", tc.why, diff)
			}
			if all := strings.Join(got.warns, "\n") + got.out; strings.Contains(all, zzzSecret) {
				t.Errorf("why: %s\nthe stored value is printed: %q", tc.why, all)
			}
		})
	}
}
