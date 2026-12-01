package check_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/check"
)

func row(t *testing.T, id check.ID) check.Spec {
	t.Helper()

	s, ok := check.Find(id)
	if !ok {
		t.Fatalf("catalog has no row %q", id)
	}

	return s
}

func noop(context.Context, *check.Env) check.Result {
	return check.Result{Status: check.StatusPass}
}

func withImplemented(t *testing.T, b *check.Builder, except ...check.ID) *check.Builder {
	t.Helper()

	for _, c := range slices.Concat(check.EnvChecks(), check.ConfigChecks(), check.ComponentChecks(), check.ConnectionChecks(), check.SecretChecks(), check.VarChecks(), check.JobChecks(), check.SetChecks()) {
		if slices.Contains(except, c.ID) {
			continue
		}
		if err := b.Register(c); err != nil {
			t.Fatalf("Register(%s) = %v, want nil", c.ID, err)
		}
	}

	return b
}

func TestRegisterRefuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		first *check.Check
		check func(t *testing.T) check.Check
		want  string
	}{
		{
			name:  "id outside the catalog",
			check: func(*testing.T) check.Check { return check.Check{Spec: check.Spec{ID: "cfg.nosuch"}} },
			want:  `check "cfg.nosuch" is not in the catalog`,
		},
		{
			name:  "second registration of an identical row",
			first: &check.Check{Spec: check.Spec{ID: check.CfgYaml}},
			check: func(t *testing.T) check.Check { return check.Check{Spec: row(t, check.CfgYaml)} },
			want:  `check "cfg.yaml" is registered twice`,
		},
		{
			name: "title differs",
			check: func(t *testing.T) check.Check {
				s := row(t, check.CfgYaml)
				s.Title += " (edited)"

				return check.Check{Spec: s}
			},
			want: `check "cfg.yaml" differs from its catalog row`,
		},
		{
			name: "group differs",
			check: func(t *testing.T) check.Check {
				s := row(t, check.CfgYaml)
				s.Group = check.GroupRunnable

				return check.Check{Spec: s}
			},
			want: `check "cfg.yaml" differs from its catalog row`,
		},
		{
			name: "severity differs",
			check: func(t *testing.T) check.Check {
				s := row(t, check.CfgYaml)
				s.Severity = check.SeverityInfo
				if s.Severity == row(t, check.CfgYaml).Severity {
					s.Severity = check.SeverityWarn
				}

				return check.Check{Spec: s}
			},
			want: `check "cfg.yaml" differs from its catalog row`,
		},
		{
			name: "scope differs",
			check: func(t *testing.T) check.Check {
				s := row(t, check.CfgYaml)
				s.Scope = check.ScopeGlobal
				if s.Scope == row(t, check.CfgYaml).Scope {
					s.Scope = check.ScopeProfile
				}

				return check.Check{Spec: s}
			},
			want: `check "cfg.yaml" differs from its catalog row`,
		},
		{
			name: "implemented flag differs",
			check: func(t *testing.T) check.Check {
				s := row(t, check.CfgYaml)
				s.Implemented = !s.Implemented

				return check.Check{Spec: s, Run: noop}
			},
			want: `check "cfg.yaml" differs from its catalog row`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			b := check.NewRegistry()
			if tc.first != nil {
				first := *tc.first
				first.Spec = row(t, first.ID)
				if err := b.Register(first); err != nil {
					t.Fatalf("first Register(%s) = %v, want nil", first.ID, err)
				}
			}

			err := b.Register(tc.check(t))
			if err == nil {
				t.Fatalf("Register succeeded, want an error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Register error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestBuildRefusesOverTheCatalog(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		checks func(t *testing.T) []check.Check
		want   []string
	}{
		{
			name: "run on a row marked not implemented",
			checks: func(t *testing.T) []check.Check {
				return []check.Check{{Spec: row(t, check.CfgInherit), Run: noop}}
			},
			want: []string{`check "cfg.inherit" has a Run but is marked not implemented in the catalog`},
		},
		{
			name: "row marked implemented without a run",
			checks: func(t *testing.T) []check.Check {
				return []check.Check{{Spec: row(t, check.EnvCi)}}
			},
			want: []string{`check "env.ci" is marked implemented in the catalog but has no Run`},
		},
		{
			name: "dependency outside the catalog",
			checks: func(t *testing.T) []check.Check {
				return []check.Check{{Spec: row(t, check.CfgInherit), DependsOn: []check.ID{"cfg.nosuch"}}}
			},
			want: []string{`check "cfg.inherit" depends on "cfg.nosuch", which is not in the catalog`},
		},
		{
			name: "dependency on itself",
			checks: func(t *testing.T) []check.Check {
				return []check.Check{{Spec: row(t, check.CfgInherit), DependsOn: []check.ID{check.CfgInherit}}}
			},
			want: []string{`check "cfg.inherit" depends on itself`},
		},
		{
			name: "same dependency twice",
			checks: func(t *testing.T) []check.Check {
				return []check.Check{{Spec: row(t, check.CfgUnreachable), DependsOn: []check.ID{check.CfgYaml, check.CfgYaml}, Run: noop}}
			},
			want: []string{`check "cfg.unreachable" names "cfg.yaml" twice in DependsOn`},
		},
		{
			name: "dependency in a later group",
			checks: func(t *testing.T) []check.Check {
				return []check.Check{{Spec: row(t, check.EnvGit), DependsOn: []check.ID{check.CfgYaml}, Run: noop}}
			},
			want: []string{`check "env.git" of group A depends on "cfg.yaml" of the later group B`},
		},
		{
			name: "cycle inside a group",
			checks: func(t *testing.T) []check.Check {
				return []check.Check{
					{Spec: row(t, check.CfgInherit), DependsOn: []check.ID{check.CfgUnreachable}},
					{Spec: row(t, check.CfgUnreachable), DependsOn: []check.ID{check.CfgInherit}, Run: noop},
				}
			},
			want: []string{"depend on each other in a cycle", string(check.CfgInherit), string(check.CfgUnreachable)},
		},
		{
			name: "every problem at once",
			checks: func(t *testing.T) []check.Check {
				return []check.Check{
					{Spec: row(t, check.CfgInherit), DependsOn: []check.ID{check.CfgInherit}},
					{Spec: row(t, check.EnvGit), DependsOn: []check.ID{check.CfgFile}, Run: noop},
				}
			},
			want: []string{
				`check "env.git" of group A depends on "cfg.file" of the later group B`,
				`check "cfg.inherit" depends on itself`,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			own := tc.checks(t)
			ids := make([]check.ID, 0, len(own))
			for _, c := range own {
				ids = append(ids, c.ID)
			}
			b := withImplemented(t, check.NewRegistry(), ids...)
			for _, c := range own {
				if err := b.Register(c); err != nil {
					t.Fatalf("Register(%s) = %v, want nil", c.ID, err)
				}
			}

			reg, err := b.Build()
			if err == nil {
				t.Fatalf("Build succeeded, want an error containing %q", tc.want)
			}
			if reg != nil {
				t.Errorf("Build returned a registry next to the error %v", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("Build error =\n%v\nwant it to contain %q", err, w)
				}
			}
		})
	}
}

func TestBuildReportsInCatalogOrder(t *testing.T) {
	t.Parallel()

	b := check.NewRegistry()
	for _, c := range []check.Check{
		{Spec: row(t, check.CfgYaml), DependsOn: []check.ID{check.CfgYaml}},
		{Spec: row(t, check.EnvGit), DependsOn: []check.ID{"env.nosuch"}},
	} {
		if err := b.Register(c); err != nil {
			t.Fatalf("Register(%s) = %v", c.ID, err)
		}
	}

	_, err := b.Build()
	if err == nil {
		t.Fatal("Build succeeded, want two problems")
	}
	msg := err.Error()
	envAt := strings.Index(msg, `check "env.git"`)
	cfgAt := strings.Index(msg, `check "cfg.yaml"`)
	if envAt < 0 || cfgAt < 0 {
		t.Fatalf("Build error =\n%s\nwant both env.git and cfg.yaml in it", msg)
	}
	if envAt > cfgAt {
		t.Errorf("Build error =\n%s\nwant env.git (earlier in the catalog) before cfg.yaml", msg)
	}
}

var unimplementedEdges = map[check.ID][]check.ID{
	check.IncProject: {check.SecStore},
	check.RegAuth:    {check.SecStore},
}

func TestUnregisteredRowsRunAsNotImplemented(t *testing.T) {
	t.Parallel()

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build() = %v, want nil", err)
	}

	catalog := check.Catalog()
	got := reg.Checks()
	implemented := 0
	for _, c := range got {
		if c.Implemented {
			implemented++
		}
	}
	t.Logf("%d IDs in the registry, %d implemented", len(got), implemented)

	want := slices.Clone(catalog)
	slices.SortStableFunc(want, func(a, b check.Spec) int { return int(a.Group) - int(b.Group) })
	if runtimeBuilt {
		byID := func(id check.ID) int { return slices.IndexFunc(want, func(s check.Spec) bool { return s.ID == id }) }
		i, j := byID(check.EnvRuntime), byID(check.EnvRuntimeMachine)
		want[i], want[j] = want[j], want[i]
	}
	gotSpecs := make([]check.Spec, len(got))
	for i, c := range got {
		gotSpecs[i] = c.Spec
		if (c.Run != nil) != c.Implemented {
			t.Errorf("check %s: Run present %t, Implemented %t", c.ID, c.Run != nil, c.Implemented)
		}
		if !c.Implemented {
			if diff := cmp.Diff(unimplementedEdges[c.ID], c.DependsOn, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("check %s is not implemented; its DependsOn (-want +got):\n%s", c.ID, diff)
			}
		}
	}
	if diff := cmp.Diff(want, gotSpecs); diff != "" {
		t.Fatalf("Checks() differ from the catalog in group order (-want +got):\n%s", diff)
	}

	plan := reg.Plan(check.Selection{})
	outcomes, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{})
	if err != nil {
		t.Fatalf("Run() = %v, want nil", err)
	}
	if len(outcomes) != len(catalog) {
		t.Fatalf("Run returned %d outcomes, want %d (one per catalog row)", len(outcomes), len(catalog))
	}
	wantResult := check.NotImplemented()
	notImplemented, unimplementedRows := 0, 0
	for i, o := range outcomes {
		if o.Spec != want[i] {
			t.Errorf("outcome %d is %s, want %s (plan order)", i, o.Spec.ID, want[i].ID)
		}
		if o.Severity != o.Spec.Severity {
			t.Errorf("outcome %s has severity %s, want the catalog's %s", o.Spec.ID, o.Severity, o.Spec.Severity)
		}
		if o.Spec.Implemented {
			if o.Result.Reason == check.SkipReasonNotImplemented {
				t.Errorf("outcome %s is implemented and reports %+v", o.Spec.ID, o.Result)
			}

			continue
		}
		unimplementedRows++
		if !cmp.Equal(o.Result, wantResult) {
			t.Errorf("outcome %s = %+v, want %+v", o.Spec.ID, o.Result, wantResult)
		} else {
			notImplemented++
		}
	}
	t.Logf("%d/%d unimplemented outcomes Skip/not_implemented", notImplemented, unimplementedRows)
}

