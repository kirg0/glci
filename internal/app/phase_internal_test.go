package app

import (
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/resolve"
)

func TestPhaseNumberCoversEveryPhase(t *testing.T) {
	t.Parallel()

	phases := resolve.Phases()
	if len(phases) == 0 {
		t.Fatal("resolve.Phases() is empty")
	}
	prev := 0
	for _, id := range phases {
		lead, _, ok := strings.Cut(string(id), "-")
		if !ok {
			t.Fatalf("phase ID %q has no number in front", id)
		}
		want, err := strconv.Atoi(strings.TrimRight(lead, "abcd"))
		if err != nil {
			t.Fatalf("phase ID %q: %v", id, err)
		}
		if got := phaseNumber(id); got != want {
			t.Errorf("phaseNumber(%s) = %d, want %d", id, got, want)
		}
		if n := phaseNumber(id); n < prev {
			t.Errorf("phaseNumber(%s) = %d after %d: the pipeline order goes backwards", id, n, prev)
		}
		prev = phaseNumber(id)
	}
	if got := phaseNumber(""); got != 0 {
		t.Errorf(`phaseNumber("") = %d, want 0: no phase ran`, got)
	}
	t.Logf("%d phases numbered, the last %d", len(phases), prev)
}
