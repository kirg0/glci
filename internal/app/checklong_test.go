package app_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/vars"
)

func TestLongIsMaskedAsOneText(t *testing.T) {
	t.Parallel()

	const one, many = "zzz-secret-value", "zzz-first-line\nzzz-second-line"
	defs := []vars.Var{{Name: "ZZZ_ONE", Value: one, Masked: true}, {Name: "ZZZ_MANY", Value: many, Masked: true}}
	mask := func(s string) string { return vars.MaskIn(s, defs) }

	long := "token " + one + " end\n<" + many + ">"
	outcomes := []check.Outcome{outcome("cfg.yaml", check.GroupConfiguration, check.SeverityBlock, check.SeverityBlock,
		check.Result{Status: check.StatusFail, Detail: "saw " + one, Long: long})}

	for _, tc := range []struct {
		name         string
		mask         func(string) string
		detail, long string
	}{
		{"control: no mask", nil, "saw " + one, long},
		{"masked", mask, "saw [MASKED]", "token [MASKED] end\n<[MASKED]>"},
	} {
		rec := &recorder{}
		app.EmitMaskedChecks(emitter(rec), outcomes, tc.mask)
		r, ok := rec.got[0].Data.(events.CheckResult)
		if !ok {
			t.Fatalf("%s: data = %T", tc.name, rec.got[0].Data)
		}
		if diff := cmp.Diff([]string{tc.detail, tc.long}, []string{r.Detail, r.Long}); diff != "" {
			t.Errorf("why: ADR-0471 D2: long goes through the mask of detail, before any split into lines\n%s: detail, long (-want +got):\n%s", tc.name, diff)
		}
	}
}
