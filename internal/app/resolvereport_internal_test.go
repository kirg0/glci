package app

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/resolve"
)

func TestResolveReportOfSplitsByStopNotByOrder(t *testing.T) {
	t.Parallel()

	find := func(code string, line int, msg string) errs.Error {
		return errs.New(code, errs.At("ci.yml", line, 1), msg)
	}
	listOf := func(es ...errs.Error) errs.List { return errs.List{Errs: es} }
	runCheck := func(t *testing.T, id check.ID, rep *check.ResolveReport) check.Result {
		t.Helper()

		for _, c := range check.ConfigChecks() {
			if c.ID == id {
				return c.Run(t.Context(), check.NewEnv(check.EnvOptions{Resolve: rep}))
			}
		}
		t.Fatalf("check.ConfigChecks has no %s", id)

		return check.Result{}
	}

	tests := []struct {
		name     string
		why      string
		res      LintResult
		wantDiag []string
		wantWarn []string
	}{
		{
			name: "no run-level diagnostics",
			why:  "Diags is the list that stopped the resolve, Warnings the list that did not",
			res: LintResult{
				Reached:  resolve.PhaseTyped,
				Diags:    listOf(find("cfg.spec", 1, "stopping spec finding")),
				Warnings: listOf(find("cfg.spec", 2, "later spec warning"), find("cfg.dupes", 3, "duplicate key")),
			},
			wantDiag: []string{"cfg.spec:stopping spec finding"},
			wantWarn: []string{"cfg.spec:later spec warning", "cfg.dupes:duplicate key"},
		},
		{
			name: "with run-level diagnostics",
			why:  "a non-empty runLevel shifts every index of the old single list; the split must not depend on it",
			res: LintResult{
				Reached:  resolve.PhaseTyped,
				Diags:    listOf(find("cfg.spec", 1, "stopping spec finding")),
				Warnings: listOf(find("cfg.spec", 2, "later spec warning"), find("cfg.dupes", 3, "duplicate key")),
				runLevel: listOf(find("cfg.accepted", 9, "run-level note")),
			},
			wantDiag: []string{"cfg.spec:stopping spec finding"},
			wantWarn: []string{"cfg.accepted:run-level note", "cfg.spec:later spec warning", "cfg.dupes:duplicate key"},
		},
	}

	flat := func(l errs.List) []string {
		var out []string
		for _, e := range l.Errs {
			out = append(out, e.Code+":"+e.Msg)
		}

		return out
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rep := ResolveReportOf(tc.res)
			if diff := cmp.Diff(tc.wantDiag, flat(rep.Diags)); diff != "" {
				t.Errorf("Diags (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if diff := cmp.Diff(tc.wantWarn, flat(rep.Warnings)); diff != "" {
				t.Errorf("Warnings (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}

			spec := runCheck(t, check.CfgSpec, rep)
			if spec.Status != check.StatusFail {
				t.Errorf("cfg.spec status = %s (%q), want fail\nwhy: %s", spec.Status, spec.Detail, tc.why)
			}
			if want := "ci.yml:1:1: stopping spec finding"; spec.Detail != want {
				t.Errorf("cfg.spec Detail = %q, want %q: one finding in the summary\nwhy: %s", spec.Detail, want, tc.why)
			}
			if !strings.Contains(spec.Long, "ci.yml:2:1: later spec warning") {
				t.Errorf("cfg.spec Long = %q, want the later warning listed as a note\nwhy: %s", spec.Long, tc.why)
			}
			if strings.Contains(spec.Long, "duplicate key") || strings.Contains(spec.Long, "run-level note") {
				t.Errorf("cfg.spec Long = %q, want only its own findings", spec.Long)
			}

			dupes := runCheck(t, check.CfgDupes, rep)
			if dupes.Status != check.StatusFail {
				t.Errorf("cfg.dupes status = %s (%q), want fail: it has no notes column\nwhy: %s", dupes.Status, dupes.Detail, tc.why)
			}
		})
	}
}
