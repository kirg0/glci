//go:build !docker

package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const briefMachineChecks = "env.ci,env.runtime,env.runtime.machine,env.runtime.version,env.privileged,img.present,img.platform,svc.images,svc.ready"

func TestCheckBriefStreamMatchesTheGolden(t *testing.T) {
	t.Parallel()

	run := func() string {
		dir := testfs.TempDir(t)
		writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), briefFailingConfig)
		got := runCLI(t, checkArgs(dir, "--offline", "--skip-checks", briefMachineChecks, "--output", "json-brief"))
		if got.code != 0 || got.stderr != "" {
			t.Fatalf("exit code = %d, stderr = %q, want 0 and nothing", got.code, got.stderr)
		}

		return normaliseGoldenStream(t, got.stdout, dir)
	}
	first, second := run(), run()
	if diff := cmp.Diff(first, second); diff != "" {
		t.Errorf("two runs of the same input differ (-first +second):\n%s", diff)
	}

	golden := filepath.Join(streamGoldenDir, checkBriefGolden+".ndjson")
	if *update {
		if err := os.WriteFile(golden, []byte(first), 0o644); err != nil {
			t.Fatalf("writing the golden: %v", err)
		}

		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("reading the golden: %v; it is written by `go test ./internal/cli -run TestCheckBriefStreamMatchesTheGolden -update`", err)
	}
	if diff := cmp.Diff(string(want), first); diff != "" {
		t.Errorf("stream (-golden +got):\n%s", diff)
	}
}
