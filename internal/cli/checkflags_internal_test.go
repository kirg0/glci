package cli

import (
	"testing"
)

func TestCheckFlagsReadsNonInteractive(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"absent", nil, false},
		{"set", []string{"--non-interactive"}, true},
		{"set to false", []string{"--non-interactive=false"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cmd, _, err := NewRootCommand().Find([]string{"tree"})
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatal(err)
			}

			got, err := checkFlags(cmd)
			if err != nil {
				t.Fatal(err)
			}
			if got.NonInteractive != tt.want {
				t.Errorf("NonInteractive = %v, want %v", got.NonInteractive, tt.want)
			}
		})
	}
}
