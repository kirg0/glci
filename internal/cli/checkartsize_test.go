package cli_test

import (
	"strings"
	"testing"
)

func TestCheckArtSizeFollowsTheConfiguredLimit(t *testing.T) {
	t.Parallel()

	const ci = "pack:\n  script: [make]\n  artifacts:\n    paths: [out/big.bin]\n"
	const limit1 = "gitlab:\n  limits:\n    max_artifacts_size: 1\n"
	big := strings.Repeat("x", 1536*1024)
	small := strings.Repeat("x", 1024)

	tests := []struct {
		name   string
		why    string
		files  map[string]string
		status string
		detail string
	}{
		{
			name:   "file over the configured limit",
			why:    "max_artifacts_size 1 MiB against a 1.5 MiB file under artifacts:paths",
			files:  map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": limit1, "out/big.bin": big},
			status: "fail",
			detail: "1 job over the 1.0 MiB artifact size limit: pack",
		},
		{
			name:   "same file under the default limit",
			why:    "control of the effect: without the configured key the limit is 100 MiB",
			files:  map[string]string{".gitlab-ci.yml": ci, "out/big.bin": big},
			status: "pass",
			detail: "1 job with artifacts estimated under the 100.0 MiB limit",
		},
		{
			name:   "small file under the configured limit",
			why:    "isolation: the failing row minus its oversize file passes",
			files:  map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": limit1, "out/big.bin": small},
			status: "pass",
			detail: "1 job with artifacts estimated under the 1.0 MiB limit",
		},
		{
			name:   "no file at all under the configured limit",
			why:    "a job whose files are not there yet is estimated at zero",
			files:  map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": limit1},
			status: "pass",
			detail: "1 job with artifacts estimated under the 1.0 MiB limit",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, tc.files)
			got := runCLI(t, checkArgs(dir, "--output", "json"))
			row, ok := checksByID(t, streamedChecks(t, got.stdout))["art.size"]
			if !ok {
				t.Fatalf("why: %s\nno art.size in the stream:\n%s\nstderr: %s", tc.why, got.stdout, got.stderr)
			}
			if row.Severity != "warn" {
				t.Errorf("why: %s\nseverity = %q, want warn", tc.why, row.Severity)
			}
			if row.Status != tc.status || row.Detail != tc.detail {
				t.Errorf("why: %s\nart.size = %s %q, want %s %q", tc.why, row.Status, row.Detail, tc.status, tc.detail)
			}
		})
	}
}
