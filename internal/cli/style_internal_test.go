package cli

import (
	"io"
	"os"
	"testing"

	"github.com/kirg0/glci/internal/report"
)

func TestPlainStyle(t *testing.T) {
	tests := []struct {
		name   string
		why    string
		args   []string
		env    string
		envSet bool
		want   report.Style
	}{
		{
			name: "neither the flag nor NO_COLOR",
			why:  "the default look keeps the symbols",
			args: []string{"lint"},
			want: report.Symbols,
		},
		{
			name: "the flag alone",
			why:  "SPEC §8.5: --no-color prints statuses as letters",
			args: []string{"lint", "--no-color"},
			want: report.Letters,
		},
		{
			name:   "NO_COLOR set to a value",
			why:    "SPEC §8.5: NO_COLOR prints statuses as letters",
			args:   []string{"lint"},
			env:    "1",
			envSet: true,
			want:   report.Letters,
		},
		{
			name:   "NO_COLOR present and empty",
			why:    "no-color.org: an empty NO_COLOR does not disable colour",
			args:   []string{"lint"},
			env:    "",
			envSet: true,
			want:   report.Symbols,
		},
		{
			name:   "the flag beside an empty NO_COLOR",
			why:    "the flag does not wait for the variable",
			args:   []string{"lint", "--no-color"},
			env:    "",
			envSet: true,
			want:   report.Letters,
		},
		{
			name:   "the flag set to false beside NO_COLOR",
			why:    "SPEC §4.2: an explicit flag outranks NO_COLOR",
			args:   []string{"lint", "--no-color=false"},
			env:    "1",
			envSet: true,
			want:   report.Symbols,
		},
		{
			name: "the flag set to true without NO_COLOR",
			why:  "the explicit flag alone disables colour",
			args: []string{"lint", "--no-color=true"},
			want: report.Letters,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tt.env)
			if !tt.envSet {
				if err := os.Unsetenv("NO_COLOR"); err != nil {
					t.Fatalf("Unsetenv(NO_COLOR): %v", err)
				}
			}
			t.Logf("expectation from %s", tt.why)

			got, err := outputLook(parsedCommand(t, tt.args), io.Discard)
			if err != nil {
				t.Fatalf("outputLook(%q): %v", tt.args, err)
			}
			if got.style != tt.want {
				t.Errorf("outputLook(%q) with NO_COLOR=%q (set: %v): style = %v, want %v; %s", tt.args, tt.env, tt.envSet, got.style, tt.want, tt.why)
			}
			if got.depth != report.NoColor {
				t.Errorf("outputLook(%q) with NO_COLOR=%q (set: %v): depth = %v, want NoColor; io.Discard is not a terminal", tt.args, tt.env, tt.envSet, got.depth)
			}
		})
	}
}
