package check

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func spec(id ID, g Group) Spec {
	return Spec{ID: id, Title: string(id), Group: g, Severity: SeverityBlock, Scope: ScopeResolve, Implemented: true}
}

func passing(context.Context, *Env) Result { return Result{Status: StatusPass} }

func failing(context.Context, *Env) Result { return Result{Status: StatusFail, Detail: "broken"} }

type edge struct {
	from ID
	to   []ID
}

func buildSynthetic(t *testing.T, catalog []Spec, edges ...edge) *Registry {
	t.Helper()

	deps := make(map[ID][]ID, len(edges))
	for _, e := range edges {
		deps[e.from] = e.to
	}
	b := newBuilder(catalog)
	for _, s := range catalog {
		if err := b.Register(Check{Spec: s, DependsOn: deps[s.ID], Run: passing}); err != nil {
			t.Fatalf("Register(%s) = %v", s.ID, err)
		}
	}
	reg, err := b.Build()
	if err != nil {
		t.Fatalf("Build() = %v", err)
	}

	return reg
}

func planIDs(steps []Step) []ID {
	ids := make([]ID, len(steps))
	for i, st := range steps {
		ids[i] = st.ID
	}

	return ids
}

func TestBuildRefusesImplementedWithoutRun(t *testing.T) {
	t.Parallel()

	b := newBuilder([]Spec{spec("a.one", GroupEnvironment), spec("a.two", GroupEnvironment)})
	if err := b.Register(Check{Spec: spec("a.two", GroupEnvironment), Run: passing}); err != nil {
		t.Fatalf("Register = %v", err)
	}

	reg, err := b.Build()
	if err == nil {
		t.Fatal("Build succeeded, want a refusal of a.one")
	}
	if reg != nil {
		t.Error("Build returned a registry next to the error")
	}
	if want := `check "a.one" is marked implemented in the catalog but has no Run`; !strings.Contains(err.Error(), want) {
		t.Errorf("Build error = %q, want it to contain %q", err, want)
	}
	if strings.Contains(err.Error(), `"a.two"`) {
		t.Errorf("Build error = %q also blames a.two, which has its Run", err)
	}
}

