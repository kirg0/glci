package check_test

import (
	"context"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

func TestSecEgressOffersNoLookalikeOfAListedHost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		listed string
		addr   string
	}{
		{"capital I with a dot above", "gitlab.corp", "https://g\u0130tlab.corp"},
		{"the same percent-encoded", "gitlab.corp", "https://g%C4%B0tlab.corp"},
		{"Kelvin sign", "k.corp", "https://\u212a.corp"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := config.Config{GitLab: config.GitLab{URL: tc.addr, TokenSecret: "ZZZ_A"}}
			state := check.SecretsState{Egress: cfg.SecretEgress(), AllowHosts: map[string][]string{"ZZZ_A": {tc.listed}}}

			got := secretCheck(t, check.SecEgress).Run(context.Background(), check.NewEnv(check.EnvOptions{Secrets: state, Prompt: true}))

			if got.Status != check.StatusFail {
				t.Errorf("why: a lookalike of a listed host is another host, and no form allows it\nstatus = %v (%q)", got.Status, got.Detail)
			}
			if len(got.Fixes) != 1 || got.Fixes[0].Kind != check.FixManual {
				t.Errorf("why: ADR-0459 D4: a step by hand only, no prompt_choice\nFixes = %+v", got.Fixes)
			}
		})
	}
}
