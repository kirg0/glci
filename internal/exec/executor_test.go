package exec

import "testing"

func TestPhaseString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		phase Phase
		want  string
	}{
		{name: "script", phase: PhaseScript, want: "step_script"},
		{name: "after", phase: PhaseAfter, want: "after_script"},
		{name: "zero", phase: Phase(0), want: "Phase(0)"},
		{name: "unknown", phase: Phase(99), want: "Phase(99)"},
		{name: "negative", phase: Phase(-1), want: "Phase(-1)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.phase.String(); got != tt.want {
				t.Errorf("Phase(%d).String() = %q, want %q", int(tt.phase), got, tt.want)
			}
		})
	}
}
