package resolve_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/resolve"
)

type phaseRow struct {
	name   string
	number string
	id     resolve.PhaseID
}

func specNinePhases() []phaseRow {
	return []phaseRow{
		{name: "phase 1, parse", number: "1-", id: resolve.PhaseParse},
		{name: "phase 2, anchors", number: "2-", id: resolve.PhaseAnchors},
		{name: "phase 3a, include: fetch", number: "3a-", id: resolve.PhaseFetch},
		{name: "phase 3b, spec:inputs", number: "3b-", id: resolve.PhaseSpec},
		{name: "phase 3c, $[[ inputs ]]", number: "3c-", id: resolve.PhaseInterp},
		{name: "phase 3d, include: merge", number: "3d-", id: resolve.PhaseMerge},
		{name: "phase 4, extends", number: "4-", id: resolve.PhaseExtends},
		{name: "phase 5, !reference", number: "5-", id: resolve.PhaseReference},
		{name: "phase 6, defaults", number: "6-", id: resolve.PhaseDefaults},
		{name: "phase 7, globals", number: "7-", id: resolve.PhaseGlobals},
		{name: "phase 8, typed", number: "8-", id: resolve.PhaseTyped},
		{name: "phase 9, workflow", number: "9-", id: resolve.PhaseWorkflow},
		{name: "phase 10, matrix", number: "10-", id: resolve.PhaseMatrix},
		{name: "phase 11, job rules", number: "11-", id: resolve.PhaseJobrules},
		{name: "phase 12, graph", number: "12-", id: resolve.PhaseGraph},
	}
}

func TestPhasesIsTheOrderOfSpecNine(t *testing.T) {
	t.Parallel()

	want := make([]resolve.PhaseID, 0, len(specNinePhases()))
	for _, row := range specNinePhases() {
		want = append(want, row.id)
	}

	if diff := cmp.Diff(want, resolve.Phases()); diff != "" {
		t.Errorf("Phases() (-SPEC §9 +registry):\n%s", diff)
	}
}

func TestPhaseIDOpensWithTheNumberOfItsPhase(t *testing.T) {
	t.Parallel()

	for _, row := range specNinePhases() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			if !strings.HasPrefix(string(row.id), row.number) {
				t.Errorf("%s is %q, want it to open with %q: the number is read by whoever reads the ID",
					row.name, row.id, row.number)
			}
		})
	}
}

func TestPhaseIDsAreUnique(t *testing.T) {
	t.Parallel()

	seen := make(map[resolve.PhaseID]int, len(resolve.Phases()))
	for i, id := range resolve.Phases() {
		if first, taken := seen[id]; taken {
			t.Errorf("%q stands at positions %d and %d of the registry, want one phase per value", id, first, i)

			continue
		}
		seen[id] = i
	}
}

func TestPhasesIsReturnedFresh(t *testing.T) {
	t.Parallel()

	// Against SPEC §9, not an earlier call: an aliased array would agree with itself
	want := make([]resolve.PhaseID, 0, len(specNinePhases()))
	for _, row := range specNinePhases() {
		want = append(want, row.id)
	}
	before := resolve.Phases()

	tampered := resolve.Phases()
	tampered[0] = "tampered"

	if diff := cmp.Diff(want, resolve.Phases()); diff != "" {
		t.Errorf("Phases() after a caller edited what it was handed (-SPEC §9 +got):\n%s", diff)
	}
	if diff := cmp.Diff(want, before); diff != "" {
		t.Errorf("the slice handed out earlier (-SPEC §9 +got):\n%s\ntwo callers are holding one array", diff)
	}
}

// Red by design when a phase lands between 5 and 6: move the snapshot deliberately, never this expectation (ADR-0016)
func TestTheParityPointSeamIsBetweenReferenceAndDefaults(t *testing.T) {
	t.Parallel()

	phases := resolve.Phases()

	at := -1
	for i, id := range phases {
		if id == resolve.PhaseReference {
			at = i

			break
		}
	}
	if at < 0 {
		t.Fatalf("the registry %v does not hold %q at all", phases, resolve.PhaseReference)
	}
	if at+1 >= len(phases) {
		t.Fatalf("%q is the last phase of the registry; the parity point has nothing on its far side", resolve.PhaseReference)
	}
	if got := phases[at+1]; got != resolve.PhaseDefaults {
		t.Errorf("the phase after %q is %q, want %q: the snapshot dump --form merged prints is taken on that seam (ADR-0016)",
			resolve.PhaseReference, got, resolve.PhaseDefaults)
	}
}
