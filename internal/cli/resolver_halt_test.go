package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestAnExtendsFailureStopsTheResolverBeforeLaterPhases(t *testing.T) {
	t.Parallel()

	const src = "a:\n  extends: b\nb:\n  extends: a\nc:\n  script: !reference [.nope, script]\n"
	for _, args := range [][]string{{"lint"}, {"dump", "--form", "merged"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, src)

			got := runCLI(t, append(append([]string{}, args...), "-f", path))
			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (stdout: %q, stderr: %q)", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, "cfg.extends:") {
				t.Errorf("stderr = %q, want cfg.extends", got.stderr)
			}
			for _, banned := range []string{"cfg.reference:", "cfg.script:"} {
				if strings.Contains(got.stderr, banned) {
					t.Errorf("stderr = %q, want no %s: the resolver stopped at phase 4", got.stderr, banned)
				}
			}
			if args[0] == "dump" && got.stdout != "" {
				t.Errorf("stdout = %q, want no document", got.stdout)
			}
		})
	}
}

func TestNeedsOfAJobPastTheMatrixCeilingAreNotUndefined(t *testing.T) {
	t.Parallel()

	const src = "" +
		"a: {stage: build, parallel: 9000, script: [x]}\n" +
		"b: {stage: build, parallel: 9000, script: [x]}\n" +
		"c: {stage: test, needs: [a, b], script: [x]}\n"
	tests := []struct {
		name         string
		args         []string
		wantLimits   bool
		wantExitCode int
	}{
		{name: "lint", args: []string{"lint"}, wantLimits: false, wantExitCode: 0},
		{name: "list", args: []string{"list"}, wantLimits: true, wantExitCode: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, src)

			got := runCLI(t, append(append([]string{}, tt.args...), "-f", path))
			if got.code != tt.wantExitCode {
				t.Errorf("exit code = %d, want %d (stdout: %q, stderr: %q)", got.code, tt.wantExitCode, got.stdout, got.stderr)
			}
			out := got.stdout + got.stderr
			for _, banned := range []string{"cfg.needs", "undefined need"} {
				if strings.Contains(out, banned) {
					t.Errorf("output = %q, want no %q", out, banned)
				}
			}
			if has := strings.Contains(out, "cfg.limits"); has != tt.wantLimits {
				t.Errorf("output names cfg.limits = %t, want %t: %q", has, tt.wantLimits, out)
			}
		})
	}
}
