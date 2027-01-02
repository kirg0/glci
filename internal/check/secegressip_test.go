package check_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

func TestSecEgressOffersAnIPLiteralAndNoOtherOddHost(t *testing.T) {
	t.Parallel()

	const odd = "the host is neither a plain ASCII name nor an IP address, so it is not offered here: check it, then list it under allow_secret_hosts.CORP_TOKEN in .glci/local.yml"
	choice := func(host, origin string) check.Fix {
		return egressChoice("CORP_TOKEN", host, "gitlab.token_secret of config.yml sends it to "+origin)
	}
	manual := func(host string) check.Fix {
		return egressManual("gitlab.token_secret", "CORP_TOKEN -> "+host, odd, check.StoreLocal)
	}

	tests := []struct {
		name  string
		why   string
		url   string
		host  string
		offer bool
		want  check.Fix
	}{
		{"IPv6 loopback", "ADR-0459: an IP literal is offered, the field is read back at the first colon", "https://[::1]", "::1", true, choice("::1", "https://[::1]")},
		{"IPv6 with a port", "ADR-0459: the origin keeps the brackets and the port", "https://[2001:db8::1]:8443/zzzpath", "2001:db8::1", true, choice("2001:db8::1", "https://[2001:db8::1]:8443")},
		{"IPv4", "ADR-0459: an IP literal is offered", "https://192.0.2.7", "192.0.2.7", true, choice("192.0.2.7", "https://192.0.2.7")},
		{"a name outside ASCII", "ADR-0459: neither a plain name nor an IP", "https://\u00e4.corp", "\u00e4.corp", false, manual("\u00e4.corp")},
		{"an address with a zone", "ADR-0459: a zone is no part of a plain IP literal", "https://[fe80::1%25eth0]", "fe80::1%eth0", false, manual("fe80::1%eth0")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := config.Config{GitLab: config.GitLab{URL: tc.url, TokenSecret: "CORP_TOKEN"}}
			run := func(allow map[string][]string) check.Result {
				env := check.NewEnv(check.EnvOptions{Prompt: true, Secrets: check.SecretsState{Egress: cfg.SecretEgress(), AllowHosts: allow, SessionHosts: allow}})

				return secretCheck(t, check.SecEgress).Run(context.Background(), env)
			}

			got := run(nil)
			status := check.StatusFail
			if tc.offer {
				status = check.StatusNeedsInput
			}
			if got.Status != status {
				t.Errorf("why: %s\nstatus = %v, want %v (%q)", tc.why, got.Status, status, got.Detail)
			}
			if diff := cmp.Diff([]check.Fix{tc.want}, got.Fixes); diff != "" {
				t.Errorf("why: %s\nFixes (-want +got):\n%s", tc.why, diff)
			}
			if !tc.offer {
				return
			}
			secret, host, ok := check.ParseEgressField(got.Fixes[0].Field)
			if !ok || secret != "CORP_TOKEN" || host != tc.host {
				t.Fatalf("why: %s\nParseEgressField = %q, %q, %v, want CORP_TOKEN, %q, true", tc.why, secret, host, ok, tc.host)
			}
			if after := run(map[string][]string{secret: {host}}); after.Status != check.StatusPass {
				t.Errorf("why: %s\nstatus after the consent = %v (%q), want pass", tc.why, after.Status, after.Detail)
			}
		})
	}
}
