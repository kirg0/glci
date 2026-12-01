package app_test

import (
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
)

func TestCrossesThresholdAskedCountsUnansweredNeedsInput(t *testing.T) {
	t.Parallel()
	table := []struct {
		name   string
		sev    check.Severity
		status check.Status
		on     config.FailOn
		asked  bool
		want   bool
		why    string
	}{
		{"block needs_input not asked, default", check.SeverityBlock, check.StatusNeedsInput, "", false, false, "ADR-0294 D9: a run that could not ask leaves needs_input out"},
		{"block needs_input asked, default", check.SeverityBlock, check.StatusNeedsInput, "", true, true, "ADR-0294 D9: asked, a block needs_input counts at the default threshold"},
		{"warn needs_input asked, default", check.SeverityWarn, check.StatusNeedsInput, "", true, false, "a warn finding is below the default block threshold"},
		{"warn needs_input not asked, warn", check.SeverityWarn, check.StatusNeedsInput, config.FailOnWarn, false, false, "not asked, nothing counts at any threshold"},
		{"warn needs_input asked, warn", check.SeverityWarn, check.StatusNeedsInput, config.FailOnWarn, true, true, "ADR-0294 D9: asked, a warn needs_input crosses --fail-on warn"},
		{"info needs_input asked, warn", check.SeverityInfo, check.StatusNeedsInput, config.FailOnWarn, true, false, "info never crosses"},
		{"info needs_input asked, default", check.SeverityInfo, check.StatusNeedsInput, "", true, false, "info never crosses"},
		{"warn fail not asked, warn", check.SeverityWarn, check.StatusFail, config.FailOnWarn, false, true, "control: a plain fail crosses without asking"},
		{"warn fail asked, warn", check.SeverityWarn, check.StatusFail, config.FailOnWarn, true, true, "asking does not take a fail away"},
		{"block pass asked, warn", check.SeverityBlock, check.StatusPass, config.FailOnWarn, true, false, "asking adds nothing for pass"},
		{"block skip asked, default", check.SeverityBlock, check.StatusSkip, "", true, false, "asking adds nothing for skip"},
		{"warn warn asked, warn", check.SeverityWarn, check.StatusWarn, config.FailOnWarn, true, true, "a warn status still counts at warn"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			o := outcome("zzz.one", check.GroupData, c.sev, c.sev, check.Result{Status: c.status})
			if got := app.CrossesThresholdAsked([]check.Outcome{o}, c.on, c.asked); got != c.want {
				t.Errorf("why: %s\nCrossesThresholdAsked(on=%q, asked=%t) = %t, want %t", c.why, c.on, c.asked, got, c.want)
			}
			ev := events.CheckResult{ID: "zzz.one", Severity: c.sev.String(), Status: c.status.String()}
			if got := app.CheckResultCrossesAsked(c.on, c.asked)(ev); got != c.want {
				t.Errorf("why: %s\nCheckResultCrossesAsked(on=%q, asked=%t) on the event = %t, want %t; the JUnit failure and the code read one rule", c.why, c.on, c.asked, got, c.want)
			}
			if c.status != check.StatusNeedsInput || !c.asked {
				plain := app.CrossesThreshold([]check.Outcome{o}, c.on)
				if plain != c.want {
					t.Errorf("why: asked changes nothing outside an asked needs_input\nCrossesThreshold = %t, want %t", plain, c.want)
				}
			}
		})
	}
}

func TestCrossesThresholdAskedReadsTheWholeList(t *testing.T) {
	t.Parallel()
	quiet := outcome("zzz.quiet", check.GroupData, check.SeverityBlock, check.SeverityBlock, check.Result{Status: check.StatusPass})
	asking := outcome("zzz.asking", check.GroupData, check.SeverityWarn, check.SeverityWarn, check.Result{Status: check.StatusNeedsInput})
	list := []check.Outcome{asking, quiet, quiet}
	if !app.CrossesThresholdAsked(list, config.FailOnWarn, true) {
		t.Error("an asking check first in the list must cross")
	}
	list = []check.Outcome{quiet, quiet, asking}
	if !app.CrossesThresholdAsked(list, config.FailOnWarn, true) {
		t.Error("an asking check last in the list must cross")
	}
	if app.CrossesThresholdAsked(list, config.FailOnWarn, false) {
		t.Error("the same list not asked must not cross")
	}
}