func TestRegistryHandsOutCopies(t *testing.T) {
	t.Parallel()

	deps := []check.ID{check.CfgFile}
	b := withImplemented(t, check.NewRegistry(), check.CfgYaml)
	if err := b.Register(check.Check{Spec: row(t, check.CfgYaml), DependsOn: deps, Run: noop}); err != nil {
		t.Fatalf("Register = %v", err)
	}
	deps[0] = check.CfgBom

	reg, err := b.Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	want := []check.ID{check.CfgFile}

	lookup := func() []check.ID {
		t.Helper()
		c, ok := reg.Lookup(check.CfgYaml)
		if !ok {
			t.Fatal("Lookup(cfg.yaml) found nothing")
		}

		return c.DependsOn
	}
	if diff := cmp.Diff(want, lookup()); diff != "" {
		t.Fatalf("DependsOn after mutating the registered slice (-want +got):\n%s", diff)
	}

	c, _ := reg.Lookup(check.CfgYaml)
	c.DependsOn[0] = check.CfgCrlf
	all := reg.Checks()
	firstID := all[0].ID
	for i := range all {
		if all[i].ID == check.CfgYaml {
			all[i].DependsOn[0] = check.CfgCrlf
		}
	}
	slices.Reverse(all)
	for _, st := range reg.Plan(check.Selection{}) {
		if st.ID == check.CfgYaml {
			st.DependsOn[0] = check.CfgCrlf
		}
	}

	if diff := cmp.Diff(want, lookup()); diff != "" {
		t.Errorf("DependsOn after mutating copies (-want +got):\n%s", diff)
	}
	if got := reg.Checks()[0].ID; got != firstID {
		t.Errorf("first check = %s after reversing a copy, want %s", got, firstID)
	}
	if _, ok := reg.Lookup("cfg.nosuch"); ok {
		t.Error(`Lookup("cfg.nosuch") found a check`)
	}
}

