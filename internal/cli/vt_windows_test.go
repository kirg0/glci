package cli

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestConsoleVTHoldsOffAConsole(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})

	for name, out := range map[string]io.Writer{"pipe": w, "builder": &strings.Builder{}} {
		if !consoleVT(out) {
			t.Errorf("%s: consoleVT = false; only a console without VT may refuse escapes", name)
		}
		enableVT(out)()
	}
}
