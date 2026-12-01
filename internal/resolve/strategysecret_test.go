package resolve_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/resolve"
)

func TestStrategySecretFailuresAreReportedUnderTheIDOfTheForm(t *testing.T) {
	t.Parallel()

	forms := []struct {
		name  string
		src   string
		match string
		code  string
		what  string
	}{
		{"remote", stratRemoteSrc, remoteURL, "inc.remote", `remote file "` + remoteURL + `"`},
		{"project", stratProjectSrc, "g/p@main:ci/a.yml", "inc.project", `project file "g/p@main:ci/a.yml"`},
		{"template", stratTemplateSrc, zzzTemplate, "inc.template", `template "` + zzzTemplate + `"`},
		{"component", stratComponentSrc, zzzFQDN + "/g/p/scan@1.0.0", "inc.component", `component "` + zzzFQDN + `/g/p/scan@1.0.0"`},
	}
	failures := []struct {
		name    string
		err     error
		blocks  bool
		suffix  string
		skipWhy string
	}{
		{
			name: "host not allowed", blocks: true,
			err:    &resolve.RemoteError{Failure: resolve.RemoteSecretDenied, Secret: "ZZZ_S", Host: "zzz.example"},
			suffix: ` is not fetched: secret "ZZZ_S" is not allowed to host "zzz.example": list the host under allow_secret_hosts of local.yml`,
		},
		{
			name: "secret over plain http", blocks: true,
			err:    &resolve.RemoteError{Failure: resolve.RemoteSecretPlainHTTP, Secret: "ZZZ_S", Host: "zzz.example"},
			suffix: ` is not fetched: secret "ZZZ_S" is not sent over plain http to host "zzz.example": use https, plain http carries a secret only to localhost or a loopback address`,
		},
		{
			name: "secret unreadable", blocks: true,
			err:    &resolve.RemoteError{Failure: resolve.RemoteSecretUnreadable, Secret: "ZZZ_S", Err: errors.New("zzz cause")},
			suffix: ` is not fetched: secret "ZZZ_S" cannot be read: zzz cause`,
		},
		{
			name: "secret in a header holds a line break", blocks: true,
			err:    &resolve.RemoteError{Failure: resolve.RemoteSecretHeader, Secret: "ZZZ_S", Header: "X-Zzz"},
			suffix: ` is not fetched: secret "ZZZ_S" in header "X-Zzz" holds a line break or a NUL byte`,
		},
		{
			name: "redirect to another host", blocks: true,
			err: &resolve.RemoteError{Failure: resolve.RemoteSecretRedirect, Hops: []resolve.RemoteHop{
				{Scheme: "https", Host: "a.zzz.example"}, {Scheme: "https", Host: "b.zzz.example"},
			}},
			suffix: ` redirects to another origin, and a request carrying credentials does not follow it: https://a.zzz.example -> https://b.zzz.example`,
		},
		{
			name:    "store closed",
			err:     &resolve.RemoteError{Failure: resolve.RemoteStoreClosed},
			suffix:  ` is not fetched: secrets store is closed; the pipeline is resolved without it`,
			skipWhy: "secrets store is closed",
		},
	}
	for _, form := range forms {
		for _, failure := range failures {
			t.Run(form.name+"/"+failure.name, func(t *testing.T) {
				t.Parallel()

				ports := &stratPorts{err: failure.err}
				rule := resolve.IncludeRule{Match: form.match, Strategy: resolve.StrategyMirror}

				res, diags := runWith(t, repo(t, nil), rootFile, form.src, ports.options([]resolve.IncludeRule{rule}))

				want := form.what + failure.suffix
				if failure.blocks {
					if diags.Len() != 1 || diags.Errs[0].Code != form.code || diags.Errs[0].Msg != want {
						t.Fatalf("phase 3 = %v, want one %s %q", messages(diags), form.code, want)
					}
					if len(res.Skipped) != 0 {
						t.Errorf("skipped = %v, want none: a refusal is a Block", res.Skipped)
					}

					return
				}
				if !diags.IsEmpty() {
					t.Fatalf("phase 3 = %v, want no diagnostics: a closed store is a Warn", messages(diags))
				}
				if len(res.Warnings.Errs) != 1 || res.Warnings.Errs[0].Code != "inc.skipped" || res.Warnings.Errs[0].Msg != want {
					t.Fatalf("warnings = %v, want one inc.skipped %q", messages(res.Warnings), want)
				}
				wantSkipped := []resolve.SkippedInclude{{What: form.what, Reason: failure.skipWhy}}
				if diff := cmp.Diff(wantSkipped, res.Skipped); diff != "" {
					t.Errorf("skipped includes (-want +got):\n%s", diff)
				}
				if strings.Contains(res.Warnings.Errs[0].Msg, "--offline") {
					t.Errorf("message %q names --offline", res.Warnings.Errs[0].Msg)
				}
			})
		}
	}
}
