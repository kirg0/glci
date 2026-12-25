package check_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
)

var configIDs = []check.ID{check.CfgFile, check.CfgBom, check.CfgCrlf, check.CfgYaml, check.CfgDupes}

func configCheck(t *testing.T, id check.ID) check.Check {
	t.Helper()

	for _, c := range check.ConfigChecks() {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check.ConfigChecks has no %s", id)

	return check.Check{}
}

func diag(code string, line int, msg, hint string) errs.Error {
	return errs.New(code, errs.At("ci.yml", line, 1), msg).WithHint(hint)
}

func TestConfigChecksAreTheirCatalogRows(t *testing.T) {
	t.Parallel()

	want := map[check.ID][]check.ID{
		check.CfgFile:  nil,
		check.CfgBom:   {check.CfgFile},
		check.CfgCrlf:  {check.CfgFile},
		check.CfgYaml:  {check.CfgFile},
		check.CfgDupes: {check.CfgYaml},

		check.CfgExtends:            nil,
		check.CfgReference:          nil,
		check.CfgAccepted:           nil,
		check.CfgDeprecated:         nil,
		check.CfgSchema:             nil,
		check.CfgStages:             nil,
		check.CfgRules:              nil,
		check.CfgNeeds:              nil,
		check.CfgLimits:             nil,
		check.CfgScript:             nil,
		check.CfgJobname:            nil,
		check.CfgDependencies:       nil,
		check.CfgDelayed:            nil,
		check.CfgDuration:           nil,
		check.CfgCachekey:           nil,
		check.CfgVarname:            nil,
		check.CfgVersion:            nil,
		check.CfgJobs:               nil,
		check.CfgSpec:               nil,
		check.CfgInputrefs:          nil,
		check.CfgInterp:             nil,
		check.CfgDuplicatepipelines: nil,

		check.IncLocal:     nil,
		check.IncRemote:    nil,
		check.IncProject:   {check.SecStore},
		check.IncTemplate:  nil,
		check.IncComponent: {check.SecStore},
		check.IncForm:      nil,
		check.IncInputs:    nil,
		check.IncCache:     nil,
		check.IncStrategy:  nil,
		check.IncSkipped:   nil,
		check.IncPinned:    nil,
		check.IncLimits:    nil,
	}
	got := map[check.ID][]check.ID{}
	env := check.NewEnv(check.EnvOptions{Resolve: &check.ResolveReport{Reached: 8}})
	for _, c := range check.ConfigChecks() {
		got[c.ID] = c.DependsOn
		if c.Spec != row(t, c.ID) {
			t.Errorf("%s: Spec = %+v, want its catalog row %+v", c.ID, c.Spec, row(t, c.ID))
		}
		if !c.Implemented || c.Run == nil {
			t.Errorf("%s: Implemented %t, Run present %t; want both", c.ID, c.Implemented, c.Run != nil)
		}
		if c.Resources != nil {
			if keys := c.Resources(env); len(keys) != 0 {
				t.Errorf("%s declares resources %v, want none: it reads the resolver's report only", c.ID, keys)
			}
		}
	}
	if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("DependsOn of check.ConfigChecks (-want +got):\n%s", diff)
	}
}

func TestConfigCheckBridge(t *testing.T) {
	t.Parallel()

	type want struct {
		status check.Status
		reason check.SkipReason
		detail string
		long   string
	}
	pass := want{status: check.StatusPass}
	na := want{status: check.StatusSkip, reason: check.SkipReasonNotApplicable}

	bom := diag("cfg.bom", 1, "the file starts with a BOM", "Save it without one")
	dupe := func(line int) errs.Error {
		return diag("cfg.dupes", line, fmt.Sprintf("duplicate key at line %d", line), "Remove one")
	}
	foreign := []errs.Error{
		diag("cfg.jobs", 1, "no visible job", ""),
		diag("cfg.schema", 2, "unknown key", ""),
		diag("inc.local", 3, "missing include", ""),
		diag("cfg.dupesx", 4, "a code with the ID as its prefix", ""),
		diag("CFG.BOM", 5, "a code that differs in case", ""),
	}

	tests := []struct {
		name   string
		report *check.ResolveReport
		want   map[check.ID]want
	}{
		{
			name:   "nothing resolved",
			report: nil,
			want: map[check.ID]want{
				check.CfgFile: na, check.CfgBom: na, check.CfgCrlf: na, check.CfgYaml: na, check.CfgDupes: na,
			},
		},
		{
			name: "the file was not read",
			report: &check.ResolveReport{Reached: 0, Diags: errs.List{Errs: []errs.Error{
				errs.New("cfg.file", errs.Position{File: ".gitlab-ci.yml"}, "open .gitlab-ci.yml: no such file"),
			}}},
			want: map[check.ID]want{
				check.CfgFile: {status: check.StatusFail, detail: ".gitlab-ci.yml: open .gitlab-ci.yml: no such file",
					long: ".gitlab-ci.yml: open .gitlab-ci.yml: no such file"},
				check.CfgBom: na, check.CfgCrlf: na, check.CfgYaml: na, check.CfgDupes: na,
			},
		},
		{
			name:   "a finding of its own before its phase fails, the rest stay not applicable",
			report: &check.ResolveReport{Reached: 0, Diags: errs.List{Errs: []errs.Error{bom}}},
			want: map[check.ID]want{
				check.CfgBom: {status: check.StatusFail, detail: "ci.yml:1:1: the file starts with a BOM",
					long: "ci.yml:1:1: the file starts with a BOM\n  Save it without one"},
				check.CfgCrlf: na, check.CfgYaml: na, check.CfgDupes: na,
				check.CfgFile: pass,
			},
		},
		{
			name:   "phase 1 found nothing",
			report: &check.ResolveReport{Reached: 1},
			want: map[check.ID]want{
				check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass,
			},
		},
		{
			name:   "a later phase is as good as phase 1",
			report: &check.ResolveReport{Reached: 12},
			want: map[check.ID]want{
				check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass,
			},
		},
		{
			name:   "only other codes",
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: foreign}},
			want: map[check.ID]want{
				check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass,
			},
		},
		{
			name: "one finding",
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{
				Errs: append([]errs.Error{bom}, foreign...),
			}},
			want: map[check.ID]want{
				check.CfgBom: {
					status: check.StatusFail,
					detail: "ci.yml:1:1: the file starts with a BOM",
					long:   "ci.yml:1:1: the file starts with a BOM\n  Save it without one",
				},
				check.CfgFile: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass,
			},
		},
		{
			name: "several findings, other codes between them",
			report: &check.ResolveReport{Reached: 1, Diags: errs.List{Errs: []errs.Error{
				dupe(3), foreign[0], dupe(7), foreign[1], dupe(9),
			}}},
			want: map[check.ID]want{
				check.CfgDupes: {
					status: check.StatusFail,
					detail: "ci.yml:3:1: duplicate key at line 3 and 2 more",
					long: "ci.yml:3:1: duplicate key at line 3\n  Remove one\n" +
						"ci.yml:7:1: duplicate key at line 7\n  Remove one\n" +
						"ci.yml:9:1: duplicate key at line 9\n  Remove one",
				},
				check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass,
			},
		},
		{
			name: "a finding without a position or a hint",
			report: &check.ResolveReport{Reached: 1, Diags: errs.List{Errs: []errs.Error{
				errs.New("cfg.file", errs.Position{}, "cannot use the project root: not a directory"),
			}}},
			want: map[check.ID]want{
				check.CfgFile: {
					status: check.StatusFail,
					detail: "cannot use the project root: not a directory",
					long:   "cannot use the project root: not a directory",
				},
				check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{Resolve: tc.report})
			for _, id := range configIDs {
				r := configCheck(t, id).Run(t.Context(), env)
				w := tc.want[id]
				if r.Status != w.status || r.Reason != w.reason {
					t.Errorf("%s = %s/%s (%q), want %s/%s", id, r.Status, r.Reason, r.Detail, w.status, w.reason)

					continue
				}
				switch {
				case w.status == check.StatusFail:
					if r.Detail != w.detail {
						t.Errorf("%s: Detail = %q, want %q", id, r.Detail, w.detail)
					}
					if r.Long != w.long {
						t.Errorf("%s: Long =\n%s\nwant\n%s", id, r.Long, w.long)
					}
				case r.Detail == "":
					t.Errorf("%s = %s/%s with an empty Detail; every result says why", id, r.Status, r.Reason)
				}
			}
		})
	}
}

