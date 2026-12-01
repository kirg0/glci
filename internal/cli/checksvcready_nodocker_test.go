//go:build !docker

package cli_test

import "testing"

func TestCheckSvcReadyIsNotImplementedWithoutTheDockerTag(t *testing.T) {
	t.Parallel()

	const ci = "test:\n  script: [make]\n  services: [zzz/svc-bare:1]\n"
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": ci})
	got := runCLI(t, checkArgs(dir, "--output", "json", "--fail-on", "warn"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	row, ok := checksByID(t, streamedChecks(t, got.stdout))["svc.ready"]
	if !ok {
		t.Fatalf("no svc.ready in the stream:\n%s", got.stdout)
	}
	if row.verdict() != "skip/not_implemented" || row.Severity != "warn" {
		t.Errorf("svc.ready = %s at %q (%q), want skip/not_implemented at warn", row.verdict(), row.Severity, row.Detail)
	}
}
