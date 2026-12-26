package vars_test

import (
	"testing"

	"github.com/kirg0/glci/internal/vars"
)

func TestOverlayAcyclicAgreesWithExpandAll(t *testing.T) {
	t.Parallel()

	layer := func(entries ...ovEntry) []ovLayer {
		return []ovLayer{{origin: "zzz-layer", entries: entries}}
	}
	tests := []struct {
		name   string
		why    string
		base   []vars.Var
		layers []ovLayer
		want   bool
	}{
		{
			name: "empty layer",
			why:  "nothing declared, nothing to close",
			want: true,
		},
		{
			name:   "no references",
			why:    "plain values never form an edge",
			layers: layer(ovEntry{name: "A", value: "x"}, ovEntry{name: "B", value: "y"}),
			want:   true,
		},
		{
			name:   "self reference",
			why:    "A refers to itself with nothing below it: the server expands it to the empty string",
			layers: layer(ovEntry{name: "A", value: "$A"}),
			want:   true,
		},
		{
			name:   "self reference over a weaker level",
			why:    "the next definition below the layer A is the predefined one, so the reference is no edge to itself",
			base:   []vars.Var{ovVar(vars.LevelPredefined, "A", "x")},
			layers: layer(ovEntry{name: "A", value: "$A"}),
			want:   true,
		},
		{
			name:   "self reference over a project variable that refers to itself",
			why:    "the project A and the layer A sit in different slots and each refers to A: the cycle [A, A]",
			base:   []vars.Var{ovVar(vars.LevelSecret, "A", "$A")},
			layers: layer(ovEntry{name: "A", value: "$A"}),
			want:   false,
		},
		{
			name:   "two names across a project variable and the layer",
			why:    "the project A refers to B and the layer B refers back to A",
			base:   []vars.Var{ovVar(vars.LevelSecret, "A", "$B")},
			layers: layer(ovEntry{name: "B", value: "$A"}),
			want:   false,
		},
		{
			name:   "two names in one layer",
			why:    "A and B refer to each other",
			layers: layer(ovEntry{name: "A", value: "$B"}, ovEntry{name: "B", value: "$A"}),
			want:   false,
		},
		{
			name:   "cycle through a base user",
			why:    "the base X refers to the layer A, which refers back to X",
			base:   []vars.Var{ovVar(vars.LevelGlobal, "X", "$A")},
			layers: layer(ovEntry{name: "A", value: "$X"}),
			want:   false,
		},
		{
			name:   "layer shadows a base name and closes the chain",
			why:    "B of the layer replaces the base B and refers to A, which refers to B",
			base:   []vars.Var{ovVar(vars.LevelGlobal, "A", "$B"), ovVar(vars.LevelGlobal, "B", "x")},
			layers: layer(ovEntry{name: "B", value: "$A"}),
			want:   false,
		},
		{
			name:   "expand false breaks the cycle",
			why:    "a raw value is not scanned for references",
			layers: layer(ovEntry{name: "A", value: "$B", raw: true}, ovEntry{name: "B", value: "$A"}),
			want:   true,
		},
		{
			name:   "braced form",
			why:    "${A} is a reference like $A",
			layers: layer(ovEntry{name: "A", value: "${B}"}, ovEntry{name: "B", value: "${A}"}),
			want:   false,
		},
		{
			name:   "cycle in the base",
			why:    "the slow path: the base alone does not expand",
			base:   []vars.Var{ovVar(vars.LevelGlobal, "P", "$Q"), ovVar(vars.LevelGlobal, "Q", "$P")},
			layers: layer(ovEntry{name: "A", value: "x"}),
			want:   false,
		},
		{
			name:   "layer name overridden by the base",
			why:    "the base A is of a stronger level, so the layer A is not effective and closes nothing",
			base:   []vars.Var{ovVar(vars.LevelCLI, "A", "fixed")},
			layers: layer(ovEntry{name: "A", value: "$A"}),
			want:   true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			row := overlayRow{name: tc.name, why: tc.why, level: vars.LevelGlobal, base: tc.base, layers: tc.layers}
			o := vars.NewOverlay(row.baseCollection(), row.level)
			declared := make([]vars.Declared, 0, len(row.layers))
			for _, l := range row.layers {
				declared = append(declared, l.declared())
			}

			raw, _ := o.Over(nil, declared...)
			_, list := raw.ExpandAll(vars.Options{})
			if got := list.IsEmpty(); got != tc.want {
				t.Fatalf("ExpandAll reports no error = %v, want %v\nwhy: %s\nerrors: %v", got, tc.want, tc.why, list)
			}
			if got := o.Acyclic(declared...); got != list.IsEmpty() {
				t.Errorf("Acyclic = %v, ExpandAll reports no error = %v\nwhy: %s", got, list.IsEmpty(), tc.why)
			}
		})
	}
}
