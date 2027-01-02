package app

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	refUser = "zzz-user"
	refPass = "zzz-pass"
	refTok  = "zzz-tok"
)

func storeWithSecrets(t *testing.T, values map[string]string) string {
	t.Helper()

	root := testfs.TempDir(t)
	v, err := secrets.Create([]byte("zzz-master"), secrets.KDFParams{Time: 1, MemoryKiB: 8, Threads: 1})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for name, value := range values {
		if err := v.Set(name, secrets.Secret{Value: []byte(value)}); err != nil {
			t.Fatalf("Set %s: %v", name, err)
		}
	}
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if err := config.WriteSecretsStore(root, data); err != nil {
		t.Fatalf("WriteSecretsStore: %v", err)
	}

	return root
}

func refWorld(t *testing.T, srv *stratServer, files map[string]string, values map[string]string, allow map[string][]string, source *secretSource) stratWorld {
	t.Helper()

	var local strings.Builder
	local.WriteString("allow_secret_hosts:\n")
	for _, name := range slices.Sorted(maps.Keys(allow)) {
		fmt.Fprintf(&local, "  %s: [%s]\n", name, strings.Join(allow[name], ", "))
	}
	files[".glci/local.yml"] = local.String()

	return newStratWorld(t, srv, storeWithSecrets(t, values), files, source)
}

func refRule(match, strategy, url, token string, headers [][2]string, declared ...string) string {
	var b strings.Builder
	b.WriteString("includes:\n  - match: " + match + "\n    strategy: " + strategy + "\n")
	if url != "" {
		b.WriteString("    url: " + url + "\n")
	}
	if token != "" {
		b.WriteString("    token_secret: " + token + "\n")
	}
	if len(headers) > 0 {
		b.WriteString("    headers:\n")
		for _, h := range headers {
			fmt.Fprintf(&b, "      %s: %q\n", h[0], h[1])
		}
	}
	b.WriteString("secrets:\n")
	for _, name := range declared {
		b.WriteString("  - name: " + name + "\n")
	}

	return b.String()
}

func refValues() map[string]string {
	return map[string]string{"ZZZ_U": refUser, "ZZZ_P": refPass, "ZZZ_T": refTok}
}

func TestStrategySubstitutesSecretReferencesInHeaders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		strategy string
		url      string
		host     string
		job      string
	}{
		{"http", "http", "", "127.0.0.2", "zzz_remote"},
		{"mirror", "mirror", "http://127.0.0.4/mirror/zzz.yml", "127.0.0.4", "zzz_mirror"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveStrat(t, false, nil)
			pw := &countingPassword{}
			headers := [][2]string{
				{"X-Plain", "zzz-literal"},
				{"X-One", "@secret:ZZZ_U"},
				{"X-Basic", "Basic @secret:ZZZ_U:@secret:ZZZ_P"},
			}
			w := refWorld(t, srv, map[string]string{
				".gitlab-ci.yml":   stratRemoteCI(stratRemote),
				".glci/config.yml": refRule(stratRemote, tt.strategy, tt.url, "", headers, "ZZZ_U", "ZZZ_P"),
			}, refValues(), map[string][]string{"ZZZ_U": {tt.host}, "ZZZ_P": {tt.host}}, pw.source())

			res := w.lint(t, false)

			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			hits := srv.hitsOf(tt.host)
			if len(hits) != 1 {
				t.Fatalf("the server saw %v, want one request to %s", srv.requests(), tt.host)
			}
			want := map[string]string{"X-Plain": "zzz-literal", "X-One": refUser, "X-Basic": "Basic " + refUser + ":" + refPass}
			got := map[string]string{}
			for name := range want {
				got[name] = hits[0].Header.Get(name)
			}
			if !cmp.Equal(want, got) {
				t.Errorf("headers = %v, want %v", got, want)
			}
			if !slices.Contains(stratJobs(res), tt.job) {
				t.Errorf("jobs = %v, want %s from the fetched body", stratJobs(res), tt.job)
			}
			if n := pw.asked.Load(); n != 1 {
				t.Errorf("the master password was asked %d times, want 1: one store serves both secrets", n)
			}
		})
	}
}

