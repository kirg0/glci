package report_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func TestLongReachesNoTextReport(t *testing.T) {
	t.Parallel()

	const marker = "zzz-long-marker"
	render := func(long string) map[string]string {
		ev := events.CheckResult{ID: "zzz.one", Group: "A", Severity: "block", Status: "fail", Detail: "zzz detail", Long: long, Fixes: []events.Fix{}}
		out := map[string]string{}
		var plain, pretty, junit bytes.Buffer
		emit(report.NewPlain(&plain, &plain, report.Symbols), events.TypeCheckResult, ev)
		emit(report.NewPretty(&pretty, &pretty, report.Symbols, report.TrueColor), events.TypeCheckResult, ev)
		j := report.NewJUnit("check")
		emit(j, events.TypeCheckResult, ev)
		never := func(events.BaselineDiff) bool { return false }
		keep := func(s string) string { return s }
		if err := j.Write(&junit, func(events.CheckResult) bool { return true }, never, keep); err != nil {
			t.Fatalf("Write: %v", err)
		}
		out["plain"], out["pretty"], out["junit"] = plain.String(), pretty.String(), junit.String()

		return out
	}
	with, without := render(marker+"\nsecond"), render("")
	for name, text := range without {
		if !strings.Contains(text, "zzz detail") {
			t.Fatalf("control: %s drew nothing: %q", name, text)
		}
	}
	if diff := cmp.Diff(without, with); diff != "" {
		t.Errorf("why: ADR-0471 D3: plain, pretty and JUnit do not change with long (-without +with):\n%s", diff)
	}
}