func TestPlanOrder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		catalog []Spec
		edges   []edge
		want    []ID
	}{
		{
			name:    "groups before catalog order",
			catalog: []Spec{spec("c.one", GroupConnections), spec("a.one", GroupEnvironment), spec("e.one", GroupRunnable), spec("b.one", GroupConfiguration), spec("a.two", GroupEnvironment), spec("d.one", GroupData)},
			want:    []ID{"a.one", "a.two", "b.one", "c.one", "d.one", "e.one"},
		},
		{
			name:    "dependency moves ahead inside a group",
			catalog: []Spec{spec("b.one", GroupConfiguration), spec("b.two", GroupConfiguration), spec("b.three", GroupConfiguration)},
			edges:   []edge{{from: "b.one", to: []ID{"b.three"}}},
			want:    []ID{"b.two", "b.three", "b.one"},
		},
		{
			name:    "a freed check takes its catalog place among the ready",
			catalog: []Spec{spec("b.x", GroupConfiguration), spec("b.y", GroupConfiguration), spec("b.z", GroupConfiguration)},
			edges:   []edge{{from: "b.x", to: []ID{"b.y"}}},
			want:    []ID{"b.y", "b.x", "b.z"},
		},
		{
			name:    "reversed chain",
			catalog: []Spec{spec("b.p", GroupConfiguration), spec("b.q", GroupConfiguration), spec("b.r", GroupConfiguration)},
			edges:   []edge{{from: "b.p", to: []ID{"b.q"}}, {from: "b.q", to: []ID{"b.r"}}},
			want:    []ID{"b.r", "b.q", "b.p"},
		},
		{
			name:    "diamond breaks ties by catalog",
			catalog: []Spec{spec("b.d", GroupConfiguration), spec("b.c", GroupConfiguration), spec("b.b", GroupConfiguration), spec("b.a", GroupConfiguration)},
			edges: []edge{
				{from: "b.d", to: []ID{"b.b", "b.c"}},
				{from: "b.b", to: []ID{"b.a"}},
				{from: "b.c", to: []ID{"b.a"}},
			},
			want: []ID{"b.a", "b.c", "b.b", "b.d"},
		},
		{
			name:    "edge into an earlier group changes nothing",
			catalog: []Spec{spec("a.one", GroupEnvironment), spec("b.one", GroupConfiguration), spec("b.two", GroupConfiguration), spec("a.two", GroupEnvironment)},
			edges:   []edge{{from: "b.one", to: []ID{"a.two"}}},
			want:    []ID{"a.one", "a.two", "b.one", "b.two"},
		},
		{
			name:    "earlier group first even when a later check is ready sooner",
			catalog: []Spec{spec("b.one", GroupConfiguration), spec("a.one", GroupEnvironment), spec("a.two", GroupEnvironment)},
			edges:   []edge{{from: "a.one", to: []ID{"a.two"}}},
			want:    []ID{"a.two", "a.one", "b.one"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reg := buildSynthetic(t, tc.catalog, tc.edges...)
			if diff := cmp.Diff(tc.want, planIDs(reg.Plan(Selection{}))); diff != "" {
				t.Errorf("plan order (-want +got):\n%s", diff)
			}

			checks := reg.Checks()
			ids := make([]ID, len(checks))
			for i, c := range checks {
				ids[i] = c.ID
			}
			if diff := cmp.Diff(tc.want, ids); diff != "" {
				t.Errorf("Checks() order (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPlanIsDeterministic(t *testing.T) {
	t.Parallel()

	catalog := []Spec{
		spec("b.f", GroupConfiguration), spec("b.e", GroupConfiguration), spec("a.c", GroupEnvironment),
		spec("b.d", GroupConfiguration), spec("a.b", GroupEnvironment), spec("b.a", GroupConfiguration),
		spec("c.z", GroupConnections), spec("b.y", GroupConfiguration),
	}
	edges := []edge{
		{from: "b.f", to: []ID{"b.a", "a.b"}},
		{from: "b.e", to: []ID{"b.d"}},
		{from: "c.z", to: []ID{"b.f", "a.c"}},
		{from: "a.c", to: []ID{"a.b"}},
	}

	first := planIDs(buildSynthetic(t, catalog, edges...).Plan(Selection{}))
	for i := range 50 {
		got := planIDs(buildSynthetic(t, catalog, edges...).Plan(Selection{}))
		if diff := cmp.Diff(first, got); diff != "" {
			t.Fatalf("build %d planned differently (-first +got):\n%s", i+2, diff)
		}
	}
}

func TestRegistryRunGatesOnlyInsideThePlan(t *testing.T) {
	t.Parallel()

	b := newBuilder([]Spec{spec("a.dep", GroupEnvironment), spec("b.user", GroupConfiguration)})
	for _, c := range []Check{
		{Spec: spec("a.dep", GroupEnvironment), Run: failing},
		{Spec: spec("b.user", GroupConfiguration), DependsOn: []ID{"a.dep"}, Run: passing},
	} {
		if err := b.Register(c); err != nil {
			t.Fatalf("Register(%s) = %v", c.ID, err)
		}
	}
	reg, err := b.Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}

	type view struct {
		ID     ID
		Status Status
		Reason SkipReason
	}
	run := func(sel Selection) []view {
		t.Helper()
		out, err := Run(context.Background(), reg.Plan(sel), &Env{}, RunOptions{})
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
		views := make([]view, len(out))
		for i, o := range out {
			views[i] = view{ID: o.Spec.ID, Status: o.Result.Status, Reason: o.Result.Reason}
		}

		return views
	}

	whole := []view{
		{ID: "a.dep", Status: StatusFail},
		{ID: "b.user", Status: StatusSkip, Reason: SkipReasonDependsFailed},
	}
	if diff := cmp.Diff(whole, run(Selection{})); diff != "" {
		t.Errorf("both groups (-want +got):\n%s", diff)
	}

	onlyB := []view{{ID: "b.user", Status: StatusPass}}
	if diff := cmp.Diff(onlyB, run(Selection{Groups: []Group{GroupConfiguration}})); diff != "" {
		t.Errorf("group B alone (-want +got):\n%s", diff)
	}
}
