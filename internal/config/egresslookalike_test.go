package config_test

import (
	"net/url"
	"testing"

	"github.com/kirg0/glci/internal/config"
)

func TestHostAllowedFoldsNoLetterOfAnotherScriptIntoASCII(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		listed  string
		addr    string
		allowed bool
	}{
		{"another case", "hostnames compare case-insensitively", "gitlab.corp", "https://GitLab.corp", true},
		{"trailing dot", "a rooted name is the same host", "gitlab.corp", "https://gitlab.corp./", true},
		{"non-ASCII, lower listed", "letters outside ASCII still fold among themselves", "\u00e4.corp", "https://\u00c4.corp", true},
		{"non-ASCII, upper listed", "the other direction", "\u00c4.corp", "https://\u00e4.corp", true},
		{"capital I with a dot above", "U+0130 lowers to ASCII i, yet Go dials xn--gitlab-qyd.corp", "gitlab.corp", "https://g\u0130tlab.corp", false},
		{"the same percent-encoded", "url.Parse decodes the host", "gitlab.corp", "https://g%C4%B0tlab.corp", false},
		{"Kelvin sign", "U+212A lowers to ASCII k", "k.corp", "https://\u212a.corp", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			u, err := url.Parse(tc.addr)
			if err != nil {
				t.Fatalf("why: %s\nfixture does not parse: %v", tc.why, err)
			}
			allow := map[string][]string{"ZZZ_A": {tc.listed}}
			if got := config.HostAllowed(allow, "ZZZ_A", u.Hostname()); got != tc.allowed {
				t.Errorf("why: %s\nHostAllowed(%q, host of %q) = %v, want %v", tc.why, tc.listed, tc.addr, got, tc.allowed)
			}
			want := config.EgressHostNotListed
			if tc.allowed {
				want = config.EgressAllowed
			}
			if got := config.SecretRefusal(allow, "ZZZ_A", tc.addr); got != want {
				t.Errorf("why: %s\nSecretRefusal(%q) = %v, want %v", tc.why, tc.addr, got, want)
			}
		})
	}
}
