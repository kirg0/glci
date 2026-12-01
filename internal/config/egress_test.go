package config_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
)

func TestSecretEgress(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		cfg  config.Config
		want []config.SecretEgress
	}{
		{
			name: "no secrets",
			why:  "SPEC §24.4: a configuration without secret references sends nothing",
			cfg:  config.Config{GitLab: config.GitLab{URL: "https://gitlab.zzz.invalid"}},
		},
		{
			name: "include without token_secret",
			why:  "SPEC §24.4: no secret, no destination",
			cfg: config.Config{
				GitLab:   config.GitLab{URL: "https://gitlab.zzz.invalid"},
				Includes: []config.Include{{Strategy: config.StrategyGitLabAPI, URL: "https://gitlab.zzz.invalid"}},
			},
		},
		{
			name: "gitlab token goes to gitlab.url",
			why:  "SPEC §24.4: gitlab.token_secret travels to gitlab.url",
			cfg:  config.Config{GitLab: config.GitLab{URL: "https://gitlab.zzz.invalid", TokenSecret: "ZZZ_A"}},
			want: []config.SecretEgress{{Secret: "ZZZ_A", Host: "gitlab.zzz.invalid", Addr: "https://gitlab.zzz.invalid", Key: "gitlab.token_secret"}},
		},
		{
			name: "port, case and trailing dot are dropped from the host",
			why:  "SPEC §24.4: the allowlist compares hostnames",
			cfg:  config.Config{GitLab: config.GitLab{URL: "https://GitLab.ZZZ.Invalid.:8443/base", TokenSecret: "ZZZ_A"}},
			want: []config.SecretEgress{{Secret: "ZZZ_A", Host: "gitlab.zzz.invalid", Addr: "https://GitLab.ZZZ.Invalid.:8443/base", Key: "gitlab.token_secret"}},
		},
		{
			name: "gitlab_api and mirror read url",
			why:  "SPEC §24.4: these strategies fetch from url",
			cfg: config.Config{Includes: []config.Include{
				{Strategy: config.StrategyGitLabAPI, Match: "https://other.zzz.invalid/m", URL: "https://api.zzz.invalid", TokenSecret: "ZZZ_A"},
				{Strategy: config.StrategyMirror, Match: "https://other.zzz.invalid/m", URL: "https://mirror.zzz.invalid", TokenSecret: "ZZZ_B"},
			}},
			want: []config.SecretEgress{
				{Secret: "ZZZ_A", Host: "api.zzz.invalid", Addr: "https://api.zzz.invalid", Key: "includes[0].token_secret"},
				{Secret: "ZZZ_B", Host: "mirror.zzz.invalid", Addr: "https://mirror.zzz.invalid", Key: "includes[1].token_secret"},
			},
		},
		{
			name: "http, direct and empty strategy read match",
			why:  "SPEC §24.4: these strategies fetch from match",
			cfg: config.Config{Includes: []config.Include{
				{Strategy: config.StrategyHTTP, Match: "https://h.zzz.invalid/x", URL: "https://ignored.zzz.invalid", TokenSecret: "ZZZ_A"},
				{Strategy: config.StrategyDirect, Match: "https://d.zzz.invalid/x", URL: "https://ignored.zzz.invalid", TokenSecret: "ZZZ_B"},
				{Match: "https://e.zzz.invalid/x", URL: "https://ignored.zzz.invalid", TokenSecret: "ZZZ_C"},
			}},
			want: []config.SecretEgress{
				{Secret: "ZZZ_A", Host: "h.zzz.invalid", Addr: "https://h.zzz.invalid/x", Key: "includes[0].token_secret"},
				{Secret: "ZZZ_B", Host: "d.zzz.invalid", Addr: "https://d.zzz.invalid/x", Key: "includes[1].token_secret"},
				{Secret: "ZZZ_C", Host: "e.zzz.invalid", Addr: "https://e.zzz.invalid/x", Key: "includes[2].token_secret"},
			},
		},
		{
			name: "proxy sends the token to the proxy and headers to match",
			why:  "SPEC §24.4: the proxy gets the token, the origin gets the headers",
			cfg: config.Config{Includes: []config.Include{{
				Strategy: config.StrategyProxy, Match: "https://o.zzz.invalid/x", Proxy: "http://p.zzz.invalid:3128",
				TokenSecret: "ZZZ_A", Headers: map[string]string{"X-ZZZ": "@secret:ZZZ_B"},
			}}},
			want: []config.SecretEgress{
				{Secret: "ZZZ_A", Host: "p.zzz.invalid", Addr: "http://p.zzz.invalid:3128", Key: "includes[0].token_secret"},
				{Secret: "ZZZ_B", Host: "o.zzz.invalid", Addr: "https://o.zzz.invalid/x", Key: "includes[0].headers.X-ZZZ"},
			},
		},
		{
			name: "strategies without a network address",
			why:  "SPEC §24.4: local_file, pinned, cached and skip send nothing",
			cfg: config.Config{Includes: []config.Include{
				{Strategy: config.StrategyLocalFile, Match: "https://a.zzz.invalid/x", TokenSecret: "ZZZ_A", Headers: map[string]string{"X-ZZZ": "@secret:ZZZ_A"}},
				{Strategy: config.StrategyPinned, Match: "https://a.zzz.invalid/x", TokenSecret: "ZZZ_A"},
				{Strategy: config.StrategyCached, Match: "https://a.zzz.invalid/x", TokenSecret: "ZZZ_A"},
				{Strategy: config.StrategySkip, Match: "https://a.zzz.invalid/x", TokenSecret: "ZZZ_A"},
			}},
		},
		{
			name: "order: gitlab, includes by index, token before headers by name",
			why:  "SPEC §5.5: the report order is stable",
			cfg: config.Config{
				GitLab: config.GitLab{URL: "https://g.zzz.invalid", TokenSecret: "ZZZ_G"},
				Includes: []config.Include{
					{Strategy: config.StrategyHTTP, Match: "https://a.zzz.invalid/x", TokenSecret: "ZZZ_T0", Headers: map[string]string{"B-ZZZ": "@secret:ZZZ_H2", "A-ZZZ": "@secret:ZZZ_H1"}},
					{Strategy: config.StrategyHTTP, Match: "https://b.zzz.invalid/x", TokenSecret: "ZZZ_T1"},
				},
			},
			want: []config.SecretEgress{
				{Secret: "ZZZ_G", Host: "g.zzz.invalid", Addr: "https://g.zzz.invalid", Key: "gitlab.token_secret"},
				{Secret: "ZZZ_T0", Host: "a.zzz.invalid", Addr: "https://a.zzz.invalid/x", Key: "includes[0].token_secret"},
				{Secret: "ZZZ_H1", Host: "a.zzz.invalid", Addr: "https://a.zzz.invalid/x", Key: "includes[0].headers.A-ZZZ"},
				{Secret: "ZZZ_H2", Host: "a.zzz.invalid", Addr: "https://a.zzz.invalid/x", Key: "includes[0].headers.B-ZZZ"},
				{Secret: "ZZZ_T1", Host: "b.zzz.invalid", Addr: "https://b.zzz.invalid/x", Key: "includes[1].token_secret"},
			},
		},
		{
			name: "two references in one header value",
			why:  "SPEC §24.4: every referenced secret is its own destination, the key is shared",
			cfg: config.Config{Includes: []config.Include{{
				Strategy: config.StrategyHTTP, Match: "https://a.zzz.invalid/x",
				Headers: map[string]string{"Authorization": "Basic @secret:ZZZ_USER:@secret:ZZZ_PASS"},
			}}},
			want: []config.SecretEgress{
				{Secret: "ZZZ_USER", Host: "a.zzz.invalid", Addr: "https://a.zzz.invalid/x", Key: "includes[0].headers.Authorization"},
				{Secret: "ZZZ_PASS", Host: "a.zzz.invalid", Addr: "https://a.zzz.invalid/x", Key: "includes[0].headers.Authorization"},
			},
		},
		{
			name: "header without a reference",
			why:  "SPEC §24.4: a literal header value holds no secret",
			cfg: config.Config{Includes: []config.Include{{
				Strategy: config.StrategyHTTP, Match: "https://a.zzz.invalid/x",
				Headers: map[string]string{"Accept": "application/json", "X-ZZZ": "secret:ZZZ_A and @secret: and @secret:1ZZZ"},
			}}},
		},
		{
			name: "variable in the host",
			why:  "SPEC §24.4: a host not readable before expansion is empty",
			cfg:  config.Config{Includes: []config.Include{{Strategy: config.StrategyHTTP, Match: "https://$CI_SERVER_FQDN/x", TokenSecret: "ZZZ_A"}}},
			want: []config.SecretEgress{{Secret: "ZZZ_A", Host: "", Addr: "https://$CI_SERVER_FQDN/x", Key: "includes[0].token_secret"}},
		},
		{
			name: "glob in the host",
			why:  "SPEC §24.4: a pattern is not a host",
			cfg:  config.Config{Includes: []config.Include{{Strategy: config.StrategyHTTP, Match: "https://*.corp/x", TokenSecret: "ZZZ_A"}}},
			want: []config.SecretEgress{{Secret: "ZZZ_A", Host: "", Addr: "https://*.corp/x", Key: "includes[0].token_secret"}},
		},
		{
			name: "schemeless match",
			why:  "SPEC §24.4: no scheme, no host",
			cfg:  config.Config{Includes: []config.Include{{Strategy: config.StrategyHTTP, Match: "gitlab.zzz.invalid/x", TokenSecret: "ZZZ_A"}}},
			want: []config.SecretEgress{{Secret: "ZZZ_A", Host: "", Addr: "gitlab.zzz.invalid/x", Key: "includes[0].token_secret"}},
		},
		{
			name: "address that does not parse",
			why:  "SPEC §24.4: a parse error leaves the host empty",
			cfg:  config.Config{Includes: []config.Include{{Strategy: config.StrategyHTTP, Match: "https://a.zzz.invalid:port/x", TokenSecret: "ZZZ_A"}}},
			want: []config.SecretEgress{{Secret: "ZZZ_A", Host: "", Addr: "https://a.zzz.invalid:port/x", Key: "includes[0].token_secret"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			first := tc.cfg.SecretEgress()
			second := tc.cfg.SecretEgress()
			if diff := cmp.Diff(tc.want, first); diff != "" {
				t.Errorf("why: %s\nSecretEgress (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(first, second); diff != "" {
				t.Errorf("why: %s\ntwo calls differ (-first +second):\n%s", tc.why, diff)
			}
		})
	}
}

func TestSecretEgressHostGlyphs(t *testing.T) {
	t.Parallel()

	for _, glyph := range []string{"$", "*", "?", "[", "]", "{", "}"} {
		t.Run(glyph, func(t *testing.T) {
			t.Parallel()

			cfg := config.Config{Includes: []config.Include{{Strategy: config.StrategyHTTP, Match: "https://a" + glyph + ".zzz.invalid/x", TokenSecret: "ZZZ_A"}}}
			got := cfg.SecretEgress()
			if len(got) != 1 || got[0].Host != "" {
				t.Errorf("SecretEgress = %+v, want one destination with an empty host", got)
			}
		})
	}
}

func TestHostAllowed(t *testing.T) {
	t.Parallel()

	allow := map[string][]string{
		"ZZZ_A": {"gitlab.zzz.invalid", "Mixed.ZZZ.Invalid"},
		"ZZZ_E": {},
	}
	tests := []struct {
		name   string
		why    string
		allow  map[string][]string
		secret string
		host   string
		want   bool
	}{
		{name: "listed", why: "exact match", allow: allow, secret: "ZZZ_A", host: "gitlab.zzz.invalid", want: true},
		{name: "case of the host", why: "hostnames are case-insensitive", allow: allow, secret: "ZZZ_A", host: "GitLab.ZZZ.Invalid", want: true},
		{name: "case of the entry", why: "hostnames are case-insensitive", allow: allow, secret: "ZZZ_A", host: "mixed.zzz.invalid", want: true},
		{name: "trailing dot of the host", why: "a root dot names the same host", allow: allow, secret: "ZZZ_A", host: "gitlab.zzz.invalid.", want: true},
		{name: "subdomain", why: "no suffix matching", allow: allow, secret: "ZZZ_A", host: "x.gitlab.zzz.invalid", want: false},
		{name: "parent domain", why: "no prefix matching", allow: allow, secret: "ZZZ_A", host: "zzz.invalid", want: false},
		{name: "other host", why: "not listed", allow: allow, secret: "ZZZ_A", host: "evil.zzz.invalid", want: false},
		{name: "other secret", why: "the list is per secret", allow: allow, secret: "ZZZ_B", host: "gitlab.zzz.invalid", want: false},
		{name: "empty list", why: "an empty list allows nothing", allow: allow, secret: "ZZZ_E", host: "gitlab.zzz.invalid", want: false},
		{name: "empty host", why: "an unknown host is never allowed", allow: allow, secret: "ZZZ_A", host: "", want: false},
		{name: "empty host with an empty entry", why: "an unknown host is never allowed", allow: map[string][]string{"ZZZ_A": {""}}, secret: "ZZZ_A", host: "", want: false},
		{name: "nil map", why: "nothing is allowed without a list", allow: nil, secret: "ZZZ_A", host: "gitlab.zzz.invalid", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := config.HostAllowed(tc.allow, tc.secret, tc.host); got != tc.want {
				t.Errorf("why: %s\nHostAllowed(%q, %q) = %v, want %v", tc.why, tc.secret, tc.host, got, tc.want)
			}
		})
	}
}