func TestStrategyDeniesTheFirstSecretOutsideTheAllowlistWithoutARequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		token   string
		headers [][2]string
		allow   map[string][]string
		denied  string
	}{
		{
			name:    "the second secret of a value",
			headers: [][2]string{{"X-A", "@secret:ZZZ_U:@secret:ZZZ_P"}},
			allow:   map[string][]string{"ZZZ_U": {"127.0.0.2"}, "ZZZ_P": {"other.zzz.example"}},
			denied:  "ZZZ_P",
		},
		{
			name:    "a secret of a later header",
			headers: [][2]string{{"X-A", "@secret:ZZZ_U"}, {"X-B", "@secret:ZZZ_P"}},
			allow:   map[string][]string{"ZZZ_U": {"127.0.0.2"}},
			denied:  "ZZZ_P",
		},
		{
			name:    "headers go by name, not by secret",
			headers: [][2]string{{"X-B", "@secret:ZZZ_U"}, {"X-A", "@secret:ZZZ_P"}},
			denied:  "ZZZ_P",
		},
		{
			name:    "token_secret goes before the headers",
			token:   "ZZZ_T",
			headers: [][2]string{{"X-A", "@secret:ZZZ_U"}},
			denied:  "ZZZ_T",
		},
		{
			name:    "the allowed token does not excuse a header",
			token:   "ZZZ_T",
			headers: [][2]string{{"X-A", "@secret:ZZZ_U"}},
			allow:   map[string][]string{"ZZZ_T": {"127.0.0.2"}},
			denied:  "ZZZ_U",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveStrat(t, false, nil)
			pw := &countingPassword{}
			w := refWorld(t, srv, map[string]string{
				".gitlab-ci.yml":   stratRemoteCI(stratRemote),
				".glci/config.yml": refRule(stratRemote, "http", "", tt.token, tt.headers, "ZZZ_U", "ZZZ_P", "ZZZ_T"),
			}, refValues(), tt.allow, pw.source())

			res := w.lint(t, false)

			want := `remote file "` + stratRemote + `" is not fetched: secret "` + tt.denied + `" is not allowed to host "127.0.0.2": list the host under allow_secret_hosts of local.yml`
			if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != want {
				t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), want)
			}
			if n := len(srv.requests()); n != 0 {
				t.Errorf("the server saw %d requests (%v), want 0", n, srv.requests())
			}
			if n := srv.dialer.dials.Load(); n != 0 {
				t.Errorf("the dialer was called %d times, want 0", n)
			}
			if n := pw.asked.Load(); n != 0 {
				t.Errorf("the master password was asked %d times, want 0: every host is checked before the store opens", n)
			}
		})
	}
}

func TestStrategyOneSecretInTokenAndHeaderOpensTheStoreOnce(t *testing.T) {
	t.Parallel()

	srv := serveStrat(t, false, nil)
	pw := &countingPassword{}
	w := refWorld(t, srv, map[string]string{
		".gitlab-ci.yml": stratRemoteCI(stratRemote),
		".glci/config.yml": refRule(stratRemote, "http", "", "ZZZ_U",
			[][2]string{{"X-User", "@secret:ZZZ_U"}}, "ZZZ_U"),
	}, refValues(), map[string][]string{"ZZZ_U": {"127.0.0.2"}}, pw.source())

	res := w.lint(t, false)

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	hits := srv.requests()
	if len(hits) != 1 {
		t.Fatalf("the server saw %v, want one request", hits)
	}
	if got, want := hits[0].Header.Get("Authorization"), "Bearer "+refUser; got != want {
		t.Errorf("Authorization = %q, want %q", got, want)
	}
	if got := hits[0].Header.Get("X-User"); got != refUser {
		t.Errorf("X-User = %q, want %q", got, refUser)
	}
	if n := pw.asked.Load(); n != 1 {
		t.Errorf("the master password was asked %d times, want 1", n)
	}
}

func TestStrategyRefusesASecretValueThatBreaksAHeader(t *testing.T) {
	t.Parallel()

	const marker = "zzz-marker-before"
	tests := []struct {
		name  string
		value string
		ok    bool
	}{
		{"control, a clean value", marker, true},
		{"line feed", marker + "\nX-Evil: 1", false},
		{"carriage return", marker + "\rX-Evil: 1", false},
		{"NUL byte", marker + "\x00tail", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveStrat(t, false, nil)
			w := refWorld(t, srv, map[string]string{
				".gitlab-ci.yml": stratRemoteCI(stratRemote),
				".glci/config.yml": refRule(stratRemote, "http", "", "",
					[][2]string{{"X-Zzz", "v=@secret:ZZZ_U"}}, "ZZZ_U"),
			}, map[string]string{"ZZZ_U": tt.value}, map[string][]string{"ZZZ_U": {"127.0.0.2"}}, (&countingPassword{}).source())

			res := w.lint(t, false)

			if tt.ok {
				if res.Failed() {
					t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
				}
				hits := srv.requests()
				if len(hits) != 1 || hits[0].Header.Get("X-Zzz") != "v="+marker {
					t.Fatalf("requests = %v, want one carrying X-Zzz: v=%s: the marker travels when it is clean", hits, marker)
				}

				return
			}
			want := `remote file "` + stratRemote + `" is not fetched: secret "ZZZ_U" in header "X-Zzz" holds a line break or a NUL byte`
			if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != want {
				t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), want)
			}
			if n := len(srv.requests()); n != 0 {
				t.Errorf("the server saw %d requests (%v), want 0", n, srv.requests())
			}
			everything := res.Diags.Error() + res.Warnings.Error() + fmt.Sprintf("%+v%+v", res.Diags.Errs, res.Warnings.Errs)
			if strings.Contains(everything, marker) || strings.Contains(everything, "X-Evil") {
				t.Errorf("the output holds a piece of the secret value: %s", everything)
			}
		})
	}
}

