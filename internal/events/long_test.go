package events_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/events"
)

func TestCheckResultLongStandsAfterDetailAndIsOmittedWhenEmpty(t *testing.T) {
	t.Parallel()

	with := ndjsonLine(t, events.TypeCheckResult, events.CheckResult{Detail: "zzz d", Long: "zzz one\nzzz two"})
	if want := `"detail":"zzz d","long":"zzz one\nzzz two","duration_ms":0`; !strings.Contains(with, want) {
		t.Errorf("why: ADR-0471 D1\nline lacks %s:\n%s", want, with)
	}
	without := ndjsonLine(t, events.TypeCheckResult, events.CheckResult{Detail: "zzz d"})
	if strings.Contains(without, `"long"`) {
		t.Errorf("why: ADR-0471 D1: an empty long is omitted\n%s", without)
	}
}

func TestBriefPassesLongOfAFailedCheck(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	events.Brief(rec).Emit(events.Event{
		Schema: events.Schema, Type: events.TypeCheckResult, TS: stamp,
		Data: events.CheckResult{ID: "zzz.one", Status: "fail", Long: "zzz long"},
	})
	if len(rec.got) != 1 {
		t.Fatalf("events = %d, want the failed check", len(rec.got))
	}
	if got, ok := rec.got[0].Data.(events.CheckResult); !ok || got.Long != "zzz long" {
		t.Errorf("why: ADR-0471 D1: json-brief keeps the field\ndata = %+v", rec.got[0].Data)
	}
}
