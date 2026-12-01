package cli_test

import (
	"testing"
)

func TestCheckSvcPortsWarnsAndFollowsTheFailOnThreshold(t *testing.T) {
	t.Parallel()

	const clash = "test:\n  script: [make]\n  services: [postgres:15, postgres:16]\n"
	const clean = "test:\n  script: [make]\n  services: [postgres:15, redis:7]\n"

	tests := []struct {
		name   string
		why    string
		ci     string
		extra  []string
		status string
		detail string
		code   int
	}{
		{
			name:   "clash under the default threshold",
			why:    "SPEC §4.3: under block a Warn prints and leaves the code alone",
			ci:     clash,
			status: "fail",
			detail: "1 network alias shared by two services of one job: test: postgres",
			code:   0,
		},
		{
			name:   "clash under warn",
			why:    "SPEC §4.3: under warn any Warn gives code 4",
			ci:     clash,
			extra:  []string{"--fail-on", "warn"},
			status: "fail",
			detail: "1 network alias shared by two services of one job: test: postgres",
			code:   4,
		},
		{
			name:   "distinct services under warn",
			why:    "control: the same job shape with different images gives no finding and code 0",
			ci:     clean,
			extra:  []string{"--fail-on", "warn"},
			status: "pass",
			detail: "no two services of a job share a network alias (1 job with several services)",
			code:   0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.ci})
			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			row, ok := checksByID(t, streamedChecks(t, got.stdout))["svc.ports"]
			if !ok {
				t.Fatalf("why: %s\nno svc.ports in the stream:\n%s\nstderr: %s", tc.why, got.stdout, got.stderr)
			}
			if row.Severity != "warn" {
				t.Errorf("why: %s\nseverity = %q, want warn", tc.why, row.Severity)
			}
			if row.Status != tc.status || row.Detail != tc.detail {
				t.Errorf("why: %s\nsvc.ports = %s %q, want %s %q", tc.why, row.Status, row.Detail, tc.status, tc.detail)
			}
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if _, exit := lintStream(t, got.stdout); exit != tc.code {
				t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, exit, tc.code)
			}
		})
	}
}
