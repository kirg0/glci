//go:build docker

package cli_test

import (
	"strings"
	"testing"
)

func TestCheckSvcImagesFollowsThePullPolicy(t *testing.T) {
	t.Parallel()

	const svcConfig = "stages: [build]\ncompile:\n  stage: build\n  script: [make]\n  services: [zzz/svc-probe:1]\n"
	const jobConfig = "stages: [build]\ncompile:\n  stage: build\n  image: zzz/job-probe:1\n  script: [make]\n"
	const varConfig = "stages: [build]\ncompile:\n  stage: build\n  script: [make]\n  services: [\"$ZZZ_REGISTRY/db:1\"]\n"
	const policyConfig = "stages: [build]\ncompile:\n  stage: build\n  script: [make]\n  services:\n    - name: zzz/svc-probe:1\n      pull_policy: always\n"

	tests := []struct {
		name     string
		why      string
		ci       string
		extra    []string
		verdict  string
		severity string
		detail   string
		code     int
		present  string
	}{
		{
			name:     "missing finds the local image",
			why:      "the stand-in runtime holds every image, and missing looks there first",
			ci:       svcConfig,
			extra:    []string{"--pull", "missing"},
			verdict:  "pass",
			severity: "block",
			detail:   "1 service image available: 1 local, 0 pullable",
			code:     0,
		},
		{
			name:     "always fails on a refused registry",
			why:      "always skips the local image and asks the registry, which the test proxy refuses: a Block finding giving code 4 (SPEC §4.3), as img.present does for a job image under the same flag",
			ci:       svcConfig,
			extra:    []string{"--pull", "always"},
			verdict:  "fail",
			severity: "block",
			detail:   "1 service image not available: zzz/svc-probe:1",
			code:     4,
		},
		{
			name:     "service policy always beats the default",
			why:      "pull_policy of the service outranks the default missing, so the same refused registry fails it",
			ci:       policyConfig,
			verdict:  "fail",
			severity: "block",
			detail:   "1 service image not available: zzz/svc-probe:1",
			code:     4,
		},
		{
			name:     "job image is no subject",
			why:      "control: the same pull flag fails img.present for a job image and leaves svc.images with nothing to ask",
			ci:       jobConfig,
			extra:    []string{"--pull", "always"},
			verdict:  "skip/not_applicable",
			severity: "block",
			detail:   "no job of the profile has services",
			code:     4,
			present:  "fail",
		},
		{
			name:     "variable in the name",
			why:      "a name holding a variable is not asked and not a finding",
			ci:       varConfig,
			extra:    []string{"--pull", "always"},
			verdict:  "pass",
			severity: "block",
			code:     0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.ci})
			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			byID := checksByID(t, streamedChecks(t, got.stdout))
			row, ok := byID["svc.images"]
			if !ok {
				t.Fatalf("why: %s\nno svc.images in the stream:\n%s\nstderr: %s", tc.why, got.stdout, got.stderr)
			}
			if row.Severity != tc.severity {
				t.Errorf("why: %s\nseverity = %q, want %s", tc.why, row.Severity, tc.severity)
			}
			if row.verdict() != tc.verdict {
				t.Errorf("why: %s\nsvc.images = %s %q, want %s", tc.why, row.verdict(), row.Detail, tc.verdict)
			}
			if tc.detail != "" && row.Detail != tc.detail {
				t.Errorf("why: %s\nsvc.images detail = %q, want %q", tc.why, row.Detail, tc.detail)
			}
			if tc.name == "variable in the name" && !strings.Contains(row.Detail, "1 service image name not checked, holding a variable") {
				t.Errorf("why: %s\nsvc.images detail = %q, want the variable note", tc.why, row.Detail)
			}
			if tc.present != "" {
				if v := byID["img.present"].verdict(); v != tc.present {
					t.Errorf("why: %s\nimg.present = %s, want %s", tc.why, v, tc.present)
				}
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