func TestConfigCheckBridgeAfterPhaseOne(t *testing.T) {
	t.Parallel()

	ids := []struct {
		id    check.ID
		phase int
	}{
		{check.CfgExtends, 4},
		{check.CfgReference, 5},
		{check.CfgAccepted, 8},
		{check.CfgDeprecated, 8},
		{check.CfgNeeds, 8},
		{check.CfgLimits, 8},
		{check.CfgScript, 8},
		{check.CfgJobname, 8},
		{check.CfgDependencies, 8},
		{check.CfgDelayed, 8},
		{check.CfgDuration, 8},
		{check.CfgCachekey, 8},
		{check.CfgVarname, 8},
		{check.CfgJobs, 8},
		{check.CfgInterp, 3},
		{check.IncLocal, 3},
		{check.IncForm, 3},
		{check.IncInputs, 3},
		{check.IncLimits, 3},
	}

	for _, tc := range ids {
		t.Run(tc.id.String(), func(t *testing.T) {
			t.Parallel()

			code := tc.id.String()
			own := func(line int) errs.Error {
				return diag(code, line, fmt.Sprintf("found at line %d", line), "Fix it")
			}
			foreign := []errs.Error{
				diag("cfg.yaml", 1, "a code of phase 1", ""),
				diag("cfg.schema", 2, "a code of phase 8", ""),
				diag(code+"x", 3, "a code with the ID as its prefix", ""),
				diag(strings.ToUpper(code), 4, "a code that differs in case", ""),
			}
			for _, other := range ids {
				if other.id != tc.id {
					foreign = append(foreign, diag(other.id.String(), 5, "a sibling's finding", ""))
				}
			}

			cases := []struct {
				name   string
				report *check.ResolveReport
				status check.Status
				reason check.SkipReason
				detail string
				long   string
			}{
				{
					name:   "nothing resolved",
					report: nil,
					status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
				},
				{
					name:   "stopped the phase before, nothing of its own",
					report: &check.ResolveReport{Reached: tc.phase - 1, Diags: errs.List{Errs: foreign}},
					status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
				},
				{
					name: "stopped the phase before with a finding of its own fails",
					report: &check.ResolveReport{Reached: tc.phase - 1, Diags: errs.List{Errs: []errs.Error{
						foreign[0], own(1),
					}}},
					status: check.StatusFail,
					detail: "ci.yml:1:1: found at line 1",
					long:   "ci.yml:1:1: found at line 1\n  Fix it",
				},
				{
					name:   "reached the phase, found nothing",
					report: &check.ResolveReport{Reached: tc.phase},
					status: check.StatusPass,
				},
				{
					name:   "reached the phase, only other codes",
					report: &check.ResolveReport{Reached: tc.phase, Diags: errs.List{Errs: foreign}},
					status: check.StatusPass,
				},
				{
					name:   "a later phase, only other codes",
					report: &check.ResolveReport{Reached: 12, Diags: errs.List{Errs: foreign}},
					status: check.StatusPass,
				},
				{
					name: "one finding among other codes",
					report: &check.ResolveReport{Reached: tc.phase, Diags: errs.List{
						Errs: append(slices.Clone(foreign), own(6)),
					}},
					status: check.StatusFail,
					detail: "ci.yml:6:1: found at line 6",
					long:   "ci.yml:6:1: found at line 6\n  Fix it",
				},
				{
					name: "several findings, other codes between them",
					report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{
						own(3), foreign[0], own(7), foreign[1], own(9),
					}}},
					status: check.StatusFail,
					detail: "ci.yml:3:1: found at line 3 and 2 more",
					long: "ci.yml:3:1: found at line 3\n  Fix it\n" +
						"ci.yml:7:1: found at line 7\n  Fix it\n" +
						"ci.yml:9:1: found at line 9\n  Fix it",
				},
			}

			c := configCheck(t, tc.id)
			for _, cs := range cases {
				env := check.NewEnv(check.EnvOptions{Resolve: cs.report})
				r := c.Run(t.Context(), env)
				if r.Status != cs.status || r.Reason != cs.reason {
					t.Errorf("%s: %s/%s (%q), want %s/%s", cs.name, r.Status, r.Reason, r.Detail, cs.status, cs.reason)

					continue
				}
				switch {
				case cs.status == check.StatusFail:
					if r.Detail != cs.detail {
						t.Errorf("%s: Detail = %q, want %q", cs.name, r.Detail, cs.detail)
					}
					if r.Long != cs.long {
						t.Errorf("%s: Long =\n%s\nwant\n%s", cs.name, r.Long, cs.long)
					}
				case r.Detail == "":
					t.Errorf("%s: %s/%s with an empty Detail; every result says why", cs.name, r.Status, r.Reason)
				}
			}
		})
	}
}

