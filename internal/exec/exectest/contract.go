package exectest

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/exec"
)

type Opener func(t *testing.T, workspace string) exec.Session

func Contract(t *testing.T, open Opener) {
	t.Helper()

	session := func(t *testing.T) (exec.Session, string) {
		t.Helper()

		ws := t.TempDir()
		s := open(t, ws)
		t.Cleanup(func() { _ = s.Close(context.Background()) })

		return s, ws
	}

	run := func(t *testing.T, s exec.Session, phase exec.Phase, script ...string) {
		t.Helper()

		code, err := s.Run(context.Background(), phase, script)
		if err != nil {
			t.Fatalf("Run(%s, %q): %v", phase, script, err)
		}
		if code != 0 {
			t.Fatalf("Run(%s, %q) exit = %d, want 0", phase, script, code)
		}
	}

	read := func(t *testing.T, ws, name string) string {
		t.Helper()

		root, err := os.OpenRoot(ws)
		if err != nil {
			t.Fatalf("open the workspace: %v", err)
		}
		defer func() { _ = root.Close() }()

		b, err := root.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s from the workspace: %v", name, err)
		}

		return strings.TrimSpace(string(b))
	}

	t.Run("exit codes", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name   string
			phase  exec.Phase
			script []string
			want   int
			why    string
		}{
			{name: "script success", phase: exec.PhaseScript, script: []string{"true"}, want: 0, why: "a clean step_script reports 0"},
			{name: "script failure", phase: exec.PhaseScript, script: []string{"exit 3"}, want: 3, why: "the exit status of step_script is passed through, not collapsed"},
			{name: "after success", phase: exec.PhaseAfter, script: []string{"true"}, want: 0, why: "a clean after_script reports 0"},
			{name: "after failure", phase: exec.PhaseAfter, script: []string{"exit 4"}, want: 4, why: "the exit status of after_script is passed through"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				s, _ := session(t)
				got, err := s.Run(context.Background(), tt.phase, tt.script)
				if err != nil {
					t.Fatalf("Run(%s, %q): %v (%s)", tt.phase, tt.script, err, tt.why)
				}
				if got != tt.want {
					t.Errorf("Run(%s, %q) = %d, want %d (%s)", tt.phase, tt.script, got, tt.want, tt.why)
				}
			})
		}
	})

	t.Run("workspace file reaches the host and after_script", func(t *testing.T) {
		t.Parallel()

		s, ws := session(t)
		run(t, s, exec.PhaseScript, "echo from-script > made.txt")
		if got := read(t, ws, "made.txt"); got != "from-script" {
			t.Errorf("host sees made.txt = %q, want %q: the workspace is not the working directory of the session", got, "from-script")
		}
		run(t, s, exec.PhaseAfter, "cat made.txt > seen.txt")
		if got := read(t, ws, "seen.txt"); got != "from-script" {
			t.Errorf("after_script read made.txt = %q, want %q", got, "from-script")
		}
	})

	t.Run("container filesystem outside the workspace survives between phases", func(t *testing.T) {
		t.Parallel()

		s, ws := session(t)
		run(t, s, exec.PhaseScript, "echo kept > /tmp/glci-contract-marker", "cat /tmp/glci-contract-marker > control.txt")
		if got := read(t, ws, "control.txt"); got != "kept" {
			t.Fatalf("control: the marker read inside step_script = %q, want %q", got, "kept")
		}
		run(t, s, exec.PhaseAfter, "cat /tmp/glci-contract-marker > seen.txt")
		if got := read(t, ws, "seen.txt"); got != "kept" {
			t.Errorf("after_script read the /tmp marker = %q, want %q: the container is not the same one", got, "kept")
		}
	})

	t.Run("exported variable does not reach after_script", func(t *testing.T) {
		t.Parallel()

		s, ws := session(t)
		run(t, s, exec.PhaseScript, "export GLCI_CONTRACT_FOO=bar", `echo "[${GLCI_CONTRACT_FOO}]" > control.txt`)
		if got := read(t, ws, "control.txt"); got != "[bar]" {
			t.Fatalf("control: the variable inside step_script = %q, want %q", got, "[bar]")
		}
		run(t, s, exec.PhaseAfter, `echo "[${GLCI_CONTRACT_FOO}]" > seen.txt`)
		if got := read(t, ws, "seen.txt"); got != "[]" {
			t.Errorf("after_script sees GLCI_CONTRACT_FOO as %q, want %q: a shell variable crossed the phase boundary", got, "[]")
		}
	})

	t.Run("background process does not outlive its phase", func(t *testing.T) {
		t.Parallel()

		// every phase restarts the container, so its pid namespace numbers from 1 again and a helper of the probe can take the
		// pid sleep had; a substring match would then find "sleep" in that helper's own argv
		const check = `[ "$(tr '\0' ' ' < /proc/$(cat pid.txt)/cmdline 2>/dev/null)" = "sleep 301 " ]`
		probe := func(out string) string {
			return "if " + check + "; then echo alive; else echo dead; fi > " + out
		}
		waitProbe := "i=0; while ! " + check + " && [ $i -lt 50 ]; do i=$((i+1)); sleep 0.1; done; " + probe("control.txt")

		s, ws := session(t)
		run(t, s, exec.PhaseScript, "sleep 301 &", "echo $! > pid.txt", waitProbe)
		if got := read(t, ws, "control.txt"); got != "alive" {
			t.Fatalf("control: the probe inside step_script = %q, want %q: the process never appeared, the test proves nothing", got, "alive")
		}
		run(t, s, exec.PhaseAfter, probe("seen.txt"))
		if got := read(t, ws, "seen.txt"); got != "dead" {
			t.Errorf("after_script probe = %q, want %q: a background process survived the phase", got, "dead")
		}
	})

	t.Run("close is idempotent", func(t *testing.T) {
		t.Parallel()

		s, _ := session(t)
		run(t, s, exec.PhaseScript, "true")
		for i := range 2 {
			if err := s.Close(context.Background()); err != nil {
				t.Errorf("Close call %d: %v", i+1, err)
			}
		}
	})

	t.Run("run after close fails", func(t *testing.T) {
		t.Parallel()

		s, _ := session(t)
		if err := s.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}
		for _, phase := range []exec.Phase{exec.PhaseScript, exec.PhaseAfter} {
			code, err := s.Run(context.Background(), phase, []string{"true"})
			if err == nil {
				t.Errorf("Run(%s) after Close = (%d, nil), want an error", phase, code)
			}
		}
	})

	t.Run("after_script failure is a warning", func(t *testing.T) {
		t.Parallel()

		s, _ := session(t)
		got, err := exec.RunStages(context.Background(), s, exec.Stages{Script: []string{"true"}, AfterScript: []string{"exit 3"}, IgnoreAfterErrors: true})
		if err != nil {
			t.Fatalf("RunStages: %v", err)
		}
		if got.Failed || got.ScriptCode != 0 || !got.AfterRan || got.AfterCode != 3 || got.AfterTimedOut {
			t.Errorf("Outcome = %+v, want ScriptCode 0, AfterRan, AfterCode 3, not Failed, not timed out", got)
		}
		if len(got.Warnings) == 0 {
			t.Errorf("Outcome has no warning for the failing after_script")
		}
	})

	t.Run("after_script timeout does not fail the job", func(t *testing.T) {
		t.Parallel()

		s, _ := session(t)
		start := time.Now()
		got, err := exec.RunStages(context.Background(), s, exec.Stages{Script: []string{"true"}, AfterScript: []string{"sleep 30"}, AfterTimeout: 2 * time.Second, IgnoreAfterErrors: true})
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("RunStages took %s, want about the 2s after_script timeout", elapsed)
		}
		if err != nil {
			t.Fatalf("RunStages: %v", err)
		}
		if !got.AfterTimedOut || got.Failed || !got.AfterRan {
			t.Errorf("Outcome = %+v, want AfterRan and AfterTimedOut, not Failed", got)
		}
		if err := s.Close(context.Background()); err != nil {
			t.Errorf("Close after the after_script timeout: %v", err)
		}
	})

	t.Run("after_script runs after a failed script", func(t *testing.T) {
		t.Parallel()

		s, ws := session(t)
		got, err := exec.RunStages(context.Background(), s, exec.Stages{Script: []string{"exit 2"}, AfterScript: []string{"echo ran > after.txt"}, IgnoreAfterErrors: true})
		if err != nil {
			t.Fatalf("RunStages: %v", err)
		}
		if !got.Failed || got.ScriptCode != 2 || !got.AfterRan || got.AfterCode != 0 {
			t.Errorf("Outcome = %+v, want Failed, ScriptCode 2, AfterRan, AfterCode 0", got)
		}
		if seen := read(t, ws, "after.txt"); seen != "ran" {
			t.Errorf("after.txt = %q, want %q: after_script did not run after the failed script", seen, "ran")
		}
	})
}
