package app_test

import (
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
)

func TestBriefDropsExactlyTheStatusWordsCheckWrites(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status check.Status
		passes bool
	}{
		{check.StatusPass, false},
		{check.StatusFail, true},
		{check.StatusWarn, true},
		{check.StatusSkip, false},
		{check.StatusNeedsInput, true},
	}
	for _, tc := range tests {
		t.Run(tc.status.String(), func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			app.EmitMaskedChecks(emitter(events.Brief(rec)), []check.Outcome{{
				Spec:   check.Spec{ID: check.CfgFile},
				Result: check.Result{Status: tc.status},
			}}, nil)

			var results int
			for _, ev := range rec.got {
				if ev.Type == events.TypeCheckResult {
					results++
				}
			}
			if got := results == 1; got != tc.passes {
				t.Errorf("check_result of status %q passes = %t, want %t", tc.status, got, tc.passes)
			}
		})
	}
}
