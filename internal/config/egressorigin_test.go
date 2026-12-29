package config_test

import (
	"testing"

	"github.com/kirg0/glci/internal/config"
)

func TestEgressOriginDropsEverythingButTheOrigin(t *testing.T) {
	t.Parallel()

	tests := []struct{ addr, want string }{
		{"https://gitlab.zzz.invalid", "https://gitlab.zzz.invalid"},
		{"https://zzzuser:zzzpass@gitlab.zzz.invalid/zzzpath?q=zzzquery#zzzfragment", "https://gitlab.zzz.invalid"},
		{"https://zzzuser@gitlab.zzz.invalid:8443/ci/**/*.yml", "https://gitlab.zzz.invalid:8443"},
		{"http://localhost:8929/", "http://localhost:8929"},
		{"http://[::1]:8929/x", "http://[::1]:8929"},
	}
	for _, tc := range tests {
		if got := config.EgressOrigin(tc.addr); got != tc.want {
			t.Errorf("EgressOrigin(%q) = %q, want %q", tc.addr, got, tc.want)
		}
	}
}
