package config_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/config"
)

const strategySHA = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func TestValidateStrategyFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rule string
		want string
		key  string
		why  string
	}{
		{name: "direct alone", rule: "strategy: direct\n"},
		{name: "no strategy is direct", rule: ""},
		{name: "local_file with a path", rule: "strategy: local_file\npath: vendor/a.yml\n"},
		{name: "http with headers and a certificate authority", rule: "strategy: http\nheaders:\n  X-Zzz: zzz\ntls:\n  ca_file: /etc/zzz.pem\n"},
		{name: "gitlab_api with an https url", rule: "strategy: gitlab_api\nurl: https://gitlab.zzz.example\n"},
		{name: "proxy over socks5", rule: "strategy: proxy\nproxy: socks5://127.0.0.1:1080\n"},
		{name: "proxy over http", rule: "strategy: proxy\nproxy: http://127.0.0.1:3128\n"},
		{name: "mirror with an http url", rule: "strategy: mirror\nurl: http://mirror.zzz.example/a.yml\n"},
		{name: "pinned with a file and a lower-case sum", rule: "strategy: pinned\nfile: vendor/a.yml\nsha256: " + strategySHA + "\n"},
		{name: "pinned with an upper-case sum", rule: "strategy: pinned\nfile: vendor/a.yml\nsha256: " + strings.ToUpper(strategySHA) + "\n"},
		{name: "cached alone", rule: "strategy: cached\n"},
		{name: "skip with a reason", rule: "strategy: skip\nreason: zzz\n"},
		{name: "skip without a reason", rule: "strategy: skip\n"},

		{
			name: "local_file without a path", rule: "strategy: local_file\n",
			want: `includes[0].path is required by strategy "local_file"`, key: "- match", why: "D5: path is required",
		},
		{
			name: "gitlab_api without a url", rule: "strategy: gitlab_api\n",
			want: `includes[0].url is required by strategy "gitlab_api"`, key: "- match", why: "D5: url is required",
		},
		{
			name: "mirror without a url", rule: "strategy: mirror\n",
			want: `includes[0].url is required by strategy "mirror"`, key: "- match", why: "D5: url is required",
		},
		{
			name: "proxy without a proxy", rule: "strategy: proxy\n",
			want: `includes[0].proxy is required by strategy "proxy"`, key: "- match", why: "D5: proxy is required",
		},
		{
			name: "pinned without a file", rule: "strategy: pinned\nsha256: " + strategySHA + "\n",
			want: `includes[0].file is required by strategy "pinned"`, key: "- match", why: "D5: file is required",
		},
		{
			name: "pinned without a sum", rule: "strategy: pinned\nfile: vendor/a.yml\n",
			want: `includes[0].sha256 is required by strategy "pinned"`, key: "- match", why: "D5: sha256 is required",
		},
		{
			name: "a blank path counts as missing", rule: "strategy: local_file\npath: \"  \"\n",
			want: `includes[0].path is required by strategy "local_file"`, key: "path:", why: "an empty value is not a value",
		},

		{
			name: "direct with a path", rule: "strategy: direct\npath: vendor/a.yml\n",
			want: `includes[0].path is not read by strategy "direct"`, key: "path:", why: "D5: a field the strategy does not read is an error",
		},
		{
			name: "no strategy with a url", rule: "url: https://zzz.example\n",
			want: `includes[0].url is not read by strategy "direct"`, key: "url:", why: "the absent strategy is direct",
		},
		{
			name: "http with a url", rule: "strategy: http\nurl: https://zzz.example\n",
			want: `includes[0].url is not read by strategy "http"`, key: "url:", why: "http reads the address of the form",
		},
		{
			name: "local_file with headers", rule: "strategy: local_file\npath: vendor/a.yml\nheaders:\n  X-Zzz: zzz\n",
			want: `includes[0].headers is not read by strategy "local_file"`, key: "headers:", why: "a copy sends nothing",
		},
		{
			name: "gitlab_api with headers", rule: "strategy: gitlab_api\nurl: https://zzz.example\nheaders:\n  X-Zzz: zzz\n",
			want: `includes[0].headers is not read by strategy "gitlab_api"`, key: "headers:", why: "gitlab_api sends the token only",
		},
		{
			name: "proxy with a certificate authority", rule: "strategy: proxy\nproxy: http://127.0.0.1:3128\ntls:\n  ca_file: /etc/zzz.pem\n",
			want: `includes[0].tls is not read by strategy "proxy"`, key: "tls:", why: "only http reads tls",
		},
		{
			name: "mirror with a certificate authority", rule: "strategy: mirror\nurl: https://zzz.example/a.yml\ntls:\n  ca_file: /etc/zzz.pem\n",
			want: `includes[0].tls is not read by strategy "mirror"`, key: "tls:", why: "only http reads tls",
		},
		{
			name: "pinned with a path", rule: "strategy: pinned\nfile: vendor/a.yml\nsha256: " + strategySHA + "\npath: vendor/b.yml\n",
			want: `includes[0].path is not read by strategy "pinned"`, key: "path:", why: "pinned reads file, not path",
		},
		{
			name: "cached with a reason", rule: "strategy: cached\nreason: zzz\n",
			want: `includes[0].reason is not read by strategy "cached"`, key: "reason:", why: "only skip reads reason",
		},
		{
			name: "skip with a proxy", rule: "strategy: skip\nproxy: http://127.0.0.1:3128\n",
			want: `includes[0].proxy is not read by strategy "skip"`, key: "proxy:", why: "skip reads reason only",
		},

		{
			name: "gitlab_api url with a scheme that is not web", rule: "strategy: gitlab_api\nurl: ftp://zzz.example\n",
			want: `includes[0].url must be an http or https URL with a host`, key: "url:", why: "D5: http or https",
		},
		{
			name: "mirror url without a host", rule: "strategy: mirror\nurl: https:///a.yml\n",
			want: `includes[0].url must be an http or https URL with a host`, key: "url:", why: "D5: a url without a host reaches nothing",
		},
		{
			name: "mirror url is a bare word", rule: "strategy: mirror\nurl: zzz\n",
			want: `includes[0].url must be an http or https URL with a host`, key: "url:", why: "D5: no scheme",
		},
		{
			name: "proxy with a scheme of its own kind", rule: "strategy: proxy\nproxy: ftp://127.0.0.1:21\n",
			want: `includes[0].proxy must be an http, https or socks5 URL with a host`, key: "proxy:", why: "D5: http, https, socks5",
		},
		{
			name: "proxy with a user", rule: "strategy: proxy\nproxy: http://zzz@127.0.0.1:3128\n",
			want: `includes[0].proxy must not carry a user or a password: the credentials come from token_secret`, key: "proxy:", why: "D5: no userinfo",
		},
		{
			name: "proxy with a user and a password", rule: "strategy: proxy\nproxy: http://zzz:zzz-pw@127.0.0.1:3128\n",
			want: `includes[0].proxy must not carry a user or a password`, key: "proxy:", why: "D5: no userinfo",
		},
		{
			name: "pinned sum is one digit short", rule: "strategy: pinned\nfile: vendor/a.yml\nsha256: " + strategySHA[1:] + "\n",
			want: `includes[0].sha256 must be 64 hexadecimal digits`, key: "sha256:", why: "ADR-0006: 64 hex",
		},
		{
			name: "pinned sum holds a non-hex digit", rule: "strategy: pinned\nfile: vendor/a.yml\nsha256: " + "g" + strategySHA[1:] + "\n",
			want: `includes[0].sha256 must be 64 hexadecimal digits`, key: "sha256:", why: "ADR-0006: hex only",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := []byte("includes:\n  - match: https://zzz.example/a.yml\n" + indentRule(tt.rule))

			_, _, d := config.ParseConfig(".glci/config.yml", src)

			if tt.want == "" {
				wantNoDiagnostics(t, "errors for "+tt.name, d.Errors)

				return
			}
			e := only(t, "errors for "+tt.name+" ("+tt.why+")", d.Errors)
			if !strings.Contains(e.Error(), tt.want) {
				t.Errorf("diagnostic = %q, want it to hold %q (%s)", e.Error(), tt.want, tt.why)
			}
			if tt.key == "- match" {
				pointsAtLineHolding(t, "the diagnostic of "+tt.name, src, e.Pos, "match: https://zzz.example/a.yml")

				return
			}
			pointsAt(t, "the diagnostic of "+tt.name, src, e.Pos, tt.key)
		})
	}
}

