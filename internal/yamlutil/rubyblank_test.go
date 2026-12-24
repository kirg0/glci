package yamlutil_test

import (
	"testing"

	"github.com/kirg0/glci/internal/yamlutil"
)

func TestRubyBlank(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"the empty string", "", true},
		{"spaces", "   ", true},
		{"tab, line feed and carriage return", "\t\n\r", true},
		{"vertical tab and form feed", "\v\f", true},
		{"a NUL byte", "\x00", true},
		{"spaces around a NUL", " \x00 ", true},
		{"a letter between spaces", " a ", false},
		{"a NBSP", "\u00a0", false},
		{"a NBSP between spaces", " \u00a0 ", false},
		{"a line separator", "\u2028", false},
		{"an ideographic space", "\u3000", false},
		{"invalid UTF-8", "\xff", false},
		{"invalid UTF-8 between spaces", " \xc3 ", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := yamlutil.RubyBlank(tt.in); got != tt.want {
				t.Errorf("RubyBlank(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}