func TestRedactAddr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		addr string
		want string
	}{
		{name: "userinfo with a variable host", addr: "https://user:pass@$HOST/x", want: "https://***@$HOST/x"},
		{name: "two at signs", addr: "https://a@b@$H/x", want: "https://***@$H/x"},
		{name: "query cut", addr: "https://$H/x?token=zzz", want: "https://$H/x"},
		{name: "fragment cut", addr: "https://$H/x#zzz", want: "https://$H/x"},
		{name: "fragment before query", addr: "https://$H/x#a?b", want: "https://$H/x"},
		{name: "at sign in the query only", addr: "https://$H/x?u=a@b", want: "https://$H/x"},
		{name: "no userinfo", addr: "https://$H/x/y", want: "https://$H/x/y"},
		{name: "schemeless", addr: "gitlab.zzz.invalid/x", want: "gitlab.zzz.invalid/x"},
		{name: "schemeless with userinfo", addr: "user:pass@$H/x", want: "***@$H/x"},
		{name: "at sign in the path only", addr: "https://$H/x@y", want: "https://$H/x@y"},
		{name: "no path", addr: "https://user@$H", want: "https://***@$H"},
		{name: "empty", addr: "", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := config.RedactAddr(tc.addr); got != tc.want {
				t.Errorf("RedactAddr(%q) = %q, want %q", tc.addr, got, tc.want)
			}
		})
	}
}

