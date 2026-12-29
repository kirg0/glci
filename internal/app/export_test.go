package app

import (
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
)

func EmitMaskedChecks(em *events.Emitter, outcomes []check.Outcome, mask func(string) string) {
	for _, o := range outcomes {
		emitCheckResult(em, o, mask)
	}
	em.Emit(events.TypeChecksFinished, checksFinished(outcomes))
}