func indentRule(rule string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(strings.TrimSuffix(rule, "\n"), "\n") {
		if line != "" {
			b.WriteString("    " + line + "\n")
		}
	}

	return b.String()
}

func TestValidateStrategyFieldsNameTheIndexOfTheRule(t *testing.T) {
	t.Parallel()

	const src = "includes:\n" +
		"  - match: https://zzz.example/a.yml\n" +
		"    strategy: direct\n" +
		"  - match: https://zzz.example/b.yml\n" +
		"    strategy: local_file\n"

	_, _, d := config.ParseConfig(".glci/config.yml", []byte(src))

	e := only(t, "errors", d.Errors)
	if want := `includes[1].path is required by strategy "local_file"`; !strings.Contains(e.Error(), want) {
		t.Errorf("diagnostic = %q, want it to hold %q", e.Error(), want)
	}
}

func TestValidateStrategyFieldsReportsEveryMistakeOfEveryRule(t *testing.T) {
	t.Parallel()

	const src = "includes:\n" +
		"  - match: https://zzz.example/a.yml\n" +
		"    strategy: pinned\n" +
		"    file: vendor/a.yml\n" +
		"    sha256: zzz\n" +
		"  - match: https://zzz.example/b.yml\n" +
		"    strategy: proxy\n" +
		"    proxy: http://zzz@127.0.0.1:3128\n" +
		"  - match: https://zzz.example/c.yml\n" +
		"    strategy: cached\n" +
		"    path: vendor/c.yml\n"

	_, _, d := config.ParseConfig(".glci/config.yml", []byte(src))

	wants := []string{
		`includes[0].sha256 must be 64 hexadecimal digits`,
		`includes[1].proxy must not carry a user or a password`,
		`includes[2].path is not read by strategy "cached"`,
	}
	if d.Errors.Len() != len(wants) {
		t.Fatalf("%d diagnostics, want %d\n%s", d.Errors.Len(), len(wants), report("errors", d.Errors))
	}
	for i, want := range wants {
		if got := d.Errors.Errs[i].Error(); !strings.Contains(got, want) {
			t.Errorf("diagnostic %d = %q, want it to hold %q", i, got, want)
		}
	}
}

