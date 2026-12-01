package report_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/report"
)

func TestHiddenListing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		names []string
		want  string
	}{
		{name: "nil prints nothing", names: nil, want: ""},
		{name: "empty prints nothing", names: []string{}, want: ""},
		{name: "one name under its title", names: []string{".build"}, want: "hidden:\n  .build\n"},
		{name: "the order is the caller's", names: []string{".b", ".a"}, want: "hidden:\n  .b\n  .a\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var b strings.Builder
			report.HiddenListing(&b, tc.names)
			if diff := cmp.Diff(tc.want, b.String()); diff != "" {
				t.Errorf("HiddenListing(%q) (-want +got):\n%s", tc.names, diff)
			}
		})
	}
}
