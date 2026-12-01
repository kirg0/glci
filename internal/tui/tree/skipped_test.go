package tree_test

import (
	"testing"

	"github.com/kirg0/glci/internal/tui/tree"
)

func TestRenderSkipped(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   []string
		want string
	}{
		{"nil", nil, ""},
		{"empty", []string{}, ""},
		{"one line", []string{"zzz a"}, "incomplete pipeline: the jobs of these includes are missing\n  zzz a"},
		{"two lines keep their order", []string{"zzz b", "zzz a"}, "incomplete pipeline: the jobs of these includes are missing\n  zzz b\n  zzz a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tree.RenderSkipped(tt.in); got != tt.want {
				t.Errorf("RenderSkipped(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
