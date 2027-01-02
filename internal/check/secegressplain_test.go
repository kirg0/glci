package check_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

func TestSecEgressRefusesPlainHTTPToAHostThatIsNotLoopback(t *testing.T) {
	t.Parallel()

	const (
		switchHint = "a secret leaves over https only, plain http only to localhost or a loopback address: switch the address to https"
		listHint   = "allow each host under allow_secret_hosts.NAME in .glci/local.yml"
	)
	destination := func(secret, addr, host, key string) config.SecretEgress {
		return config.SecretEgress{Secret: secret, Host: host, Addr: addr, Key: key}
	}
	plainFake := destination("ZZZ_A", "http://gitlab.zzz.invalid", "gitlab.zzz.invalid", "gitlab.token_secret")
	secureFake := destination("ZZZ_B", "https://api.zzz.invalid/x", "api.zzz.invalid", "includes[0].headers.PRIVATE-TOKEN")
	plainUnlisted := destination("ZZZ_C", "http://other.zzz.invalid", "other.zzz.invalid", "includes[1].token_secret")
	allow := map[string][]string{"ZZZ_A": {"gitlab.zzz.invalid"}, "ZZZ_B": {"api.zzz.invalid"}}

	tests := []struct {
		name      string
		why       string
		egress    []config.SecretEgress
		allow     map[string][]string
		status    check.Status
		detail    string
		longHas   []string
		longLacks []string
	}{
		{
			name: "http to a listed host", why: "docs/adr/0372 D4: a listed host does not make plain http carry a secret",
			egress: []config.SecretEgress{plainFake}, allow: allow, status: check.StatusFail,
			detail:    "1 secret destination over plain http: ZZZ_A -> gitlab.zzz.invalid (plain http)",
			longHas:   []string{"gitlab.token_secret: ZZZ_A -> gitlab.zzz.invalid (plain http)", switchHint},
			longLacks: []string{listHint},
		},
		{
			name: "https to a listed host", why: "control: the same destination over https passes",
			egress: []config.SecretEgress{destination("ZZZ_A", "https://gitlab.zzz.invalid", "gitlab.zzz.invalid", "gitlab.token_secret")},
			allow:  allow,
			status: check.StatusPass,
			detail: "every one of 1 secret destination is in allow_secret_hosts of local.yml",
		},
		{
			name: "http to localhost", why: "docs/adr/0372 D4: localhost is taken by its name",
			egress: []config.SecretEgress{destination("ZZZ_A", "http://localhost:8929", "localhost", "gitlab.token_secret")},
			allow:  map[string][]string{"ZZZ_A": {"localhost"}}, status: check.StatusPass,
			detail: "every one of 1 secret destination is in allow_secret_hosts of local.yml",
		},
		{
			name: "http to a loopback literal", why: "docs/adr/0372 D4: 127/8 by its literal",
			egress: []config.SecretEgress{destination("ZZZ_A", "http://127.0.0.2:8929", "127.0.0.2", "gitlab.token_secret")},
			allow:  map[string][]string{"ZZZ_A": {"127.0.0.2"}}, status: check.StatusPass,
			detail: "every one of 1 secret destination is in allow_secret_hosts of local.yml",
		},
		{
			name: "http to the IPv6 loopback", why: "docs/adr/0372 D4: ::1 by its literal",
			egress: []config.SecretEgress{destination("ZZZ_A", "http://[::1]:8929", "::1", "gitlab.token_secret")},
			allow:  map[string][]string{"ZZZ_A": {"::1"}}, status: check.StatusPass,
			detail: "every one of 1 secret destination is in allow_secret_hosts of local.yml",
		},
		{
			name: "http to an IPv4-mapped loopback", why: "docs/adr/0372 D4: IPv4-mapped unwraps",
			egress: []config.SecretEgress{destination("ZZZ_A", "http://[::ffff:127.0.0.2]", "::ffff:127.0.0.2", "gitlab.token_secret")},
			allow:  map[string][]string{"ZZZ_A": {"::ffff:127.0.0.2"}}, status: check.StatusPass,
			detail: "every one of 1 secret destination is in allow_secret_hosts of local.yml",
		},
		{
			name: "http to a private literal", why: "docs/adr/0372 D4: only loopback is the exception, a private address is not",
			egress: []config.SecretEgress{destination("ZZZ_A", "http://10.0.0.5", "10.0.0.5", "gitlab.token_secret")},
			allow:  map[string][]string{"ZZZ_A": {"10.0.0.5"}}, status: check.StatusFail,
			detail: "1 secret destination over plain http: ZZZ_A -> 10.0.0.5 (plain http)",
		},
		{
			name: "http to a host that is not listed", why: "an unlisted host is named as unlisted, whatever the scheme",
			egress: []config.SecretEgress{plainUnlisted}, allow: allow, status: check.StatusFail,
			detail:    "1 secret destination outside allow_secret_hosts of local.yml: ZZZ_C -> other.zzz.invalid",
			longHas:   []string{listHint},
			longLacks: []string{switchHint, "(plain http)"},
		},
		{
			name: "the plain one leads, an unlisted and a secure one follow", why: "the breaking element goes first; the secure listed one stays out",
			egress: []config.SecretEgress{plainFake, plainUnlisted, secureFake}, allow: allow, status: check.StatusFail,
			detail:    "2 secret destinations outside allow_secret_hosts of local.yml or over plain http: ZZZ_A -> gitlab.zzz.invalid (plain http), ZZZ_C -> other.zzz.invalid",
			longHas:   []string{switchHint, listHint},
			longLacks: []string{"ZZZ_B"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			run := func() check.Result {
				env := check.NewEnv(check.EnvOptions{Secrets: check.SecretsState{Egress: tt.egress, AllowHosts: tt.allow}})

				return secretCheck(t, check.SecEgress).Run(context.Background(), env)
			}
			got := run()
			if again := run(); again.Detail != got.Detail || again.Long != got.Long {
				t.Errorf("two runs differ:\n%q\n%q", got.Detail, again.Detail)
			}

			if got.Status != tt.status {
				t.Fatalf("status = %v, want %v (%s)\nDetail=%q", got.Status, tt.status, tt.why, got.Detail)
			}
			if got.Detail != tt.detail {
				t.Errorf("Detail = %q, want %q (%s)", got.Detail, tt.detail, tt.why)
			}
			for _, s := range tt.longHas {
				if !strings.Contains(got.Long, s) {
					t.Errorf("Long %q lacks %q (%s)", got.Long, s, tt.why)
				}
			}
			for _, s := range tt.longLacks {
				if strings.Contains(got.Long, s) {
					t.Errorf("Long %q holds %q (%s)", got.Long, s, tt.why)
				}
			}
		})
	}
}
