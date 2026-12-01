//go:build docker

package cli_test

import (
	"testing"
)

func TestCheckSvcReadyReadsThePortsOfTheLocalImage(t *testing.T) {
	t.Parallel()

	const (
		bare      = "stages: [build]\ncompile:\n  stage: build\n  script: [make]\n  services: [zzz/svc-bare:1]\n"
		web       = "stages: [build]\ncompile:\n  stage: build\n  script: [make]\n  services: [zzz/svc-web:1]\n"
		serviceHC = "stages: [build]\ncompile:\n  stage: build\n  script: [make]\n  services:\n    - name: zzz/svc-bare:1\n      variables:\n        HEALTHCHECK_TCP_PORT: \"5432\"\n"
		jobHC     = "stages: [build]\ncompile:\n  stage: build\n  script: [make]\n  variables:\n    HEALTHCHECK_TCP_PORT: \"zzz-not-a-port\"\n  services: [zzz/svc-bare:1]\n"
		globalHC  = "stages: [build]\nvariables:\n  HEALTHCHECK_TCP_PORT: \"5432\"\ncompile:\n  stage: build\n  script: [make]\n  services: [zzz/svc-bare:1]\n"
		inherited = "stages: [build]\nvariables:\n  HEALTHCHECK_TCP_PORT: \"5432\"\ncompile:\n  stage: build\n  script: [make]\n  inherit:\n    variables: false\n  services: [zzz/svc-bare:1]\n"
	)
	const (
		noPort = "1 service image with no tcp port to wait for: zzz/svc-bare:1"
		hcNote = "no service image of the profile is inspected; 1 service not inspected, HEALTHCHECK_TCP_PORT is set"
	)

	tests := []struct {
		name    string
		why     string
		ci      string
		extra   []string
		status  string
		detail  string
		code    int
		inspect bool
	}{
		{
			name:   "port exposed under warn",
			why:    "the stand-in runtime gives every image but zzz/svc-bare an 8080/tcp port: nothing to warn about",
			ci:     web,
			extra:  []string{"--fail-on", "warn"},
			status: "pass",
			detail: "1 service image with a tcp port to wait for",
			code:   0,
		},
		{
			name:   "no port under the default threshold",
			why:    "SPEC §4.3: under block a Warn prints and leaves the code alone",
			ci:     bare,
			status: "fail",
			detail: noPort,
			code:   0,
		},
		{
			name:   "no port under warn",
			why:    "SPEC §4.3: under warn any Warn gives code 4",
			ci:     bare,
			extra:  []string{"--fail-on", "warn"},
			status: "fail",
			detail: noPort,
			code:   4,
		},
		{
			name:   "port variable of the service",
			why:    "control of the row above: the same image with HEALTHCHECK_TCP_PORT in the service variables is no finding",
			ci:     serviceHC,
			extra:  []string{"--fail-on", "warn"},
			status: "pass",
			detail: hcNote,
			code:   0,
		},
		{
			name:   "port variable of the job, value not a port",
			why:    "the value is not evaluated, the name is enough",
			ci:     jobHC,
			extra:  []string{"--fail-on", "warn"},
			status: "pass",
			detail: hcNote,
			code:   0,
		},
		{
			name:   "global port variable reaches the service",
			why:    "a global variable is in the job environment through phase 7, so run reads it",
			ci:     globalHC,
			extra:  []string{"--fail-on", "warn"},
			status: "pass",
			detail: hcNote,
			code:   0,
		},
		{
			name:   "global port variable with inherit variables false",
			why:    "inherit:variables:false drops the global variable from the job environment, so run does not read it and the image is asked",
			ci:     inherited,
			extra:  []string{"--fail-on", "warn"},
			status: "fail",
			detail: noPort,
			code:   4,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.ci})
			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			row, ok := checksByID(t, streamedChecks(t, got.stdout))["svc.ready"]
			if !ok {
				t.Fatalf("why: %s\nno svc.ready in the stream:\n%s\nstderr: %s", tc.why, got.stdout, got.stderr)
			}
			if row.Severity != "warn" {
				t.Errorf("why: %s\nseverity = %q, want warn", tc.why, row.Severity)
			}
			if row.Status != tc.status || row.Detail != tc.detail {
				t.Errorf("why: %s\nsvc.ready = %s %q, want %s %q", tc.why, row.Status, row.Detail, tc.status, tc.detail)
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
