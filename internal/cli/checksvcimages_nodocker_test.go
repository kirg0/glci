//go:build !docker

package cli_test

import "testing"

func TestCheckSvcImagesIsNotImplementedWithoutTheDockerTag(t *testing.T) {
	t.Parallel()

	const ci = "test:\n  script: [make]\n  services: [zzz/svc-probe:1]\n"
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": ci})
	got := runCLI(t, checkArgs(dir, "--output", "json"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	row, ok := checksByID(t, streamedChecks(t, got.stdout))["svc.images"]
	if !ok {
		t.Fatalf("no svc.images in the stream:\n%s", got.stdout)
	}
	if row.verdict() != "skip/not_implemented" || row.Severity != "block" {
		t.Errorf("svc.images = %s at %q (%q), want skip/not_implemented at block", row.verdict(), row.Severity, row.Detail)
	}
}
