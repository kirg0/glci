package resolve_test

import (
	"testing"
	"time"

	"github.com/kiril/glci/internal/resolve"
)

func TestArtifactExpiry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in    string
		d     time.Duration
		never bool
		ok    bool
		why   string
	}{
		{"never", 0, true, true, "SPEC 15.1: never keeps artifacts forever"},
		{"Never", 0, true, true, "never is matched case-insensitively"},
		{"NEVER", 0, true, true, "never is matched case-insensitively"},
		{"1 week", 7 * 24 * time.Hour, false, true, "plain duration"},
		{"30 days", 30 * 24 * time.Hour, false, true, "the default value parses"},
		{"3600", time.Hour, false, true, "GitLab docs: a bare number is seconds"},
		{"something", 0, false, false, "not a duration"},
		{"$EXPIRY", 0, false, false, "variables are not expanded in expire_in"},
		{"", 0, false, false, "empty is not a duration; the caller substitutes the default"},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			d, never, ok := resolve.ArtifactExpiry(tc.in)
			if d != tc.d || never != tc.never || ok != tc.ok {
				t.Errorf("ArtifactExpiry(%q) = (%v, %v, %v), want (%v, %v, %v): %s", tc.in, d, never, ok, tc.d, tc.never, tc.ok, tc.why)
			}
		})
	}
}
