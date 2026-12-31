package cli

import "testing"

func TestScreenFormOfACommandWithoutAScreenIsItsOutputForm(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"--output", "tui"}, {}} {
		cmd, _, err := NewRootCommand().Find([]string{"list"})
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		if hasScreen(cmd) {
			t.Fatal("control: list has a screen now, take another command")
		}
		want, err := outputForm(cmd)
		if err != nil {
			t.Fatal(err)
		}
		got, err := screenForm(cmd)
		if err != nil || got != want {
			t.Errorf("why: ADR-0466: nothing is downgraded or chosen for a command without a screen\nscreenForm(%v) = %q, %v; want %q as outputForm says", args, got, err, want)
		}
	}
}
