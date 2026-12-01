package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
)

const (
	plainWhy      = "docs/adr/0372 D4: a secret leaves over https only, plain http only to localhost or a loopback address"
	plainTail     = ": use https, plain http carries a secret only to localhost or a loopback address"
	plainFakeHost = "p.zzz.example"
	plainLoopback = "127.0.0.2"
	plainOrigin   = "http://f.zzz.example/ci/zzz.yml"
	plainProject  = "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n" + stratRoot
	plainSecrets  = "secrets:\n  - name: ZZZ_TOKEN\n"
)

func TestEverySecretSenderRefusesPlainHTTPToAHostThatIsNotLoopback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files func(host string) map[string]string
		code  string
		msg   func(host string) string
		job   string
	}{
		{
			name: "http strategy, token",
			files: func(host string) map[string]string {
				addr := "http://" + host + "/ci/zzz.yml"

				return map[string]string{
					".gitlab-ci.yml":   stratRemoteCI(addr),
					".glci/config.yml": "includes:\n  - match: " + addr + "\n    strategy: http\n    token_secret: ZZZ_TOKEN\n" + plainSecrets,
				}
			},
			code: "inc.remote",
			msg: func(host string) string {
				return `remote file "http://` + host + `/ci/zzz.yml" is not fetched: secret "ZZZ_TOKEN" is not sent over plain http to host "` + host + `"` + plainTail
			},
			job: "zzz_remote",
		},
		{
			name: "http strategy, header reference",
			files: func(host string) map[string]string {
				addr := "http://" + host + "/ci/zzz.yml"

				return map[string]string{
					".gitlab-ci.yml":   stratRemoteCI(addr),
					".glci/config.yml": "includes:\n  - match: " + addr + "\n    strategy: http\n    headers:\n      X-Zzz: \"@secret:ZZZ_TOKEN\"\n" + plainSecrets,
				}
			},
			code: "inc.remote",
			msg: func(host string) string {
				return `remote file "http://` + host + `/ci/zzz.yml" is not fetched: secret "ZZZ_TOKEN" is not sent over plain http to host "` + host + `"` + plainTail
			},
			job: "zzz_remote",
		},
		{
			name: "mirror, token",
			files: func(host string) map[string]string {
				return map[string]string{
					".gitlab-ci.yml": stratRemoteCI(plainOrigin),
					".glci/config.yml": "includes:\n  - match: " + plainOrigin + "\n    strategy: mirror\n    url: http://" + host + "/mirror/zzz.yml\n" +
						"    token_secret: ZZZ_TOKEN\n" + plainSecrets,
				}
			},
			code: "inc.remote",
			msg: func(host string) string {
				return `remote file "` + plainOrigin + `" is not fetched: secret "ZZZ_TOKEN" is not sent over plain http to host "` + host + `"` + plainTail
			},
			job: "zzz_mirror",
		},
		{
			name: "proxy, secret in the userinfo of the proxy",
			files: func(host string) map[string]string {
				return map[string]string{
					".gitlab-ci.yml": stratRemoteCI(plainOrigin),
					".glci/config.yml": "includes:\n  - match: " + plainOrigin + "\n    strategy: proxy\n    proxy: http://" + host + ":3128\n" +
						"    token_secret: ZZZ_TOKEN\n" + plainSecrets,
				}
			},
			code: "inc.remote",
			msg: func(host string) string {
				return `remote file "` + plainOrigin + `" is not fetched: secret "ZZZ_TOKEN" is not sent over plain http to host "` + host + `"` + plainTail
			},
			job: "zzz_remote",
		},
		{
			name: "gitlab_api, token of the rule",
			files: func(host string) map[string]string {
				return map[string]string{
					".gitlab-ci.yml": plainProject,
					".glci/config.yml": "includes:\n  - match: g/p@main:ci/a.yml\n    strategy: gitlab_api\n    url: http://" + host + "\n" +
						"    token_secret: ZZZ_TOKEN\n" + plainSecrets,
				}
			},
			code: "inc.project",
			msg: func(host string) string {
				return `file "ci/a.yml" of project "g/p" is not fetched: includes[0].token_secret is not sent over plain http to host "` + host + `"` + plainTail
			},
			job: "zzz_api",
		},
		{
			name: "gitlab.token_secret of the instance",
			files: func(host string) map[string]string {
				return map[string]string{
					".gitlab-ci.yml":   plainProject,
					".glci/config.yml": "gitlab:\n  url: http://" + host + "\n  token_secret: ZZZ_TOKEN\n" + plainSecrets,
				}
			},
			code: "inc.project",
			msg: func(host string) string {
				return `file "ci/a.yml" of project "g/p" is not fetched: gitlab.token_secret is not sent over plain http to host "` + host + `"` + plainTail
			},
			job: "zzz_api",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			control := serveStrat(t, false, nil)
			cw := stratSecretWorld(t, control, tt.files(plainLoopback), []string{plainLoopback}, (&countingPassword{}).source())
			got := cw.lint(t, false)
			if got.Failed() || !hasJob(got, tt.job) {
				t.Fatalf("control on %s: diagnostics = %v, jobs = %v, want %s fetched: plain http to loopback carries a secret", plainLoopback, got.Diags.Error(), stratJobs(got), tt.job)
			}
			if len(control.requests()) == 0 {
				t.Fatalf("control on %s: the server saw no request", plainLoopback)
			}

			srv := serveStrat(t, false, nil)
			pw := &countingPassword{}
			w := stratSecretWorld(t, srv, tt.files(plainFakeHost), []string{plainFakeHost}, pw.source())

			res := w.lint(t, false)

			var msgs []string
			for _, d := range res.Diags.Errs {
				if d.Code == tt.code {
					msgs = append(msgs, d.Msg)
				}
			}
			if diff := cmp.Diff([]string{tt.msg(plainFakeHost)}, msgs); diff != "" {
				t.Errorf("%s diagnostics (-want +got) (%s):\n%s", tt.code, plainWhy, diff)
			}
			if hasJob(res, tt.job) {
				t.Errorf("jobs = %v, want %s absent", stratJobs(res), tt.job)
			}
			if n := len(srv.requests()); n != 0 {
				t.Errorf("the server saw %d requests, want 0: the refusal is before any request", n)
			}
			if n := srv.dialer.dials.Load(); n != 0 {
				t.Errorf("the dialer was called %d times, want 0", n)
			}
			if n := pw.asked.Load(); n != 0 {
				t.Errorf("the master password was asked %d times, want 0: a secret that may not leave needs no store", n)
			}
		})
	}
}