func TestValidateStrategyPathsUseTheSandboxAndCertificateAuthorityDoesNot(t *testing.T) {
	t.Parallel()

	const src = "includes:\n" +
		"  - match: https://zzz.example/a.yml\n" +
		"    strategy: local_file\n" +
		"    path: ../outside.yml\n" +
		"  - match: https://zzz.example/b.yml\n" +
		"    strategy: pinned\n" +
		"    file: /abs/../../outside.yml\n" +
		"    sha256: " + strategySHA + "\n" +
		"  - match: https://zzz.example/c.yml\n" +
		"    strategy: http\n" +
		"    tls:\n" +
		"      ca_file: ../ca.pem\n"
	raw := []byte(src)
	cfg, keys, d := config.ParseConfig(".glci/config.yml", raw)
	wantNoDiagnostics(t, "errors of the fixture", d.Errors)

	list := config.ValidatePaths(repoWith(t, nil), cfg, keys)

	for _, dotted := range []string{"includes[0].path", "includes[1].file"} {
		e := wantMessage(t, "path diagnostics", list, dotted+" is not a path inside the repository")
		pointsAtLineHolding(t, "the diagnostic of "+dotted, raw, e.Pos, "outside.yml")
	}
	wantNoMessage(t, "path diagnostics", list, "ca_file")
	wantNoMessage(t, "path diagnostics", list, "includes[2]")
	if list.Len() != 2 {
		t.Errorf("%d path diagnostics, want 2\n%s", list.Len(), report("path diagnostics", list))
	}
}
