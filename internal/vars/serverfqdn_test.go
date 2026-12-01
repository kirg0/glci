package vars_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/vars"
)

func TestServerFQDN(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		url  string
		want string
	}{
		{"https default port", "https://gitlab.zzz.example", "gitlab.zzz.example"},
		{"https explicit default port", "https://gitlab.zzz.example:443", "gitlab.zzz.example"},
		{"http default port", "http://gitlab.zzz.example:80", "gitlab.zzz.example"},
		{"https on the http port keeps it", "https://gitlab.zzz.example:80", "gitlab.zzz.example:80"},
		{"http on the https port keeps it", "http://gitlab.zzz.example:443", "gitlab.zzz.example:443"},
		{"a non-default port", "https://gitlab.zzz.example:8443", "gitlab.zzz.example:8443"},
		{"a trailing slash", "https://gitlab.zzz.example/", "gitlab.zzz.example"},
		{"a trailing slash after a port", "http://127.0.0.1:8080/", "127.0.0.1:8080"},
		{"a sub-path", "https://zzz.example/gitlab", "zzz.example"},
		{"userinfo", "https://u:p@gitlab.zzz:8443/", "gitlab.zzz:8443"},
		{"no host", "https://", ""},
		{"empty", "", ""},
		{"not a url", "://", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := vars.ServerFQDN(tt.url); got != tt.want {
				t.Errorf("ServerFQDN(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestServerURLUserinfoReachesNoPredefinedVariable(t *testing.T) {
	t.Parallel()

	const secret = "zzzpass"
	f := mrFacts(t, vars.Profile{Source: "merge_request_event", Ref: "feature/x"})
	f.ServerURL = "https://zzzuser:" + secret + "@gitlab.zzz:8443/"

	res, _ := synth(t, f, vars.MomentRules)

	want := map[string]string{
		"CI_SERVER_URL":  "https://gitlab.zzz:8443",
		"CI_SERVER_FQDN": "gitlab.zzz:8443",
		"CI_SERVER_HOST": "gitlab.zzz",
		"CI_SERVER_PORT": "8443",
	}
	for name, value := range want {
		if got := predef(t, res, name).Value; got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
	if got := predef(t, res, "CI_PROJECT_URL").Value; got != "" && !strings.HasPrefix(got, "https://gitlab.zzz:8443/") {
		t.Errorf("CI_PROJECT_URL = %q, want it under https://gitlab.zzz:8443/", got)
	}
	if len(res.Vars) == 0 {
		t.Fatal("the predefined set is empty: nothing was scanned")
	}
	for _, p := range res.Vars {
		for _, leak := range []string{"zzzuser", secret} {
			if text := fmt.Sprintf("%+v", p); strings.Contains(text, leak) {
				t.Errorf("%s holds %q: %s", p.Name, leak, text)
			}
		}
	}
}