func TestConfigChecksGateOnTheCatalogSeverity(t *testing.T) {
	t.Parallel()

	const (
		pass   = "pass"
		fail   = "fail"
		warn   = "warn"
		gated  = "skip/depends_failed"
		notApp = "skip/not_applicable"
	)
	tests := []struct {
		name    string
		reached int
		invalid int
		codes   []string
		want    map[check.ID]string
	}{
		{
			name: "clean", reached: 8,
			want: map[check.ID]string{check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass},
		},
		{
			name: "a blocking cfg.file gates the rest, cfg.dupes through cfg.yaml", reached: 1, codes: []string{"cfg.file"},
			want: map[check.ID]string{check.CfgFile: fail, check.CfgBom: gated, check.CfgCrlf: gated, check.CfgYaml: gated, check.CfgDupes: gated},
		},
		{
			name: "a missing file gates rather than finds nothing", reached: 0, codes: []string{"cfg.file"},
			want: map[check.ID]string{check.CfgFile: fail, check.CfgBom: gated, check.CfgCrlf: gated, check.CfgYaml: gated, check.CfgDupes: gated},
		},
		{
			name: "a Warn cfg.bom gates nothing", reached: 8, codes: []string{"cfg.bom"},
			want: map[check.ID]string{check.CfgFile: pass, check.CfgBom: fail, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass},
		},
		{
			name: "an Info cfg.crlf gates nothing", reached: 8, codes: []string{"cfg.crlf"},
			want: map[check.ID]string{check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: fail, check.CfgYaml: pass, check.CfgDupes: pass},
		},
		{
			name: "a blocking cfg.yaml gates cfg.dupes and not its siblings", reached: 1, codes: []string{"cfg.bom", "cfg.crlf", "cfg.yaml", "cfg.dupes"},
			want: map[check.ID]string{check.CfgFile: pass, check.CfgBom: fail, check.CfgCrlf: fail, check.CfgYaml: fail, check.CfgDupes: gated},
		},
		{
			name: "cfg.dupes is the end of the chain", reached: 8, codes: []string{"cfg.dupes"},
			want: map[check.ID]string{check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: fail},
		},
		{
			name: "nothing resolved", reached: -1,
			want: map[check.ID]string{check.CfgFile: notApp, check.CfgBom: notApp, check.CfgCrlf: notApp, check.CfgYaml: notApp, check.CfgDupes: notApp},
		},
		{
			name: "the later phases are not_applicable after a blocking cfg.yaml, not gated", reached: 1, codes: []string{"cfg.yaml"},
			want: map[check.ID]string{
				check.CfgYaml: fail, check.CfgDupes: gated,
				check.CfgExtends: notApp, check.CfgReference: notApp, check.CfgAccepted: notApp, check.CfgDeprecated: notApp,
			},
		},
		{
			name: "a blocking cfg.extends in a run that got to phase 4 only", reached: 4, codes: []string{"cfg.extends"},
			want: map[check.ID]string{
				check.CfgYaml: pass, check.CfgDupes: pass,
				check.CfgExtends: fail, check.CfgReference: notApp, check.CfgAccepted: notApp, check.CfgDeprecated: notApp,
			},
		},
		{
			name: "a blocking cfg.reference in a run that got to phase 5 only", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{
				check.CfgExtends: pass, check.CfgReference: fail, check.CfgAccepted: notApp, check.CfgDeprecated: notApp,
			},
		},
		{
			name: "the Info checks of phase 8 fail at Info and gate nothing", reached: 8, codes: []string{"cfg.accepted", "cfg.deprecated"},
			want: map[check.ID]string{
				check.CfgFile: pass, check.CfgYaml: pass, check.CfgDupes: pass,
				check.CfgExtends: pass, check.CfgReference: pass, check.CfgAccepted: fail, check.CfgDeprecated: fail,
			},
		},
		{
			name: "a clean run to phase 8", reached: 8,
			want: map[check.ID]string{
				check.CfgExtends: pass, check.CfgReference: pass, check.CfgAccepted: pass, check.CfgDeprecated: pass,
				check.CfgSchema: pass, check.CfgStages: pass,
			},
		},
		{
			name: "the Block checks of phase 8 fail on what makes the configuration invalid", reached: 8, invalid: 2,
			codes: []string{"cfg.schema", "cfg.stages"},
			want:  map[check.ID]string{check.CfgSchema: fail, check.CfgStages: fail, check.CfgAccepted: pass},
		},
		{
			name: "the notes of the Block checks of phase 8: cfg.schema warns, cfg.stages passes", reached: 8, invalid: 0,
			codes: []string{"cfg.schema", "cfg.stages"},
			want:  map[check.ID]string{check.CfgSchema: warn, check.CfgStages: pass, check.CfgAccepted: pass},
		},
		{
			name: "cfg.schema and cfg.stages are not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgSchema: notApp, check.CfgStages: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.rules", reached: 8,
			want: map[check.ID]string{check.CfgRules: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.rules fails at Block on its own finding and gates nothing", reached: 8, invalid: 1,
			codes: []string{"cfg.rules"},
			want:  map[check.ID]string{check.CfgRules: fail, check.CfgSchema: pass, check.CfgStages: pass},
		},
		{
			name: "cfg.rules is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgRules: notApp},
		},
		{
			name: "cfg.rules found by phase 3 fails in a run that stopped there", reached: 3, invalid: 1,
			codes: []string{"cfg.rules"},
			want:  map[check.ID]string{check.CfgRules: fail, check.CfgSchema: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.needs", reached: 8,
			want: map[check.ID]string{check.CfgNeeds: pass, check.CfgStages: pass},
		},
		{
			name: "cfg.needs fails at Block on its own finding and gates nothing", reached: 8, invalid: 2,
			codes: []string{"cfg.needs", "cfg.needs"},
			want:  map[check.ID]string{check.CfgNeeds: fail, check.CfgSchema: pass, check.CfgStages: pass, check.CfgRules: pass},
		},
		{
			name: "cfg.needs is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgNeeds: notApp},
		},
		{
			name: "cfg.needs found by phase 12 fails", reached: 12, invalid: 1,
			codes: []string{"cfg.needs"},
			want:  map[check.ID]string{check.CfgNeeds: fail, check.CfgStages: pass},
		},
		{
			name: "a clean run to phase 8 passes cfg.limits", reached: 8,
			want: map[check.ID]string{check.CfgLimits: pass, check.CfgRules: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.limits fails at Warn on a warning and gates nothing", reached: 8, invalid: 0,
			codes: []string{"cfg.limits"},
			want: map[check.ID]string{
				check.CfgLimits: fail, check.CfgRules: pass, check.CfgSchema: pass, check.CfgStages: pass, check.CfgNeeds: pass,
			},
		},
		{
			name: "cfg.limits beside a blocking cfg.rules fails on its own warning", reached: 8, invalid: 1,
			codes: []string{"cfg.rules", "cfg.limits"},
			want:  map[check.ID]string{check.CfgLimits: fail, check.CfgRules: fail, check.CfgSchema: pass},
		},
		{
			name: "cfg.limits is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgLimits: notApp},
		},
		{
			name: "cfg.limits found by phase 3 fails in a run stopped before phase 8", reached: 4, invalid: 1,
			codes: []string{"cfg.extends", "cfg.limits"},
			want:  map[check.ID]string{check.CfgExtends: fail, check.CfgLimits: fail, check.CfgSchema: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.script", reached: 8,
			want: map[check.ID]string{check.CfgScript: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.script fails at Block beside the cfg.schema of the same job and gates nothing", reached: 8, invalid: 2,
			codes: []string{"cfg.script", "cfg.schema"},
			want: map[check.ID]string{
				check.CfgScript: fail, check.CfgSchema: fail, check.CfgStages: pass, check.CfgRules: pass, check.CfgNeeds: pass,
			},
		},
		{
			name: "cfg.script is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgScript: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.jobname", reached: 8,
			want: map[check.ID]string{check.CfgJobname: pass, check.CfgScript: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.jobname fails at Block and gates nothing", reached: 8, invalid: 1,
			codes: []string{"cfg.jobname"},
			want: map[check.ID]string{
				check.CfgJobname: fail, check.CfgScript: pass, check.CfgSchema: pass, check.CfgStages: pass, check.CfgNeeds: pass,
			},
		},
		{
			name: "cfg.jobname is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgJobname: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.dependencies", reached: 8,
			want: map[check.ID]string{check.CfgDependencies: pass, check.CfgNeeds: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.dependencies fails at Block, apart from cfg.needs, and gates nothing", reached: 8, invalid: 1,
			codes: []string{"cfg.dependencies"},
			want: map[check.ID]string{
				check.CfgDependencies: fail, check.CfgNeeds: pass, check.CfgScript: pass, check.CfgSchema: pass, check.CfgStages: pass,
			},
		},
		{
			name: "cfg.dependencies is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgDependencies: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.delayed", reached: 8,
			want: map[check.ID]string{check.CfgDelayed: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.delayed fails at Block, apart from cfg.schema, and gates nothing", reached: 8, invalid: 1,
			codes: []string{"cfg.delayed"},
			want: map[check.ID]string{
				check.CfgDelayed: fail, check.CfgSchema: pass, check.CfgScript: pass, check.CfgRules: pass, check.CfgStages: pass,
			},
		},
		{
			name: "cfg.delayed is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgDelayed: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.duration", reached: 8,
			want: map[check.ID]string{check.CfgDuration: pass, check.CfgDelayed: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.duration fails at Block, apart from cfg.delayed and cfg.schema, and gates nothing", reached: 8, invalid: 1,
			codes: []string{"cfg.duration"},
			want: map[check.ID]string{
				check.CfgDuration: fail, check.CfgDelayed: pass, check.CfgSchema: pass, check.CfgScript: pass, check.CfgStages: pass,
			},
		},
		{
			name: "cfg.duration is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgDuration: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.cachekey", reached: 8,
			want: map[check.ID]string{check.CfgCachekey: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.cachekey fails at Block, apart from cfg.schema, and gates nothing", reached: 8, invalid: 1,
			codes: []string{"cfg.cachekey"},
			want: map[check.ID]string{
				check.CfgCachekey: fail, check.CfgSchema: pass, check.CfgScript: pass, check.CfgDelayed: pass, check.CfgStages: pass,
			},
		},
		{
			name: "cfg.cachekey is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgCachekey: notApp},
		},
		{
			name: "a clean run to phase 8 passes cfg.varname", reached: 8,
			want: map[check.ID]string{check.CfgVarname: pass, check.CfgSchema: pass},
		},
		{
			name: "cfg.varname fails at Block, apart from cfg.schema, and gates nothing", reached: 8, invalid: 1,
			codes: []string{"cfg.varname"},
			want: map[check.ID]string{
				check.CfgVarname: fail, check.CfgSchema: pass, check.CfgScript: pass, check.CfgCachekey: pass, check.CfgStages: pass,
			},
		},
		{
			name: "cfg.varname is not_applicable before phase 8", reached: 5, codes: []string{"cfg.reference"},
			want: map[check.ID]string{check.CfgReference: fail, check.CfgVarname: notApp},
		},
		{
			name: "a clean run to phase 3 passes cfg.spec and cfg.interp", reached: 3,
			want: map[check.ID]string{check.CfgSpec: pass, check.CfgInterp: pass, check.CfgExtends: notApp},
		},
		{
			name: "cfg.spec fails at Block on a blocking finding and gates nothing", reached: 3, invalid: 1,
			codes: []string{"cfg.spec"},
			want:  map[check.ID]string{check.CfgSpec: fail, check.CfgInterp: pass, check.CfgYaml: pass, check.CfgDupes: pass},
		},
		{
			name: "cfg.spec warnings alone are Warn and gate nothing", reached: 8, invalid: 0,
			codes: []string{"cfg.spec", "cfg.spec"},
			want:  map[check.ID]string{check.CfgSpec: warn, check.CfgInterp: pass, check.CfgSchema: pass, check.CfgExtends: pass},
		},
		{
			name: "cfg.spec with a blocking finding and a warning fails", reached: 3, invalid: 1,
			codes: []string{"cfg.spec", "cfg.spec"},
			want:  map[check.ID]string{check.CfgSpec: fail, check.CfgInterp: pass},
		},
		{
			name: "cfg.spec warned by phase 1 in a run stopped there is Warn", reached: 1, invalid: 1,
			codes: []string{"cfg.yaml", "cfg.spec"},
			want:  map[check.ID]string{check.CfgYaml: fail, check.CfgDupes: gated, check.CfgSpec: warn, check.CfgInterp: notApp},
		},
		{
			name: "cfg.interp fails at Block on its own finding and gates nothing", reached: 3, invalid: 1,
			codes: []string{"cfg.interp"},
			want:  map[check.ID]string{check.CfgInterp: fail, check.CfgSpec: pass, check.CfgYaml: pass},
		},
		{
			name: "a clean run to phase 3 passes cfg.inputrefs", reached: 3,
			want: map[check.ID]string{check.CfgInputrefs: pass, check.CfgSpec: pass, check.CfgInterp: pass},
		},
		{
			name: "cfg.inputrefs fails at Warn on its findings and gates nothing", reached: 3, invalid: 0,
			codes: []string{"cfg.inputrefs", "cfg.inputrefs"},
			want:  map[check.ID]string{check.CfgInputrefs: fail, check.CfgSpec: pass, check.CfgInterp: pass, check.CfgYaml: pass},
		},
		{
			name: "cfg.inputrefs is not_applicable before phase 3", reached: 1, invalid: 1,
			codes: []string{"cfg.yaml"},
			want:  map[check.ID]string{check.CfgYaml: fail, check.CfgInputrefs: notApp},
		},
		{
			name: "cfg.spec and cfg.interp are not_applicable before phase 3", reached: 1, invalid: 1,
			codes: []string{"cfg.yaml"},
			want:  map[check.ID]string{check.CfgYaml: fail, check.CfgSpec: notApp, check.CfgInterp: notApp},
		},
		{
			name: "cfg.spec and cfg.interp with no report", reached: -1,
			want: map[check.ID]string{check.CfgSpec: notApp, check.CfgInterp: notApp},
		},
	}

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupConfiguration}})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var rep *check.ResolveReport
			if tc.reached >= 0 {
				rep = &check.ResolveReport{Reached: tc.reached}
				for i, code := range tc.codes {
					if i < tc.invalid {
						rep.Diags.Add(diag(code, i+1, "found by the resolver", ""))
					} else {
						rep.Warnings.Add(diag(code, i+1, "found by the resolver", ""))
					}
				}
			}
			env := check.NewEnv(check.EnvOptions{Resolve: rep})
			if keys := check.PlanResources(plan, env); len(keys) != 0 {
				t.Errorf("PlanResources of group B = %v, want none: the checks reached nothing outside", keys)
			}
			outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{Parallelism: 8})
			if err != nil {
				t.Fatalf("Run = %v", err)
			}

			got := map[check.ID]string{}
			for _, o := range outcomes {
				if _, ours := tc.want[o.Spec.ID]; !ours {
					continue
				}
				if o.Severity != row(t, o.Spec.ID).Severity {
					t.Errorf("%s: severity %s, want the catalog's %s", o.Spec.ID, o.Severity, row(t, o.Spec.ID).Severity)
				}
				s := o.Result.Status.String()
				if o.Result.Status == check.StatusSkip {
					s += "/" + o.Result.Reason.String()
				}
				got[o.Spec.ID] = s
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("outcomes (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeChecksRunInGroupCAtBlock(t *testing.T) {
	t.Parallel()

	const (
		pass   = "pass"
		fail   = "fail"
		notApp = "skip/not_applicable"
	)
	ours := []check.ID{check.IncLocal, check.IncRemote, check.IncForm, check.IncInputs, check.IncLimits}
	tests := []struct {
		name    string
		reached int
		codes   []string
		want    map[check.ID]string
	}{
		{
			name: "a clean run to phase 3", reached: 3,
			want: map[check.ID]string{check.IncLocal: pass, check.IncForm: pass, check.IncInputs: pass, check.IncLimits: pass, check.IncRemote: pass},
		},
		{
			name: "a run stopped in phase 1", reached: 1, codes: []string{"cfg.yaml"},
			want: map[check.ID]string{check.IncLocal: notApp, check.IncForm: notApp, check.IncInputs: notApp, check.IncLimits: notApp, check.IncRemote: notApp},
		},
		{
			name: "nothing resolved", reached: -1,
			want: map[check.ID]string{check.IncLocal: notApp, check.IncForm: notApp, check.IncInputs: notApp, check.IncLimits: notApp, check.IncRemote: notApp},
		},
		{
			name: "inc.local alone fails and gates no sibling", reached: 3, codes: []string{"inc.local"},
			want: map[check.ID]string{check.IncLocal: fail, check.IncForm: pass, check.IncInputs: pass, check.IncLimits: pass, check.IncRemote: pass},
		},
		{
			name: "inc.form alone fails and gates no sibling", reached: 3, codes: []string{"inc.form"},
			want: map[check.ID]string{check.IncLocal: pass, check.IncForm: fail, check.IncInputs: pass, check.IncLimits: pass, check.IncRemote: pass},
		},
		{
			name: "inc.inputs alone fails and gates no sibling", reached: 3, codes: []string{"inc.inputs"},
			want: map[check.ID]string{check.IncLocal: pass, check.IncForm: pass, check.IncInputs: fail, check.IncLimits: pass, check.IncRemote: pass},
		},
		{
			name: "inc.limits alone fails and gates no sibling", reached: 3, codes: []string{"inc.limits"},
			want: map[check.ID]string{check.IncLocal: pass, check.IncForm: pass, check.IncInputs: pass, check.IncLimits: fail, check.IncRemote: pass},
		},
		{
			name: "inc.remote alone fails and gates no sibling", reached: 3, codes: []string{"inc.remote"},
			want: map[check.ID]string{check.IncLocal: pass, check.IncForm: pass, check.IncInputs: pass, check.IncLimits: pass, check.IncRemote: fail},
		},
		{
			name: "all five in one run", reached: 3, codes: []string{"inc.remote", "inc.limits", "inc.inputs", "inc.form", "inc.local"},
			want: map[check.ID]string{check.IncLocal: fail, check.IncForm: fail, check.IncInputs: fail, check.IncLimits: fail, check.IncRemote: fail},
		},
		{
			name: "a finding of its own in a run stopped in phase 1 fails", reached: 1, codes: []string{"cfg.yaml", "inc.local"},
			want: map[check.ID]string{check.IncLocal: fail, check.IncForm: notApp, check.IncInputs: notApp, check.IncLimits: notApp, check.IncRemote: notApp},
		},
	}

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupConnections}})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var rep *check.ResolveReport
			if tc.reached >= 0 {
				rep = &check.ResolveReport{Reached: tc.reached}
				for i, code := range tc.codes {
					rep.Diags.Add(diag(code, i+1, "found by the resolver", ""))
				}
			}
			outcomes, err := check.Run(t.Context(), plan, check.NewEnv(check.EnvOptions{Resolve: rep}), check.RunOptions{Parallelism: 8})
			if err != nil {
				t.Fatalf("Run = %v", err)
			}

			got := map[check.ID]string{}
			for _, o := range outcomes {
				if !slices.Contains(ours, o.Spec.ID) {
					continue
				}
				if o.Severity != check.SeverityBlock {
					t.Errorf("%s: severity %s, want block (SPEC §5.5)", o.Spec.ID, o.Severity)
				}
				if o.Spec.Group != check.GroupConnections {
					t.Errorf("%s: group %s, want C (SPEC §5.5)", o.Spec.ID, o.Spec.Group)
				}
				s := o.Result.Status.String()
				if o.Result.Status == check.StatusSkip {
					s += "/" + o.Result.Reason.String()
				}
				got[o.Spec.ID] = s
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("outcomes (-want +got):\n%s", diff)
			}
		})
	}
}

func TestConfigCheckNotes(t *testing.T) {
	t.Parallel()

	own := func(id check.ID, line int, what string) errs.Error {
		return diag(id.String(), line, fmt.Sprintf("%s at line %d", what, line), "Fix it")
	}
	blocking := diag("cfg.jobs", 1, "a blocking code of another check", "")
	warning := diag("cfg.accepted", 2, "a warning of another check", "")

	tests := []struct {
		name   string
		id     check.ID
		report *check.ResolveReport
		status check.Status
		reason check.SkipReason
		detail string
		long   string
	}{
		{
			name: "cfg.stages with notes only passes and shows them", id: check.CfgStages,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgStages, 3, "unused"), warning, own(check.CfgStages, 5, "repeated")}}},
			status: check.StatusPass,
			detail: "ci.yml:3:1: unused at line 3 and 1 more",
			long:   "ci.yml:3:1: unused at line 3\n  Fix it\nci.yml:5:1: repeated at line 5\n  Fix it",
		},
		{
			name: "cfg.stages with one note says no 'and N more'", id: check.CfgStages,
			report: &check.ResolveReport{Reached: 8, Warnings: errs.List{Errs: []errs.Error{own(check.CfgStages, 3, "unused")}}},
			status: check.StatusPass,
			detail: "ci.yml:3:1: unused at line 3",
			long:   "ci.yml:3:1: unused at line 3\n  Fix it",
		},
		{
			name: "cfg.stages with a blocking finding and notes fails on the blocking one", id: check.CfgStages,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{own(check.CfgStages, 7, "undeclared"), blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgStages, 3, "unused"), own(check.CfgStages, 4, "repeated")}}},
			status: check.StatusFail,
			detail: "ci.yml:7:1: undeclared at line 7",
			long: "ci.yml:7:1: undeclared at line 7\n  Fix it\n" +
				"ci.yml:3:1: unused at line 3\n  Fix it\n" +
				"ci.yml:4:1: repeated at line 4\n  Fix it",
		},
		{
			name: "cfg.stages counts blocking findings only in the Detail", id: check.CfgStages,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{own(check.CfgStages, 7, "undeclared"), own(check.CfgStages, 9, "undeclared")}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgStages, 3, "unused")}}},
			status: check.StatusFail,
			detail: "ci.yml:7:1: undeclared at line 7 and 1 more",
			long: "ci.yml:7:1: undeclared at line 7\n  Fix it\n" +
				"ci.yml:9:1: undeclared at line 9\n  Fix it\n" +
				"ci.yml:3:1: unused at line 3\n  Fix it",
		},
		{
			name: "cfg.stages reached, nothing of its own", id: check.CfgStages,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{warning}}},
			status: check.StatusPass,
		},
		{
			name: "cfg.stages before phase 8 with a blocking finding of its own fails", id: check.CfgStages,
			report: &check.ResolveReport{Reached: 5, Diags: errs.List{Errs: []errs.Error{own(check.CfgStages, 7, "cannot be wrapped")}}},
			status: check.StatusFail,
			detail: "ci.yml:7:1: cannot be wrapped at line 7",
			long:   "ci.yml:7:1: cannot be wrapped at line 7\n  Fix it",
		},
		{
			name: "cfg.stages before phase 8 with notes only gives the notes status", id: check.CfgStages,
			report: &check.ResolveReport{Reached: 7, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgStages, 3, "unused")}}},
			status: check.StatusPass,
			detail: "ci.yml:3:1: unused at line 3",
			long:   "ci.yml:3:1: unused at line 3\n  Fix it",
		},
		{
			name: "cfg.stages before phase 8 with nothing of its own is not applicable", id: check.CfgStages,
			report: &check.ResolveReport{Reached: 7, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{warning}}},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
		},
		{
			name: "cfg.schema lowered to warnings is Warn", id: check.CfgSchema,
			report: &check.ResolveReport{Reached: 8, Warnings: errs.List{Errs: []errs.Error{own(check.CfgSchema, 2, "unknown key"), warning, own(check.CfgSchema, 6, "unknown key")}}},
			status: check.StatusWarn,
			detail: "ci.yml:2:1: unknown key at line 2 and 1 more",
			long:   "ci.yml:2:1: unknown key at line 2\n  Fix it\nci.yml:6:1: unknown key at line 6\n  Fix it",
		},
		{
			name: "cfg.schema blocking fails", id: check.CfgSchema,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking, own(check.CfgSchema, 4, "wrong type")}}},
			status: check.StatusFail,
			detail: "ci.yml:4:1: wrong type at line 4",
			long:   "ci.yml:4:1: wrong type at line 4\n  Fix it",
		},
		{
			name: "cfg.schema blocking and lowered fails, notes after", id: check.CfgSchema,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{own(check.CfgSchema, 4, "wrong type")}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgSchema, 2, "unknown key")}}},
			status: check.StatusFail,
			detail: "ci.yml:4:1: wrong type at line 4",
			long:   "ci.yml:4:1: wrong type at line 4\n  Fix it\nci.yml:2:1: unknown key at line 2\n  Fix it",
		},
		{
			name: "cfg.schema with no report", id: check.CfgSchema,
			report: nil,
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
		},
		{
			name: "cfg.schema before phase 8 with a blocking finding of its own fails", id: check.CfgSchema,
			report: &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: []errs.Error{own(check.CfgSchema, 4, "wrong type")}}},
			status: check.StatusFail,
			detail: "ci.yml:4:1: wrong type at line 4",
			long:   "ci.yml:4:1: wrong type at line 4\n  Fix it",
		},
		{
			name: "cfg.schema before phase 8 with lowered findings only warns", id: check.CfgSchema,
			report: &check.ResolveReport{Reached: 7, Warnings: errs.List{Errs: []errs.Error{own(check.CfgSchema, 2, "unknown key")}}},
			status: check.StatusWarn,
			detail: "ci.yml:2:1: unknown key at line 2",
			long:   "ci.yml:2:1: unknown key at line 2\n  Fix it",
		},
		{
			name: "cfg.schema before phase 8 with nothing of its own is not applicable", id: check.CfgSchema,
			report: &check.ResolveReport{Reached: 5, Diags: errs.List{Errs: []errs.Error{blocking}}},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
		},
		{
			name: "inc.remote lowered to a warning is Warn", id: check.IncRemote,
			report: &check.ResolveReport{Reached: 8, Warnings: errs.List{Errs: []errs.Error{own(check.IncRemote, 2, "redirects to another host"), warning}}},
			status: check.StatusWarn,
			detail: "ci.yml:2:1: redirects to another host at line 2",
			long:   "ci.yml:2:1: redirects to another host at line 2\n  Fix it",
		},
		{
			name: "inc.remote blocking fails", id: check.IncRemote,
			report: &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: []errs.Error{own(check.IncRemote, 2, "answered HTTP 404")}}},
			status: check.StatusFail,
			detail: "ci.yml:2:1: answered HTTP 404 at line 2",
			long:   "ci.yml:2:1: answered HTTP 404 at line 2\n  Fix it",
		},
		{
			name: "inc.remote blocking and a warning fails, notes after", id: check.IncRemote,
			report: &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: []errs.Error{own(check.IncRemote, 4, "answered HTTP 404")}}, Warnings: errs.List{Errs: []errs.Error{own(check.IncRemote, 2, "redirects to another host")}}},
			status: check.StatusFail,
			detail: "ci.yml:4:1: answered HTTP 404 at line 4",
			long:   "ci.yml:4:1: answered HTTP 404 at line 4\n  Fix it\nci.yml:2:1: redirects to another host at line 2\n  Fix it",
		},
		{
			name: "cfg.rules fails on its own finding and shows the hint in Long", id: check.CfgRules,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking, own(check.CfgRules, 4, "invalid expression")}}},
			status: check.StatusFail,
			detail: "ci.yml:4:1: invalid expression at line 4",
			long:   "ci.yml:4:1: invalid expression at line 4\n  Fix it",
		},
		{
			name: "cfg.rules counts every finding in the Detail", id: check.CfgRules,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{own(check.CfgRules, 4, "invalid expression"), own(check.CfgRules, 9, "invalid expression")}}},
			status: check.StatusFail,
			detail: "ci.yml:4:1: invalid expression at line 4 and 1 more",
			long:   "ci.yml:4:1: invalid expression at line 4\n  Fix it\nci.yml:9:1: invalid expression at line 9\n  Fix it",
		},
		{
			name: "cfg.rules reached, nothing of its own", id: check.CfgRules,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{warning}}},
			status: check.StatusPass,
		},
		{
			name: "cfg.rules before phase 8 with a finding of its own fails", id: check.CfgRules,
			report: &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: []errs.Error{own(check.CfgRules, 7, "invalid expression")}}},
			status: check.StatusFail,
			detail: "ci.yml:7:1: invalid expression at line 7",
			long:   "ci.yml:7:1: invalid expression at line 7\n  Fix it",
		},
		{
			name: "cfg.rules before phase 8 with nothing of its own is not applicable", id: check.CfgRules,
			report: &check.ResolveReport{Reached: 7, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{warning}}},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
		},
		{
			name: "cfg.rules with no report", id: check.CfgRules,
			report: nil,
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
		},
		{
			name: "cfg.accepted has no notes: a warning-level finding still fails it", id: check.CfgAccepted,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgAccepted, 3, "accepted")}}},
			status: check.StatusFail,
			detail: "ci.yml:3:1: accepted at line 3",
			long:   "ci.yml:3:1: accepted at line 3\n  Fix it",
		},
		{
			name: "cfg.accepted has no notes: a stopping finding fails it too", id: check.CfgAccepted,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking, own(check.CfgAccepted, 3, "accepted")}}},
			status: check.StatusFail,
			detail: "ci.yml:3:1: accepted at line 3",
			long:   "ci.yml:3:1: accepted at line 3\n  Fix it",
		},
		{
			name: "cfg.limits has no notes: its warnings fail it", id: check.CfgLimits,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgLimits, 5, "too many entries"), warning, own(check.CfgLimits, 9, "too many tokens")}}},
			status: check.StatusFail,
			detail: "ci.yml:5:1: too many entries at line 5 and 1 more",
			long:   "ci.yml:5:1: too many entries at line 5\n  Fix it\nci.yml:9:1: too many tokens at line 9\n  Fix it",
		},
		{
			name: "cfg.spec with warnings only is Warn and shows them", id: check.CfgSpec,
			report: &check.ResolveReport{Reached: 8, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgSpec, 1, "no spec header"), warning, own(check.CfgSpec, 5, "unanchored regex")}}},
			status: check.StatusWarn,
			detail: "ci.yml:1:1: no spec header at line 1 and 1 more",
			long:   "ci.yml:1:1: no spec header at line 1\n  Fix it\nci.yml:5:1: unanchored regex at line 5\n  Fix it",
		},
		{
			name: "cfg.spec with one warning says no 'and N more'", id: check.CfgSpec,
			report: &check.ResolveReport{Reached: 3, Warnings: errs.List{Errs: []errs.Error{own(check.CfgSpec, 9, "third document dropped")}}},
			status: check.StatusWarn,
			detail: "ci.yml:9:1: third document dropped at line 9",
			long:   "ci.yml:9:1: third document dropped at line 9\n  Fix it",
		},
		{
			name: "cfg.spec with a blocking finding and warnings fails on the blocking one", id: check.CfgSpec,
			report: &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: []errs.Error{own(check.CfgSpec, 4, "unknown type"), blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgSpec, 6, "unanchored regex")}}},
			status: check.StatusFail,
			detail: "ci.yml:4:1: unknown type at line 4",
			long: "ci.yml:4:1: unknown type at line 4\n  Fix it\n" +
				"ci.yml:6:1: unanchored regex at line 6\n  Fix it",
		},
		{
			name: "cfg.spec counts blocking findings only in the Detail", id: check.CfgSpec,
			report: &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: []errs.Error{own(check.CfgSpec, 4, "unknown type"), own(check.CfgSpec, 8, "default outside options")}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgSpec, 6, "unanchored regex")}}},
			status: check.StatusFail,
			detail: "ci.yml:4:1: unknown type at line 4 and 1 more",
			long: "ci.yml:4:1: unknown type at line 4\n  Fix it\n" +
				"ci.yml:8:1: default outside options at line 8\n  Fix it\n" +
				"ci.yml:6:1: unanchored regex at line 6\n  Fix it",
		},
		{
			name: "cfg.spec reached, nothing of its own", id: check.CfgSpec,
			report: &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{warning}}},
			status: check.StatusPass,
		},
		{
			name: "cfg.spec before phase 3 with warnings only gives the notes status", id: check.CfgSpec,
			report: &check.ResolveReport{Reached: 1, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgSpec, 5, "document dropped")}}},
			status: check.StatusWarn,
			detail: "ci.yml:5:1: document dropped at line 5",
			long:   "ci.yml:5:1: document dropped at line 5\n  Fix it",
		},
		{
			name: "cfg.spec before phase 3 with nothing of its own is not applicable", id: check.CfgSpec,
			report: &check.ResolveReport{Reached: 2, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{warning}}},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
		},
		{
			name: "cfg.spec with no report", id: check.CfgSpec,
			report: nil,
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
		},
		{
			name: "cfg.interp has no notes: a warning-level finding still fails it", id: check.CfgInterp,
			report: &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: []errs.Error{blocking}}, Warnings: errs.List{Errs: []errs.Error{own(check.CfgInterp, 7, "unknown interpolation")}}},
			status: check.StatusFail,
			detail: "ci.yml:7:1: unknown interpolation at line 7",
			long:   "ci.yml:7:1: unknown interpolation at line 7\n  Fix it",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := configCheck(t, tc.id).Run(t.Context(), check.NewEnv(check.EnvOptions{Resolve: tc.report}))
			if r.Status != tc.status || r.Reason != tc.reason {
				t.Fatalf("%s/%s (%q), want %s/%s", r.Status, r.Reason, r.Detail, tc.status, tc.reason)
			}
			if r.Detail == "" {
				t.Errorf("%s/%s with an empty Detail; every result says why", r.Status, r.Reason)
			}
			if tc.detail == "" {
				return
			}
			if r.Detail != tc.detail {
				t.Errorf("Detail = %q, want %q", r.Detail, tc.detail)
			}
			if r.Long != tc.long {
				t.Errorf("Long =\n%s\nwant\n%s", r.Long, tc.long)
			}
		})
	}
}
