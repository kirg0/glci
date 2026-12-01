package app_test

import (
	"fmt"
	"testing"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/events"
)

func TestCheckResultCrossesAgreesWithCrossesThresholdOnTheWholeLattice(t *testing.T) {
	t.Parallel()

	var severities []check.Severity
	for v := range 256 {
		if s := check.Severity(v); s.String() != "unknown" {
			severities = append(severities, s)
		}
	}
	var statuses []check.Status
	for v := range 256 {
		if s := check.Status(v); s.String() != "unknown" {
			statuses = append(statuses, s)
		}
	}
	if len(severities) == 0 || len(statuses) == 0 {
		t.Fatalf("the lattice is empty: %d severities, %d statuses", len(severities), len(statuses))
	}
	thresholds := append(config.FailOns(), "")

	crossing := map[config.FailOn]int{}
	cells := 0
	for _, sev := range severities {
		for _, st := range statuses {
			o := thresholdOutcome(sev, st)
			rec := &recorder{}
			app.EmitMaskedChecks(emitter(rec), []check.Outcome{o}, nil)
			var ev events.CheckResult
			found := 0
			for _, e := range rec.got {
				if r, ok := e.Data.(events.CheckResult); ok {
					ev = r
					found++
				}
			}
			if found != 1 {
				t.Fatalf("severity %s, status %s: EmitChecks gave %d check_result events, want 1", sev, st, found)
			}

			for _, on := range thresholds {
				cells++
				t.Run(fmt.Sprintf("%s %s under %q", sev, st, on), func(t *testing.T) {
					want := app.CrossesThreshold([]check.Outcome{o}, on)
					if got := app.CheckResultCrosses(on)(ev); got != want {
						t.Errorf("CheckResultCrosses(%q) on the event = %t, CrossesThreshold on its outcome = %t; the JUnit failure and code 4 read one rule (ADR-0237 D4)", on, got, want)
					}
					if want {
						crossing[on]++
					}
				})
			}
		}
	}
	t.Logf("%d cells: %d severities, %d statuses, %d thresholds", cells, len(severities), len(statuses), len(thresholds))
	for _, on := range thresholds {
		if crossing[on] == 0 {
			t.Errorf("no cell crosses %q: the agreement above is vacuous for it", on)
		}
	}
}
