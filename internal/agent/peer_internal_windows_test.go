package agent

import (
	"os"
	"testing"
)

func TestSameUser(t *testing.T) {
	t.Parallel()

	if err := sameUser(uint32(os.Getpid())); err != nil {
		t.Errorf("own process: %v", err)
	}
	if err := sameUser(4); err == nil {
		t.Error("why: SPEC §24.8, an owner that cannot be learned is a stranger\npid 4 passes as the current user")
	}
}