func TestSecretEgressHostIsUnknownForAGlyphInUserinfo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		match string
		want  string
	}{
		{name: "control: plain userinfo", match: "https://zzzuser@a.zzz.invalid/x", want: "a.zzz.invalid"},
		{name: "star in userinfo", match: "https://*@a.zzz.invalid/x", want: ""},
		{name: "variable in userinfo", match: "https://$ZZZ_USER@a.zzz.invalid/x", want: ""},
		{name: "brace in userinfo", match: "https://{a,b}@a.zzz.invalid/x", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := config.Config{Includes: []config.Include{{Strategy: config.StrategyHTTP, Match: tt.match, TokenSecret: "ZZZ_A"}}}
			got := cfg.SecretEgress()
			if len(got) != 1 || got[0].Host != tt.want {
				t.Errorf("SecretEgress = %+v, want one destination with host %q", got, tt.want)
			}
		})
	}
}

func TestSecretRefNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{"no reference", "Bearer zzz", nil},
		{"one", "@secret:ZZZ_A", []string{"ZZZ_A"}},
		{"several in order of appearance", "Basic @secret:ZZZ_U:@secret:ZZZ_P", []string{"ZZZ_U", "ZZZ_P"}},
		{"a repeat is reported once", "@secret:ZZZ_A/@secret:ZZZ_B/@secret:ZZZ_A", []string{"ZZZ_A", "ZZZ_B"}},
		{"no name is a literal", "x @secret: y", nil},
		{"a digit cannot start a name", "@secret:1X", nil},
		{"the name ends at the first foreign byte", "@secret:ZZZ_A-x", []string{"ZZZ_A"}},
		{"an underscore starts a name", "@secret:_zzz9", []string{"_zzz9"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := config.SecretRefNames(tt.value)
			if !cmp.Equal(tt.want, got) {
				t.Errorf("SecretRefNames(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestExpandSecretRefs(t *testing.T) {
	t.Parallel()

	values := map[string]string{"ZZZ_U": "zzz-user", "ZZZ_P": "zzz-pass", "ZZZ_E": ""}
	lookup := func(name string) ([]byte, error) {
		v, ok := values[name]
		if !ok {
			return nil, errors.New("zzz no such secret " + name)
		}

		return []byte(v), nil
	}
	tests := []struct {
		name  string
		value string
		want  string
		fail  string
	}{
		{name: "no reference", value: "Bearer zzz", want: "Bearer zzz"},
		{name: "one", value: "Bearer @secret:ZZZ_U", want: "Bearer zzz-user"},
		{name: "several, the rest is literal", value: "Basic @secret:ZZZ_U:@secret:ZZZ_P", want: "Basic zzz-user:zzz-pass"},
		{name: "a repeat is replaced everywhere", value: "@secret:ZZZ_U/@secret:ZZZ_U", want: "zzz-user/zzz-user"},
		{name: "an empty secret leaves nothing", value: "[@secret:ZZZ_E]", want: "[]"},
		{name: "no name is a literal", value: "x @secret: y", want: "x @secret: y"},
		{name: "a digit cannot start a name", value: "@secret:1X", want: "@secret:1X"},
		{name: "the tail after the name stays", value: "@secret:ZZZ_U-x", want: "zzz-user-x"},
		{name: "the callback error stops the expansion", value: "@secret:ZZZ_U @secret:ZZZ_NONE", fail: "zzz no such secret ZZZ_NONE"},
		{name: "the broken reference comes first", value: "@secret:ZZZ_NONE @secret:ZZZ_U", fail: "zzz no such secret ZZZ_NONE"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := config.ExpandSecretRefs(tt.value, lookup)
			if tt.fail != "" {
				if err == nil || err.Error() != tt.fail {
					t.Fatalf("ExpandSecretRefs(%q) error = %v, want %q", tt.value, err, tt.fail)
				}
				if got != "" {
					t.Errorf("ExpandSecretRefs(%q) = %q with an error, want an empty string", tt.value, got)
				}

				return
			}
			if err != nil {
				t.Fatalf("ExpandSecretRefs(%q): %v", tt.value, err)
			}
			if got != tt.want {
				t.Errorf("ExpandSecretRefs(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestExpandSecretRefsAsksOncePerOccurrenceInOrder(t *testing.T) {
	t.Parallel()

	var asked []string
	_, err := config.ExpandSecretRefs("@secret:ZZZ_B @secret:ZZZ_A @secret:ZZZ_B", func(name string) ([]byte, error) {
		asked = append(asked, name)

		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ZZZ_B", "ZZZ_A", "ZZZ_B"}; !cmp.Equal(want, asked) {
		t.Errorf("asked = %v, want %v", asked, want)
	}
}
