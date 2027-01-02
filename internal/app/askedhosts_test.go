package app_test

import (
	"context"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
)

func TestAskedHostCoversItsPortsAndNoOtherHost(t *testing.T) {
	t.Parallel()

	const (
		gitlab = "gitlab:\n  url: https://gitlab.corp\n  token_secret: CORP_TOKEN\n"
		port   = "includes:\n  - match: https://gitlab.corp:8443/**\n    strategy: http\n    token_secret: CORP_TOKEN\n"
		other  = "  - match: https://other.corp/**\n    strategy: http\n    token_secret: CORP_TOKEN\n"
		names  = "secrets:\n  - name: CORP_TOKEN\n"
	)
	allowed := map[string][]string{"CORP_TOKEN": {"gitlab.corp"}}

	tests := []struct {
		name   string
		why    string
		config string
		asked  map[string][]string
		status check.Status
		detail string
	}{
		{
			name: "control: nothing allowed", why: "both addresses of the host are outside the list",
			config: gitlab + port + names, status: check.StatusFail,
			detail: "2 secret destinations outside allow_secret_hosts of local.yml: CORP_TOKEN -> gitlab.corp, CORP_TOKEN -> gitlab.corp",
		},
		{
			name: "another port of the allowed host", why: "ADR-0459: a consent is as wide as an entry of local.yml, a host without a port",
			config: gitlab + port + names, asked: allowed, status: check.StatusPass,
			detail: "every one of 2 secret destinations is in allow_secret_hosts of local.yml or allowed until glci exits",
		},
		{
			name: "an IPv6 literal", why: "ADR-0459: the consent for ::1 is read back from the configuration as written",
			config: "gitlab:\n  url: https://[::1]:8443\n  token_secret: CORP_TOKEN\n" + names,
			asked:  map[string][]string{"CORP_TOKEN": {"::1"}}, status: check.StatusPass,
			detail: "every one of 1 secret destination is in allow_secret_hosts of local.yml or allowed until glci exits",
		},
		{
			name: "another host", why: "ADR-0459: the consent is for one host",
			config: gitlab + port + other + names, asked: allowed, status: check.StatusFail,
			detail: "1 secret destination outside allow_secret_hosts of local.yml: CORP_TOKEN -> other.corp",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			opts := app.LintOptions{
				File: ".gitlab-ci.yml", NoGit: true, Environ: runtimeEnviron(nil), GitLabVersion: pinnedVersion,
				Root:         writeRepo(t, map[string]string{".gitlab-ci.yml": "build:\n  script: echo zzz\n", ".glci/config.yml": tc.config}),
				ProfileInput: app.ProfileInput{Source: "push", Ref: "main"},
				AskedHosts:   tc.asked,
			}
			res, err := app.Check(context.Background(), opts, app.CheckFlags{}, nil, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("why: %s\nCheck = %v", tc.why, err)
			}
			got := formRun{res: res}.outcome(t, check.SecEgress).Result

			if got.Status != tc.status || got.Detail != tc.detail {
				t.Errorf("why: %s\nsec.egress = %v %q, want %v %q", tc.why, got.Status, got.Detail, tc.status, tc.detail)
			}
		})
	}
}