func TestStrategyClosedStoreSkipsTheIncludeWithAHeaderReference(t *testing.T) {
	t.Parallel()

	srv := serveStrat(t, false, nil)
	closed := &secretSource{password: func(string, *secrets.File) (check.SecretsState, error) {
		return check.SecretsState{StorePresent: true}, nil
	}}
	w := refWorld(t, srv, map[string]string{
		".gitlab-ci.yml": stratRemoteCI(stratRemote),
		".glci/config.yml": refRule(stratRemote, "http", "", "",
			[][2]string{{"X-Zzz", "@secret:ZZZ_U"}}, "ZZZ_U"),
	}, refValues(), map[string][]string{"ZZZ_U": {"127.0.0.2"}}, closed)

	res := w.lint(t, false)

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none: a closed store is a warning", res.Diags.Error())
	}
	want := `remote file "` + stratRemote + `" is not fetched: secrets store is closed; the pipeline is resolved without it`
	if len(res.Warnings.Errs) != 1 || res.Warnings.Errs[0].Code != "inc.skipped" || res.Warnings.Errs[0].Msg != want {
		t.Fatalf("warnings = %v, want one inc.skipped %q", res.Warnings.Error(), want)
	}
	if n := len(srv.requests()); n != 0 {
		t.Errorf("the server saw %d requests (%v), want 0", n, srv.requests())
	}
}

func TestStrategyDoesNotFollowARequestWithASubstitutedSecretToAnotherHost(t *testing.T) {
	t.Parallel()

	redirect := func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "127.0.0.2" {
			http.Redirect(w, r, "http://127.0.0.3/ci/zzz.yml", http.StatusFound)

			return
		}
		stratDefault(w, r)
	}

	t.Run("with a reference the redirect is refused with the chain", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, redirect)
		w := refWorld(t, srv, map[string]string{
			".gitlab-ci.yml": stratRemoteCI(stratRemote),
			".glci/config.yml": refRule(stratRemote, "http", "", "",
				[][2]string{{"X-Zzz", "@secret:ZZZ_U"}}, "ZZZ_U"),
		}, refValues(), map[string][]string{"ZZZ_U": {"127.0.0.2", "127.0.0.3"}}, (&countingPassword{}).source())

		res := w.lint(t, false)

		want := `remote file "` + stratRemote + `" redirects to another origin, and a request carrying credentials does not follow it: http://127.0.0.2 -> http://127.0.0.3`
		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != want {
			t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), want)
		}
		if n := len(srv.hitsOf("127.0.0.2")); n != 1 {
			t.Errorf("the first host saw %d requests, want 1", n)
		}
		if n := len(srv.hitsOf("127.0.0.3")); n != 0 {
			t.Errorf("the second host saw %d requests, want 0: the substituted secret must not follow", n)
		}
	})

	t.Run("control, the same redirect without headers is followed", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, redirect)
		w := newStratWorld(t, srv, "", map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(stratRemote),
			".glci/config.yml": "includes:\n  - match: " + stratRemote + "\n    strategy: http\n",
		}, nil)

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		if n := len(srv.hitsOf("127.0.0.3")); n != 1 {
			t.Errorf("the second host saw %d requests, want 1: the control that the redirect is real", n)
		}
	})
}

func TestStrategyRefusesAHeaderReferenceToASecretAbsentFromTheStore(t *testing.T) {
	t.Parallel()

	srv := serveStrat(t, false, nil)
	w := refWorld(t, srv, map[string]string{
		".gitlab-ci.yml": stratRemoteCI(stratRemote),
		".glci/config.yml": refRule(stratRemote, "http", "", "",
			[][2]string{{"X-Zzz", "@secret:ZZZ_NONE"}}, "ZZZ_NONE"),
	}, refValues(), map[string][]string{"ZZZ_NONE": {"127.0.0.2"}}, (&countingPassword{}).source())

	res := w.lint(t, false)

	want := `remote file "` + stratRemote + `" is not fetched: secret "ZZZ_NONE" cannot be read: secrets.enc holds no "ZZZ_NONE"`
	if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != want {
		t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), want)
	}
	if n := len(srv.requests()); n != 0 {
		t.Errorf("the server saw %d requests (%v), want 0", n, srv.requests())
	}
}
