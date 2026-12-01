package config_test

import (
	"testing"

	"github.com/kiril/glci/internal/config"
)

func TestSchemeCarriesSecret(t *testing.T) {
	t.Parallel()

	tests := []struct {
		addr string
		want bool
		why  string
	}{
		{"https://gitlab.zzz.invalid/x", true, "https carries a secret to any host"},
		{"HTTPS://gitlab.zzz.invalid", true, "the scheme is case-insensitive"},
		{"http://gitlab.zzz.invalid", false, "plain http to a name"},
		{"http://localhost", true, "localhost by its name"},
		{"http://LOCALHOST:8929/x", true, "the name is case-insensitive and the port does not matter"},
		{"http://localhost./x", true, "a root dot names the same host"},
		{"http://127.0.0.1", true, "127/8 by its literal"},
		{"http://127.255.255.254:80", true, "127/8 by its literal, upper end"},
		{"http://[::1]:8929", true, "::1 by its literal"},
		{"http://[::ffff:127.0.0.1]", true, "IPv4-mapped loopback unwraps"},
		{"http://[::ffff:10.0.0.1]", false, "IPv4-mapped private address is not loopback"},
		{"http://10.0.0.1", false, "a private address is not loopback"},
		{"http://0.0.0.0", false, "the unspecified address is not loopback"},
		{"http://128.0.0.1", false, "the neighbour of 127/8"},
		{"http://127.0.0.1.zzz.invalid", false, "a name that starts like a literal is a name"},
		{"http://localhost.zzz.invalid", false, "a name that starts like localhost is a name"},
		{"http://a.localhost", false, "only the name localhost itself"},
		{"http://zzz@localhost", true, "userinfo does not change the host"},
		{"http://localhost@gitlab.zzz.invalid", false, "the host is after the last at sign"},
		{"http://", false, "no host"},
		{"gitlab.zzz.invalid", false, "no scheme"},
		{"://", false, "a string url.Parse rejects"},
		{"", false, "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			t.Parallel()

			if got := config.SchemeCarriesSecret(tt.addr); got != tt.want {
				t.Errorf("SchemeCarriesSecret(%q) = %v, want %v (%s)", tt.addr, got, tt.want, tt.why)
			}
		})
	}
}

func TestSecretRefusalNamesTheFirstReasonOfTheSender(t *testing.T) {
	t.Parallel()

	allow := map[string][]string{
		"ZZZ_A": {"gitlab.zzz.invalid", "localhost", "127.0.0.2"},
		"ZZZ_E": {},
	}
	tests := []struct {
		name   string
		secret string
		addr   string
		want   config.EgressRefusal
		why    string
	}{
		{"https on a listed host", "ZZZ_A", "https://gitlab.zzz.invalid/x", config.EgressAllowed, "docs/adr/0372 D4"},
		{"http on a listed host", "ZZZ_A", "http://gitlab.zzz.invalid/x", config.EgressPlainHTTP, "docs/adr/0372 D4: the list does not lift the scheme rule"},
		{"http on localhost, listed", "ZZZ_A", "http://localhost:8929", config.EgressAllowed, "docs/adr/0372 D4"},
		{"http on a loopback literal, listed", "ZZZ_A", "http://127.0.0.2", config.EgressAllowed, "docs/adr/0372 D4"},
		{"http on localhost, not listed", "ZZZ_E", "http://localhost", config.EgressHostNotListed, "the loopback exception is not an allowlist entry"},
		{"https on a host that is not listed", "ZZZ_A", "https://other.zzz.invalid", config.EgressHostNotListed, "docs/adr/0372 D4: the list is checked first"},
		{"http on a host that is not listed", "ZZZ_A", "http://other.zzz.invalid", config.EgressHostNotListed, "an unlisted host is named as unlisted, not as plain http"},
		{"another secret", "ZZZ_B", "https://gitlab.zzz.invalid", config.EgressHostNotListed, "the list is per secret"},
		{"an address url.Parse rejects", "ZZZ_A", "http://%zz", config.EgressHostNotListed, "no host can be read"},
		{"an address without a host", "ZZZ_A", "https:///x", config.EgressHostNotListed, "an unknown host is never allowed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := config.SecretRefusal(allow, tt.secret, tt.addr); got != tt.want {
				t.Errorf("SecretRefusal(%q, %q) = %v, want %v (%s)", tt.secret, tt.addr, got, tt.want, tt.why)
			}
		})
	}
}
