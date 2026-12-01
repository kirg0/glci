package check_test

import (
	"testing"

	"github.com/kiril/glci/internal/check"
)

func TestIncCacheIsApplicableUnderOfflineOrStrategyCached(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		report check.ResolveReport
		reason check.SkipReason
		pass   bool
	}{
		{name: "neither", report: check.ResolveReport{Reached: 8}, reason: check.SkipReasonNotApplicable},
		{name: "offline", report: check.ResolveReport{Reached: 8, Offline: true}, pass: true},
		{name: "strategy cached", report: check.ResolveReport{Reached: 8, CachedStrategy: true}, pass: true},
		{name: "both", report: check.ResolveReport{Reached: 8, Offline: true, CachedStrategy: true}, pass: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{Resolve: &tt.report})

			got := configCheck(t, check.IncCache).Run(t.Context(), env)

			if tt.pass {
				if got.Status != check.StatusPass {
					t.Errorf("status = %v (%q), want pass", got.Status, got.Detail)
				}

				return
			}
			if got.Status != check.StatusSkip || got.Reason != tt.reason {
				t.Errorf("result = %v/%v (%q), want skip/not_applicable", got.Status, got.Reason, got.Detail)
			}
			if want := "the include cache is read in place of the network only under --offline or strategy cached"; got.Detail != want {
				t.Errorf("detail = %q, want %q", got.Detail, want)
			}
		})
	}
}