func TestProjectTokenIsRefusedOverPlainHTTPBeforeTheStoreOpens(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		instance string
		allow    []string
		want     resolve.ProjectFailure
		wantHost string
	}{
		{"https on a listed host", "https://gitlab.zzz.example", []string{"gitlab.zzz.example"}, 0, ""},
		{"http on localhost", "http://localhost:8929", []string{"localhost"}, 0, ""},
		{"http on a loopback literal", "http://127.0.0.2", []string{"127.0.0.2"}, 0, ""},
		{"http on the IPv6 loopback", "http://[::1]:8929", []string{"::1"}, 0, ""},
		{"http on an IPv4-mapped loopback", "http://[::ffff:127.0.0.2]", []string{"::ffff:127.0.0.2"}, 0, ""},
		{"http on a listed host", "http://gitlab.zzz.example", []string{"gitlab.zzz.example"}, resolve.ProjectEgressPlainHTTP, "gitlab.zzz.example"},
		{"http on a name that resolves to loopback", "http://zzz.localtest.invalid", []string{"zzz.localtest.invalid"}, resolve.ProjectEgressPlainHTTP, "zzz.localtest.invalid"},
		{"http on a private literal", "http://10.0.0.5", []string{"10.0.0.5"}, resolve.ProjectEgressPlainHTTP, "10.0.0.5"},
		{"http on a host that is not listed", "http://gitlab.zzz.example", []string{"other.zzz.example"}, resolve.ProjectEgressDenied, "gitlab.zzz.example"},
		{"https on a host that is not listed", "https://gitlab.zzz.example", nil, resolve.ProjectEgressDenied, "gitlab.zzz.example"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := storeWithToken(t, "ZZZ_TOKEN", zzzToken)
			pw := &countingPassword{}
			token := projectTokenOf(root, map[string][]string{"ZZZ_TOKEN": tt.allow}, func() *secretSource { return pw.source() }, "ZZZ_TOKEN", tt.instance)

			value, err := token()

			if tt.want == 0 {
				if err != nil || string(value) != zzzToken {
					t.Fatalf("token() = %q, %v, want the token of the store", value, err)
				}

				return
			}
			var got *resolve.ProjectError
			if !errors.As(err, &got) || got.Failure != tt.want || got.Host != tt.wantHost {
				t.Fatalf("token() error = %v, want a ProjectError of failure %v for host %q (%s)", err, tt.want, tt.wantHost, plainWhy)
			}
			if n := pw.asked.Load(); n != 0 {
				t.Errorf("the master password was asked %d times, want 0", n)
			}
			if strings.Contains(string(value), zzzToken) {
				t.Errorf("token() returned %q with the error, want nothing", value)
			}
		})
	}
}