func TestPlanSelectsOverTheCatalog(t *testing.T) {
	t.Parallel()

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	all := reg.Checks()
	ofGroups := func(groups ...check.Group) []check.ID {
		var ids []check.ID
		for _, c := range all {
			if slices.Contains(groups, c.Group) {
				ids = append(ids, c.ID)
			}
		}

		return ids
	}
	everything := ofGroups(check.GroupEnvironment, check.GroupConfiguration, check.GroupConnections, check.GroupData, check.GroupRunnable)

	tests := []struct {
		name        string
		sel         check.Selection
		wantIDs     []check.ID
		wantSkipped []check.ID
	}{
		{name: "nil groups is every group", sel: check.Selection{}, wantIDs: everything},
		{name: "empty groups is every group", sel: check.Selection{Groups: []check.Group{}}, wantIDs: everything},
		{name: "one group", sel: check.Selection{Groups: []check.Group{check.GroupConfiguration}}, wantIDs: ofGroups(check.GroupConfiguration)},
		{
			name:    "groups listed out of order keep plan order",
			sel:     check.Selection{Groups: []check.Group{check.GroupRunnable, check.GroupEnvironment}},
			wantIDs: ofGroups(check.GroupEnvironment, check.GroupRunnable),
		},
		{
			name:        "skip marks and keeps",
			sel:         check.Selection{Skip: []check.ID{check.CfgYaml, check.EnvGit}},
			wantIDs:     everything,
			wantSkipped: []check.ID{check.EnvGit, check.CfgYaml},
		},
		{
			name:    "skip of an unknown id matches nothing",
			sel:     check.Selection{Skip: []check.ID{"cfg.nosuch", ""}},
			wantIDs: everything,
		},
		{
			name:    "skip of a check outside the selected groups stays absent",
			sel:     check.Selection{Groups: []check.Group{check.GroupEnvironment}, Skip: []check.ID{check.CfgYaml}},
			wantIDs: ofGroups(check.GroupEnvironment),
		},
		{
			name:    "also adds a check of another group in plan order",
			sel:     check.Selection{Groups: []check.Group{check.GroupRunnable}, Also: []check.ID{check.CfgYaml}},
			wantIDs: append([]check.ID{check.CfgYaml}, ofGroups(check.GroupRunnable)...),
		},
		{
			name: "also adds only the checks it names",
			sel: check.Selection{
				Groups: []check.Group{check.GroupConfiguration},
				Also:   []check.ID{check.PipeEmpty, check.JobExcluded},
			},
			wantIDs: append(ofGroups(check.GroupConfiguration), check.JobExcluded, check.PipeEmpty),
		},
		{
			name:    "also of a check inside the selected groups adds no second step",
			sel:     check.Selection{Groups: []check.Group{check.GroupConfiguration}, Also: []check.ID{check.CfgYaml}},
			wantIDs: ofGroups(check.GroupConfiguration),
		},
		{
			name:    "also without groups is every group",
			sel:     check.Selection{Also: []check.ID{check.CfgYaml}},
			wantIDs: everything,
		},
		{
			name:    "also of an unknown id matches nothing",
			sel:     check.Selection{Groups: []check.Group{check.GroupEnvironment}, Also: []check.ID{"zzz.nosuch", ""}},
			wantIDs: ofGroups(check.GroupEnvironment),
		},
		{
			name: "skip marks a check brought in by also",
			sel: check.Selection{
				Groups: []check.Group{check.GroupConfiguration},
				Also:   []check.ID{check.JobExcluded},
				Skip:   []check.ID{check.JobExcluded},
			},
			wantIDs:     append(ofGroups(check.GroupConfiguration), check.JobExcluded),
			wantSkipped: []check.ID{check.JobExcluded},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotIDs, gotSkipped []check.ID
			for _, st := range reg.Plan(tc.sel) {
				gotIDs = append(gotIDs, st.ID)
				if st.Skipped {
					gotSkipped = append(gotSkipped, st.ID)
				}
			}
			if diff := cmp.Diff(tc.wantIDs, gotIDs); diff != "" {
				t.Errorf("plan IDs (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantSkipped, gotSkipped); diff != "" {
				t.Errorf("skipped IDs (-want +got):\n%s", diff)
			}
		})
	}
}
