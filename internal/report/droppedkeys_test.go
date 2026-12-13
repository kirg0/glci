package report

import "testing"

const droppedKeysRatchet = 2

func TestDroppedKeysDoNotGrow(t *testing.T) {
	t.Parallel()

	if got := len(droppedKeys()); got != droppedKeysRatchet {
		t.Errorf("droppedKeys holds %d rows, the ratchet says %d; a new row arrives with an ADR (ADR-0016), "+
			"and droppedKeysRatchet changes in the same diff", got, droppedKeysRatchet)
	}
}

const wrappedScalarsRatchet = 4

func TestWrappedScalarsDoNotGrow(t *testing.T) {
	t.Parallel()

	if got := len(wrappedScalars()); got != wrappedScalarsRatchet {
		t.Errorf("wrappedScalars holds %d rows, the ratchet says %d; a new row arrives with an ADR, "+
			"and wrappedScalarsRatchet changes in the same diff", got, wrappedScalarsRatchet)
	}
}
