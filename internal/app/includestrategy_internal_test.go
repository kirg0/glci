package app

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	stratToken  = "zzz-bearer-token"
	stratRoot   = "zzz_root:\n  script: [echo zzz]\n"
	stratRemote = "http://127.0.0.2/ci/zzz.yml"
	stratBody   = "zzz_copy:\n  script: [echo zzz]\n"
)

type stratHit struct {
	Method string
	Host   string
	URI    string
	Header http.Header
}

type stratServer struct {
	*httptest.Server
	dialer *countingDialer
	mu     sync.Mutex
	seen   []stratHit
}

func serveStrat(t *testing.T, secure bool, handler http.HandlerFunc) *stratServer {
	t.Helper()

	s := &stratServer{}
	record := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seen = append(s.seen, stratHit{Method: r.Method, Host: r.Host, URI: r.RequestURI, Header: r.Header.Clone()})
		s.mu.Unlock()
		if handler != nil {
			handler(w, r)

			return
		}
		stratDefault(w, r)
	})
	s.Server = httptest.NewUnstartedServer(record)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	if secure {
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	s.dialer = &countingDialer{to: s.Listener.Addr().String()}

	return s
}

func stratDefault(w http.ResponseWriter, r *http.Request) {
	switch p := r.URL.Path; {
	case strings.HasSuffix(p, "/mirror/zzz.yml"):
		_, _ = w.Write([]byte("zzz_mirror:\n  script: [echo zzz]\n"))
	case strings.HasSuffix(p, "/ci/zzz.yml"):
		_, _ = w.Write([]byte("zzz_remote:\n  script: [echo zzz]\n"))
	case strings.Contains(r.RequestURI, "/repository/commits/"):
		_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef01234567"}`))
	case strings.Contains(r.RequestURI, "/repository/files/"):
		_, _ = w.Write([]byte("zzz_api:\n  script: [echo zzz]\n"))
	default:
		http.NotFound(w, r)
	}
}

func (s *stratServer) requests() []stratHit {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.seen)
}

func (s *stratServer) hitsOf(host string) []stratHit {
	var out []stratHit
	for _, h := range s.requests() {
		if h.Host == host {
			out = append(out, h)
		}
	}

	return out
}

type stratWorld struct {
	root    string
	cache   string
	srv     *stratServer
	session *includeSession
}

func newStratWorld(t *testing.T, srv *stratServer, root string, files map[string]string, source *secretSource) stratWorld {
	t.Helper()

	return newStratWorldWith(t, srv, root, files, source, "allow_local_network: true\n")
}

func newStratWorldWith(t *testing.T, srv *stratServer, root string, files map[string]string, source *secretSource, local string) stratWorld {
	t.Helper()

	skipWithoutRealGit(t)
	files = maps.Clone(files)
	files[".glci/local.yml"] += local
	if root == "" {
		root = testfs.TempDir(t)
	}
	for rel, src := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	nothing := filepath.Join(root, "no-such-gitconfig")
	for _, args := range [][]string{{"init", "--initial-branch=main"}, {"add", "--", ".gitlab-ci.yml"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	w := stratWorld{root: root, cache: filepath.Join(stratScratch(t), "cache"), srv: srv}
	if source != nil {
		w.session = newIncludeSession(source)
		t.Cleanup(w.session.wipe)
	}

	return w
}

func (w stratWorld) options(offline bool) LintOptions {
	return LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          w.root,
		ProfileInput:  ProfileInput{Profile: "default"},
		Environ:       []string{"GLCI_CACHE_DIR=" + w.cache},
		GitLabVersion: gitlabver.LatestKnown().String(),
		Offline:       offline,
		Dialer:        w.srv.dialer,
		session:       w.session,
	}
}

func (w stratWorld) lint(t *testing.T, offline bool) LintResult {
	t.Helper()

	res, err := Lint(context.Background(), w.options(offline), offlineEmitter())
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	return res
}

func (w stratWorld) dump(t *testing.T) DumpResult {
	t.Helper()

	res, err := Dump(context.Background(), DumpOptions{LintOptions: w.options(false), Form: FormMerged}, offlineEmitter())
	if err != nil {
		t.Fatalf("Dump: %v", err)
	}

	return res
}

func (w stratWorld) entries(t *testing.T) []string {
	t.Helper()

	var out []string
	dir := filepath.Join(w.cache, "includes")
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && filepath.Base(filepath.Dir(path)) == "entries" {
			out = append(out, path)
		}

		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("walk %s: %v", dir, err)
	}

	return out
}

// t.TempDir cleanup does not retry ERROR_DIR_NOT_EMPTY, which follows Sync+Rename on Windows (ADR-0269)
func stratScratch(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "glci-strategy-")
	if err != nil {
		t.Fatalf("creating a scratch directory: %v", err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("removing %s: %v", dir, err)

				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	return dir
}

func stratJobs(res LintResult) []string {
	if res.Pipeline == nil {
		return nil
	}
	out := make([]string, 0, len(res.Pipeline.Jobs))
	for name := range res.Pipeline.Jobs {
		out = append(out, name)
	}
	slices.Sort(out)

	return out
}

func stratAge(t *testing.T, raw []byte, at string) []byte {
	t.Helper()

	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("a cache entry is not JSON: %v", err)
	}
	m["fetched_at"] = at
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}

	return out
}

func stratSum(src string) string {
	sum := sha256.Sum256([]byte(src))

	return hex.EncodeToString(sum[:])
}

func stratRemoteCI(addr string) string {
	return "include:\n  - remote: " + addr + "\n" + stratRoot
}

func stratSecretWorld(t *testing.T, srv *stratServer, files map[string]string, allow []string, source *secretSource) stratWorld {
	t.Helper()

	root := storeWithToken(t, "ZZZ_TOKEN", stratToken)
	files[".glci/local.yml"] = "allow_secret_hosts:\n  ZZZ_TOKEN: [" + strings.Join(allow, ", ") + "]\n"

	return newStratWorld(t, srv, root, files, source)
}

func TestStrategyLocalFileAndPinnedReadNeitherTheNetworkNorTheCache(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rule string
		fail string
	}{
		{name: "local_file", rule: "strategy: local_file\n    path: vendor/a.yml\n"},
		{name: "pinned with the right sum", rule: "strategy: pinned\n    file: vendor/a.yml\n    sha256: " + stratSum(stratBody) + "\n"},
		{
			name: "pinned with another sum",
			rule: "strategy: pinned\n    file: vendor/a.yml\n    sha256: \"" + strings.Repeat("0", 64) + "\"\n",
			fail: `pinned copy "vendor/a.yml" of remote file "` + stratRemote + `" has sha256 ` + stratSum(stratBody) + ", config.yml expects " + strings.Repeat("0", 64),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveStrat(t, false, nil)
			w := newStratWorld(t, srv, "", map[string]string{
				".gitlab-ci.yml":   stratRemoteCI(stratRemote),
				"vendor/a.yml":     stratBody,
				".glci/config.yml": "includes:\n  - match: " + stratRemote + "\n    " + tt.rule,
			}, nil)

			res := w.lint(t, false)

			if tt.fail == "" {
				if res.Failed() {
					t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
				}
				if want := []string{"zzz_copy", "zzz_root"}; !cmp.Equal(want, stratJobs(res)) {
					t.Errorf("jobs = %v, want %v", stratJobs(res), want)
				}
			} else if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != tt.fail {
				t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), tt.fail)
			}
			if n := len(srv.requests()); n != 0 {
				t.Errorf("the server saw %d requests (%v), want 0", n, srv.requests())
			}
			if n := srv.dialer.dials.Load(); n != 0 {
				t.Errorf("the dialer was called %d times, want 0", n)
			}
			if got := w.entries(t); len(got) != 0 {
				t.Errorf("the include cache holds %v, want nothing: a local copy is not cached", got)
			}
		})
	}

	t.Run("control, direct fetches and caches", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, nil)
		w := newStratWorld(t, srv, "", map[string]string{".gitlab-ci.yml": stratRemoteCI(stratRemote)}, nil)

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		if n := len(srv.requests()); n != 1 {
			t.Errorf("the server saw %d requests, want 1", n)
		}
		if got := w.entries(t); len(got) == 0 {
			t.Error("the include cache is empty after a direct fetch: the cache checks above prove nothing")
		}
	})
}

func TestStrategyHTTPSendsTheHeadersOfTheRuleAndNoToken(t *testing.T) {
	t.Parallel()

	srv := serveStrat(t, false, nil)
	w := newStratWorld(t, srv, "", map[string]string{
		".gitlab-ci.yml":   stratRemoteCI(stratRemote),
		".glci/config.yml": "includes:\n  - match: " + stratRemote + "\n    strategy: http\n    headers:\n      X-Zzz: zzz-header\n      X-Other: zzz-other\n",
	}, nil)

	res := w.lint(t, false)

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	hits := srv.requests()
	if len(hits) != 1 {
		t.Fatalf("the server saw %v, want one request", hits)
	}
	got := hits[0].Header
	if got.Get("X-Zzz") != "zzz-header" || got.Get("X-Other") != "zzz-other" {
		t.Errorf("headers = %v, want X-Zzz and X-Other of the rule", got)
	}
	if v := got.Get("Authorization"); v != "" {
		t.Errorf("Authorization = %q, want none for a rule without token_secret", v)
	}
	if hits[0].Host != "127.0.0.2" || hits[0].URI != "/ci/zzz.yml" {
		t.Errorf("request = %s %s, want the address of the form", hits[0].Host, hits[0].URI)
	}
}

func TestStrategyHTTPSendsTheTokenAsBearerAndTrustsTheAuthorityOfTheRule(t *testing.T) {
	t.Parallel()

	skipWithoutRealGit(t)
	srv := serveStrat(t, true, nil)
	addr := srv.URL + "/ci/zzz.yml"
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	if _, err := x509.ParseCertificate(srv.Certificate().Raw); err != nil || !strings.Contains(caPEM, "BEGIN CERTIFICATE") {
		t.Fatalf("the fixture authority is not a certificate: %v", err)
	}
	base := ".gitlab-ci.yml"
	rule := "includes:\n  - match: " + addr + "\n    strategy: http\n    token_secret: ZZZ_TOKEN\n    headers:\n      X-Zzz: zzz-header\n"
	secrets := "secrets:\n  - name: ZZZ_TOKEN\n"

	t.Run("with ca_file", func(t *testing.T) {
		t.Parallel()

		pw := &countingPassword{}
		w := stratSecretWorld(t, srv, map[string]string{
			base:               stratRemoteCI(addr),
			"certs/ca.pem":     caPEM,
			".glci/config.yml": rule + "    tls:\n      ca_file: certs/ca.pem\n" + secrets,
		}, []string{"127.0.0.1"}, pw.source())

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		var hit *stratHit
		for _, h := range srv.requests() {
			if h.URI == "/ci/zzz.yml" {
				hit = &h
			}
		}
		if hit == nil {
			t.Fatalf("the server saw %v, want the request of the include", srv.requests())
		}
		if got, want := hit.Header.Get("Authorization"), "Bearer "+stratToken; got != want {
			t.Errorf("Authorization = %q, want %q", got, want)
		}
		if got := hit.Header.Get("X-Zzz"); got != "zzz-header" {
			t.Errorf("X-Zzz = %q, want the header of the rule next to the token", got)
		}
		if n := pw.asked.Load(); n != 1 {
			t.Errorf("the master password was asked %d times, want 1", n)
		}
	})

	t.Run("control, the same rule without ca_file fails the handshake", func(t *testing.T) {
		t.Parallel()

		control := serveStrat(t, true, nil)
		controlAddr := control.URL + "/ci/zzz.yml"
		w := stratSecretWorld(t, control, map[string]string{
			base:               stratRemoteCI(controlAddr),
			".glci/config.yml": strings.Replace(rule, addr, controlAddr, 1) + secrets,
		}, []string{"127.0.0.1"}, (&countingPassword{}).source())

		res := w.lint(t, false)

		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || !strings.Contains(res.Diags.Errs[0].Msg, "failed the TLS handshake") {
			t.Fatalf("diagnostics = %v, want one inc.remote failing the TLS handshake", res.Diags.Error())
		}
		if n := len(control.requests()); n != 0 {
			t.Errorf("the server saw %d requests, want 0: no request survives an unverified certificate", n)
		}
	})
}

func TestStrategyMirrorCachesUnderTheAddressOfTheForm(t *testing.T) {
	t.Parallel()

	srv := serveStrat(t, false, nil)
	const mirrorURL = "http://127.0.0.4/mirror/zzz.yml"
	rule := "includes:\n  - match: " + stratRemote + "\n    strategy: mirror\n    url: " + mirrorURL + "\n    headers:\n      X-Mirror: zzz-mirror\n"
	w := newStratWorld(t, srv, "", map[string]string{
		".gitlab-ci.yml":   stratRemoteCI(stratRemote),
		".glci/config.yml": rule,
	}, nil)

	first := w.lint(t, false)

	if first.Failed() {
		t.Fatalf("first run: diagnostics = %v, want none", first.Diags.Error())
	}
	if want := []string{"zzz_mirror", "zzz_root"}; !cmp.Equal(want, stratJobs(first)) {
		t.Errorf("first run jobs = %v, want %v", stratJobs(first), want)
	}
	if n := len(srv.hitsOf("127.0.0.2")); n != 0 {
		t.Errorf("the address of the form was asked %d times, want 0: the mirror serves it", n)
	}
	mirrored := srv.hitsOf("127.0.0.4")
	if len(mirrored) != 1 || mirrored[0].URI != "/mirror/zzz.yml" || mirrored[0].Header.Get("X-Mirror") != "zzz-mirror" {
		t.Fatalf("mirror requests = %v, want one GET of %s with the header of the rule", mirrored, mirrorURL)
	}

	second := w.lint(t, false)

	if second.Failed() || !cmp.Equal(stratJobs(first), stratJobs(second)) {
		t.Errorf("second run: jobs = %v, diagnostics %v, want the jobs of the first", stratJobs(second), second.Diags.Error())
	}
	if n := len(srv.requests()); n != 1 {
		t.Errorf("the server saw %d requests after the second run, want 1: the cache is keyed by the address of the form", n)
	}

	if err := os.WriteFile(filepath.Join(w.root, ".glci", "config.yml"), []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	direct := w.lint(t, false)

	if direct.Failed() {
		t.Fatalf("run without the rule: diagnostics = %v, want none", direct.Diags.Error())
	}
	if n := len(srv.requests()); n != 1 {
		t.Errorf("the server saw %d requests after dropping the rule within the TTL, want 1: the entry is the same for every route", n)
	}
	if !slices.Contains(stratJobs(direct), "zzz_mirror") {
		t.Errorf("jobs = %v, want zzz_mirror: the body the mirror served", stratJobs(direct))
	}
}

func TestStrategyGitLabAPIAsksAnotherInstanceWithItsOwnToken(t *testing.T) {
	t.Parallel()

	const include = "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n" + stratRoot
	t.Run("the rule names the instance", func(t *testing.T) {
		t.Parallel()

		skipWithoutRealGit(t)
		srv := serveStrat(t, false, nil)
		pw := &countingPassword{}
		w := stratSecretWorld(t, srv, map[string]string{
			".gitlab-ci.yml": include,
			".glci/config.yml": "includes:\n  - match: g/p@main:ci/a.yml\n    strategy: gitlab_api\n    url: http://127.0.0.6\n    token_secret: ZZZ_TOKEN\n" +
				"secrets:\n  - name: ZZZ_TOKEN\n",
		}, []string{"127.0.0.6"}, pw.source())

		first := w.lint(t, false)

		if first.Failed() {
			t.Fatalf("diagnostics = %v, want none", first.Diags.Error())
		}
		if want := []string{"zzz_api", "zzz_root"}; !cmp.Equal(want, stratJobs(first)) {
			t.Errorf("jobs = %v, want %v", stratJobs(first), want)
		}
		hits := srv.hitsOf("127.0.0.6")
		if len(hits) == 0 || len(hits) != len(srv.requests()) {
			t.Fatalf("requests = %v, want every one of them for 127.0.0.6", srv.requests())
		}
		for _, h := range hits {
			if got := h.Header.Get("Private-Token"); got != stratToken {
				t.Errorf("request %s carried Private-Token %q, want the token of the rule", h.URI, got)
			}
		}
		before := len(srv.requests())

		w.lint(t, false)

		if n := len(srv.requests()); n != before {
			t.Errorf("the second run asked %d more requests, want 0: served from the cache", n-before)
		}
	})

	t.Run("control, without the rule and gitlab.url the include is skipped", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, nil)
		w := newStratWorld(t, srv, "", map[string]string{".gitlab-ci.yml": include}, nil)

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		if len(res.Warnings.Errs) != 1 || res.Warnings.Errs[0].Code != "inc.skipped" || !strings.Contains(res.Warnings.Errs[0].Msg, "gitlab.url is not set") {
			t.Errorf("warnings = %v, want one inc.skipped about gitlab.url", res.Warnings.Error())
		}
		if n := len(srv.requests()); n != 0 {
			t.Errorf("the server saw %d requests, want 0", n)
		}
	})
}

func TestStrategyProxyFetchesTheOriginalAddressThroughTheProxy(t *testing.T) {
	t.Parallel()

	const (
		origin = "http://127.0.0.7/ci/zzz.yml"
		proxy  = "http://127.0.0.5:3128"
	)
	rule := "includes:\n  - match: " + origin + "\n    strategy: proxy\n    proxy: " + proxy + "\n"

	t.Run("without a secret", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, nil)
		w := newStratWorld(t, srv, "", map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(origin),
			".glci/config.yml": rule,
		}, nil)

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		hits := srv.requests()
		if len(hits) != 1 {
			t.Fatalf("the proxy saw %v, want one request", hits)
		}
		if hits[0].Method != http.MethodGet || hits[0].URI != origin {
			t.Errorf("request = %s %s, want GET of the absolute address %s: the request went through the proxy", hits[0].Method, hits[0].URI, origin)
		}
		if v := hits[0].Header.Get("Proxy-Authorization"); v != "" {
			t.Errorf("Proxy-Authorization = %q, want none without token_secret", v)
		}
		if n := srv.dialer.dials.Load(); n != 1 {
			t.Errorf("the dialer was called %d times, want 1: the proxy connection goes through it", n)
		}
	})

	t.Run("the secret is the account of the proxy", func(t *testing.T) {
		t.Parallel()

		skipWithoutRealGit(t)
		srv := serveStrat(t, false, nil)
		const credentials = "zzz-user:zzz-pass"
		root := storeWithToken(t, "ZZZ_TOKEN", credentials)
		w := newStratWorld(t, srv, root, map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(origin),
			".glci/config.yml": rule + "    token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
			".glci/local.yml":  "allow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.5]\n",
		}, (&countingPassword{}).source())

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		hits := srv.requests()
		if len(hits) != 1 {
			t.Fatalf("the proxy saw %v, want one request", hits)
		}
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(credentials))
		if got := hits[0].Header.Get("Proxy-Authorization"); got != want {
			t.Errorf("Proxy-Authorization = %q, want %q", got, want)
		}
		if v := hits[0].Header.Get("Authorization"); v != "" {
			t.Errorf("Authorization = %q, want none: the secret is for the proxy, not for the origin", v)
		}
	})
}

func TestStrategyDeniesASecretToAHostOutsideTheAllowlistWithoutARequestOrAPassword(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rule string
		host string
	}{
		{"http", "strategy: http\n    token_secret: ZZZ_TOKEN\n", "127.0.0.2"},
		{"mirror", "strategy: mirror\n    url: http://127.0.0.4/mirror/zzz.yml\n    token_secret: ZZZ_TOKEN\n", "127.0.0.4"},
		{"proxy", "strategy: proxy\n    proxy: http://127.0.0.5:3128\n    token_secret: ZZZ_TOKEN\n", "127.0.0.5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveStrat(t, false, nil)
			pw := &countingPassword{}
			w := stratSecretWorld(t, srv, map[string]string{
				".gitlab-ci.yml":   stratRemoteCI(stratRemote),
				".glci/config.yml": "includes:\n  - match: " + stratRemote + "\n    " + tt.rule + "secrets:\n  - name: ZZZ_TOKEN\n",
			}, []string{"other.zzz.example"}, pw.source())

			res := w.lint(t, false)

			want := `remote file "` + stratRemote + `" is not fetched: secret "ZZZ_TOKEN" is not allowed to host "` + tt.host +
				`": list the host under allow_secret_hosts of local.yml`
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
				t.Errorf("the master password was asked %d times, want 0: the host is checked before the store opens", n)
			}
		})
	}
}

func TestStrategyDoesNotFollowASecretRequestToAnotherHost(t *testing.T) {
	t.Parallel()

	redirect := func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "127.0.0.2" {
			http.Redirect(w, r, "http://127.0.0.3/ci/zzz.yml", http.StatusFound)

			return
		}
		stratDefault(w, r)
	}
	rule := "includes:\n  - match: " + stratRemote + "\n    strategy: http\n"

	t.Run("with a secret the redirect is refused with the chain", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, redirect)
		w := stratSecretWorld(t, srv, map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(stratRemote),
			".glci/config.yml": rule + "    token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
		}, []string{"127.0.0.2", "127.0.0.3"}, (&countingPassword{}).source())

		res := w.lint(t, false)

		want := `remote file "` + stratRemote + `" redirects to another origin, and a request carrying credentials does not follow it: http://127.0.0.2 -> http://127.0.0.3`
		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != want {
			t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), want)
		}
		if n := len(srv.hitsOf("127.0.0.3")); n != 0 {
			t.Errorf("the second host saw %d requests, want 0: the token must not follow", n)
		}
		if n := len(srv.hitsOf("127.0.0.2")); n != 1 {
			t.Errorf("the first host saw %d requests, want 1", n)
		}
	})

	t.Run("control, without a secret the redirect is followed like a remote one", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, redirect)
		w := newStratWorld(t, srv, "", map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(stratRemote),
			".glci/config.yml": rule,
		}, nil)

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		if n := len(srv.hitsOf("127.0.0.3")); n != 1 {
			t.Errorf("the second host saw %d requests, want 1: the control that the redirect is real", n)
		}
		want := `remote file "` + stratRemote + `" redirects to another host: 127.0.0.2 -> 127.0.0.3`
		if len(res.Warnings.Errs) != 1 || res.Warnings.Errs[0].Code != "inc.remote" || res.Warnings.Errs[0].Msg != want {
			t.Errorf("warnings = %v, want one inc.remote %q", res.Warnings.Error(), want)
		}
	})
}

func TestStrategyClosedStoreSkipsTheIncludeWithAWarning(t *testing.T) {
	t.Parallel()

	skipWithoutRealGit(t)
	srv := serveStrat(t, false, nil)
	closed := &secretSource{password: func(string, *secrets.File) (check.SecretsState, error) {
		return check.SecretsState{StorePresent: true}, nil
	}}
	w := stratSecretWorld(t, srv, map[string]string{
		".gitlab-ci.yml": stratRemoteCI(stratRemote),
		".glci/config.yml": "includes:\n  - match: " + stratRemote + "\n    strategy: http\n    token_secret: ZZZ_TOKEN\n" +
			"secrets:\n  - name: ZZZ_TOKEN\n",
	}, []string{"127.0.0.2"}, closed)

	res := w.lint(t, false)

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none: a closed store is a warning", res.Diags.Error())
	}
	want := `remote file "` + stratRemote + `" is not fetched: secrets store is closed; the pipeline is resolved without it`
	if len(res.Warnings.Errs) != 1 || res.Warnings.Errs[0].Code != "inc.skipped" || res.Warnings.Errs[0].Msg != want {
		t.Fatalf("warnings = %v, want one inc.skipped %q", res.Warnings.Error(), want)
	}
	if n := len(srv.requests()); n != 0 {
		t.Errorf("the server saw %d requests, want 0", n)
	}
	if got := stratJobs(res); !cmp.Equal([]string{"zzz_root"}, got) {
		t.Errorf("jobs = %v, want only the job of the file itself", got)
	}
}

func TestStrategyCachedServesWhateverTheAgeAndRefusesAMiss(t *testing.T) {
	t.Parallel()

	rule := "includes:\n  - match: " + stratRemote + "\n    strategy: cached\n"
	t.Run("a miss is refused and nothing is dialed", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, nil)
		w := newStratWorld(t, srv, "", map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(stratRemote),
			".glci/config.yml": rule,
		}, nil)

		res := w.lint(t, false)

		want := `remote file "` + stratRemote + `" has no copy in the include cache, and strategy cached forbids fetching it`
		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != want {
			t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), want)
		}
		if got, hint := res.Diags.Errs[0].Hint, "fetch it once with strategy direct to put it into the cache"; got != hint {
			t.Errorf("hint = %q, want %q", got, hint)
		}
		if n := srv.dialer.dials.Load(); n != 0 || len(srv.requests()) != 0 {
			t.Errorf("dials = %d, requests = %v, want none", n, srv.requests())
		}
	})

	t.Run("a stale copy is served with inc.cache naming the strategy", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, nil)
		w := newStratWorld(t, srv, "", map[string]string{".gitlab-ci.yml": stratRemoteCI(stratRemote)}, nil)
		if res := w.lint(t, false); res.Failed() {
			t.Fatalf("the filling run: diagnostics = %v", res.Diags.Error())
		} else if ResolveReportOf(res).CachedStrategy {
			t.Error("the filling run reports strategy cached, want none: no rule names it")
		}
		entries := w.entries(t)
		if len(entries) != 1 {
			t.Fatalf("the cache holds %v after the fill, want one entry", entries)
		}
		raw, err := os.ReadFile(entries[0])
		if err != nil {
			t.Fatal(err)
		}
		const stale = "2020-01-01T00:00:00Z"
		aged := stratAge(t, raw, stale)
		if err := os.WriteFile(entries[0], aged, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(w.root, ".glci"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w.root, ".glci", "config.yml"), []byte(rule), 0o600); err != nil {
			t.Fatal(err)
		}
		filled := len(srv.requests())

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		if !ResolveReportOf(res).CachedStrategy {
			t.Error("the report of the run does not name strategy cached, want inc.cache applicable")
		}
		want := `remote file "` + stratRemote + `" is served from a stale cache copy fetched at ` + stale + `: strategy cached forbids refreshing it`
		if len(res.Warnings.Errs) != 1 || res.Warnings.Errs[0].Code != "inc.cache" || res.Warnings.Errs[0].Msg != want {
			t.Errorf("warnings = %v, want one inc.cache %q", res.Warnings.Error(), want)
		}
		if n := len(srv.requests()); n != filled {
			t.Errorf("the server saw %d requests after the fill, want none more", n-filled)
		}
		if !slices.Contains(stratJobs(res), "zzz_remote") {
			t.Errorf("jobs = %v, want zzz_remote from the stale copy", stratJobs(res))
		}
	})
}

func TestStrategyEveryNetworkRouteDialsNothingUnderOffline(t *testing.T) {
	t.Parallel()

	srv := serveStrat(t, false, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/ci/h.yml"):
			_, _ = w.Write([]byte("zzz_http:\n  script: [echo zzz]\n"))
		case strings.HasSuffix(r.URL.Path, "/ci/p.yml"):
			_, _ = w.Write([]byte("zzz_proxy:\n  script: [echo zzz]\n"))
		case strings.HasSuffix(r.URL.Path, "/m/t.yml"):
			_, _ = w.Write([]byte("zzz_template:\n  script: [echo zzz]\n"))
		case strings.HasSuffix(r.URL.Path, "/m/c.yml"):
			_, _ = w.Write([]byte("zzz_component:\n  script: [echo zzz]\n"))
		default:
			stratDefault(w, r)
		}
	})
	const (
		httpAddr  = "http://h.zzz.example/ci/h.yml"
		proxyAddr = "http://p.zzz.example/ci/p.yml"
		component = "gitlab.zzz.example/g/c/comp@1.0.0"
	)
	includes := []string{
		"  - remote: " + httpAddr + "\n",
		"  - remote: " + proxyAddr + "\n",
		"  - project: g/p\n    ref: main\n    file: ci/a.yml\n",
		"  - template: Zzz.gitlab-ci.yml\n",
		"  - component: " + component + "\n",
	}
	ci := "include:\n" + strings.Join(includes, "") + stratRoot
	config := "gitlab:\n  url: http://gitlab.zzz.example\n" +
		"includes:\n" +
		"  - match: " + httpAddr + "\n    strategy: http\n    headers:\n      X-Zzz: zzz\n" +
		"  - match: " + proxyAddr + "\n    strategy: proxy\n    proxy: http://127.0.0.5:3128\n" +
		"  - match: g/p@main:ci/a.yml\n    strategy: gitlab_api\n    url: http://127.0.0.6\n" +
		"  - match: Zzz.gitlab-ci.yml\n    strategy: mirror\n    url: http://127.0.0.4/m/t.yml\n" +
		"  - match: " + component + "\n    strategy: mirror\n    url: http://127.0.0.4/m/c.yml\n"
	w := newStratWorld(t, srv, "", map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": config}, nil)

	for _, include := range includes {
		single := newStratWorld(t, srv, "", map[string]string{".gitlab-ci.yml": "include:\n" + include + stratRoot, ".glci/config.yml": config}, nil)

		refused := single.lint(t, true)

		if len(refused.Diags.Errs) != 1 {
			t.Fatalf("diagnostics over %q = %v, want one refusal", include, refused.Diags.Error())
		}
		if e := refused.Diags.Errs[0]; !strings.HasSuffix(e.Msg, "has no copy in the include cache, and --offline forbids fetching it") {
			t.Errorf("diagnostic %s %q, want a refusal of the cache", e.Code, e.Msg)
		}
	}

	if n := srv.dialer.dials.Load(); n != 0 {
		t.Errorf("the dialer was called %d times under --offline, want 0 (SPEC section 24.3)", n)
	}
	if n := len(srv.requests()); n != 0 {
		t.Errorf("the server saw %d requests under --offline, want 0", n)
	}
	online := w.lint(t, false)

	if online.Failed() {
		t.Fatalf("the filling run: diagnostics = %v, want none", online.Diags.Error())
	}
	if n := srv.dialer.dials.Load(); n == 0 {
		t.Fatal("the control run dialed nothing: the refusals above prove nothing")
	}
	want := []string{"zzz_api", "zzz_component", "zzz_http", "zzz_proxy", "zzz_root", "zzz_template"}
	if got := stratJobs(online); !cmp.Equal(want, got) {
		t.Errorf("jobs of the filling run = %v, want %v", got, want)
	}
	filled := srv.dialer.dials.Load()

	again := w.lint(t, true)

	if again.Failed() {
		t.Fatalf("offline over a filled cache: diagnostics = %v, want none", again.Diags.Error())
	}
	if got := stratJobs(again); !cmp.Equal(want, got) {
		t.Errorf("jobs under --offline = %v, want %v", got, want)
	}
	if n := srv.dialer.dials.Load(); n != filled {
		t.Errorf("the dialer was called %d more times under --offline over a filled cache, want 0", n-filled)
	}
}

func TestStrategyDumpPrintsEveryIncludeSkippedAsAComment(t *testing.T) {
	t.Parallel()

	const ci = "include:\n" +
		"  - remote: " + stratRemote + "\n" +
		"  - project: g/p\n    ref: main\n    file: ci/a.yml\n" +
		"  - template: Zzz.gitlab-ci.yml\n" +
		stratRoot
	const config = "includes:\n" +
		"  - match: " + stratRemote + "\n    strategy: skip\n    reason: vendor is down\n" +
		"  - match: Zzz.gitlab-ci.yml\n    strategy: skip\n"
	srv := serveStrat(t, false, nil)
	w := newStratWorld(t, srv, "", map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": config}, nil)

	res := w.dump(t)

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	var comments []string
	var body []string
	for line := range strings.SplitSeq(strings.TrimSuffix(string(res.Document), "\n"), "\n") {
		if strings.HasPrefix(line, "# glci: ") {
			comments = append(comments, line)

			continue
		}
		body = append(body, line)
	}
	wantComments := []string{
		`# glci: remote file "` + stratRemote + `" is not included: skipped by strategy skip: vendor is down`,
		`# glci: project file "g/p@main:ci/a.yml" is not included: gitlab.url is not set`,
		`# glci: template "Zzz.gitlab-ci.yml" is not included: skipped by strategy skip`,
	}
	if diff := cmp.Diff(wantComments, comments); diff != "" {
		t.Errorf("comment lines (-want +got):\n%s", diff)
	}
	if !strings.HasPrefix(string(res.Document), wantComments[0]+"\n") {
		t.Errorf("document begins %q, want the comments before the document", firstLine(res.Document))
	}

	var withComments, without map[string]any
	if _, err := yamlutil.Decode("merged.yml", res.Document, &withComments); err != nil {
		t.Fatalf("the document with comments does not read back: %v", err)
	}
	if _, err := yamlutil.Decode("merged.yml", []byte(strings.Join(body, "\n")+"\n"), &without); err != nil {
		t.Fatalf("the document without comments does not read back: %v", err)
	}
	if diff := cmp.Diff(without, withComments); diff != "" {
		t.Errorf("tree of the document with comments against the one without (-without +with):\n%s", diff)
	}

	again := w.dump(t)
	if string(again.Document) != string(res.Document) {
		t.Errorf("two dumps differ:\n%s\n---\n%s", res.Document, again.Document)
	}

	t.Run("control, nothing skipped prints no comment", func(t *testing.T) {
		t.Parallel()

		quiet := newStratWorld(t, srv, "", map[string]string{".gitlab-ci.yml": stratRoot}, nil)

		got := quiet.dump(t)

		if strings.Contains(string(got.Document), "# glci:") {
			t.Errorf("document = %q, want no glci comment", got.Document)
		}
	})
}

func firstLine(b []byte) string {
	line, _, _ := strings.Cut(string(b), "\n")

	return line
}

func TestStrategyMirrorDoesNotFollowASecretRequestToAnotherHost(t *testing.T) {
	t.Parallel()

	const mirrorURL = "http://127.0.0.4/mirror/zzz.yml"
	redirect := func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "127.0.0.4" {
			http.Redirect(w, r, "http://127.0.0.3/mirror/zzz.yml", http.StatusFound)

			return
		}
		stratDefault(w, r)
	}
	rule := "includes:\n  - match: " + stratRemote + "\n    strategy: mirror\n    url: " + mirrorURL + "\n"

	t.Run("with a secret the redirect is refused with the chain", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, redirect)
		w := stratSecretWorld(t, srv, map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(stratRemote),
			".glci/config.yml": rule + "    token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
		}, []string{"127.0.0.4", "127.0.0.3"}, (&countingPassword{}).source())

		res := w.lint(t, false)

		want := `remote file "` + stratRemote + `" redirects to another origin, and a request carrying credentials does not follow it: http://127.0.0.4 -> http://127.0.0.3`
		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != want {
			t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), want)
		}
		if n := len(srv.hitsOf("127.0.0.3")); n != 0 {
			t.Errorf("the second host saw %d requests, want 0: the token must not follow", n)
		}
		hits := srv.hitsOf("127.0.0.4")
		if len(hits) != 1 || hits[0].Header.Get("Authorization") != "Bearer "+stratToken {
			t.Errorf("the mirror host saw %v, want one request carrying the token", hits)
		}
	})

	t.Run("control, without a secret the redirect is followed", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, redirect)
		w := newStratWorld(t, srv, "", map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(stratRemote),
			".glci/config.yml": rule,
		}, nil)

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		if n := len(srv.hitsOf("127.0.0.3")); n != 1 {
			t.Errorf("the second host saw %d requests, want 1: the control that the redirect is real", n)
		}
		if !slices.Contains(stratJobs(res), "zzz_mirror") {
			t.Errorf("jobs = %v, want zzz_mirror", stratJobs(res))
		}
	})
}

func TestStrategyGitLabAPIServesAComponentFromAnotherInstanceWithItsOwnToken(t *testing.T) {
	t.Parallel()

	const component = "gitlab.zzz.example/g/c/comp@1.0.0"
	srv := serveStrat(t, false, nil)
	w := stratSecretWorld(t, srv, map[string]string{
		".gitlab-ci.yml": "include:\n  - component: " + component + "\n" + stratRoot,
		".glci/config.yml": "gitlab:\n  url: http://gitlab.zzz.example\n" +
			"includes:\n  - match: " + component + "\n    strategy: gitlab_api\n    url: http://127.0.0.6\n    token_secret: ZZZ_TOKEN\n" +
			"secrets:\n  - name: ZZZ_TOKEN\n",
	}, []string{"127.0.0.6"}, (&countingPassword{}).source())

	res := w.lint(t, false)

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	if want := []string{"zzz_api", "zzz_root"}; !cmp.Equal(want, stratJobs(res)) {
		t.Errorf("jobs = %v, want %v", stratJobs(res), want)
	}
	if n := len(srv.hitsOf("gitlab.zzz.example")); n != 0 {
		t.Errorf("gitlab.url saw %d requests, want 0: the rule names another instance", n)
	}
	hits := srv.hitsOf("127.0.0.6")
	if len(hits) == 0 {
		t.Fatalf("the server saw %v, want requests for 127.0.0.6", srv.requests())
	}
	for _, h := range hits {
		if got := h.Header.Get("Private-Token"); got != stratToken {
			t.Errorf("request %s carried Private-Token %q, want the token of the rule", h.URI, got)
		}
	}
}

func TestStrategyProxyCarriesProjectAndTemplateIncludesThroughTheProxy(t *testing.T) {
	t.Parallel()

	t.Run("project", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, nil)
		w := newStratWorld(t, srv, "", map[string]string{
			".gitlab-ci.yml": "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n" + stratRoot,
			".glci/config.yml": "gitlab:\n  url: http://gitlab.zzz.example\n" +
				"includes:\n  - match: g/p@main:ci/a.yml\n    strategy: proxy\n    proxy: http://127.0.0.5:3128\n",
		}, nil)

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		if want := []string{"zzz_api", "zzz_root"}; !cmp.Equal(want, stratJobs(res)) {
			t.Errorf("jobs = %v, want %v", stratJobs(res), want)
		}
		hits := srv.requests()
		if len(hits) == 0 {
			t.Fatal("the proxy saw nothing")
		}
		for _, h := range hits {
			if !strings.HasPrefix(h.URI, "http://gitlab.zzz.example/api/v4/projects/") {
				t.Errorf("request URI = %q, want the absolute address of the instance: the request went through the proxy", h.URI)
			}
		}
	})

	t.Run("template", func(t *testing.T) {
		t.Parallel()

		srv := serveStrat(t, false, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "zzz refused", http.StatusForbidden) })
		w := newStratWorld(t, srv, "", map[string]string{
			".gitlab-ci.yml":   "include:\n  - template: Zzz.gitlab-ci.yml\n" + stratRoot,
			".glci/config.yml": "includes:\n  - match: Zzz.gitlab-ci.yml\n    strategy: proxy\n    proxy: http://127.0.0.5:3128\n",
		}, nil)

		res := w.lint(t, false)

		hits := srv.requests()
		if len(hits) == 0 || hits[0].Method != http.MethodConnect || hits[0].Host != "gitlab.com:443" {
			t.Fatalf("the proxy saw %v, want a CONNECT to gitlab.com:443 first: the template is not fetched direct", hits)
		}
		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.template" {
			t.Errorf("diagnostics = %v, want one inc.template: the proxy refused", res.Diags.Error())
		}
	})
}

func TestStrategyCredentialsStayWithTheOriginTheyWereWrittenFor(t *testing.T) {
	t.Parallel()

	const refusal = " redirects to another origin, and a request carrying credentials does not follow it: "
	to := func(location string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/start.yml") {
				http.Redirect(w, r, location, http.StatusFound)

				return
			}
			stratDefault(w, r)
		}
	}
	secretRule := func(match string) string {
		return "includes:\n  - match: " + match + "\n    strategy: http\n    token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n"
	}

	t.Run("a literal header alone refuses a redirect to another host", func(t *testing.T) {
		t.Parallel()

		const start = "http://127.0.0.2/ci/start.yml"
		srv := serveStrat(t, false, to("http://127.0.0.3/ci/zzz.yml"))
		w := newStratWorld(t, srv, "", map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(start),
			".glci/config.yml": "includes:\n  - match: " + start + "\n    strategy: http\n    headers:\n      X-Zzz: zzz\n",
		}, nil)

		res := w.lint(t, false)

		want := `remote file "` + start + `"` + refusal + "http://127.0.0.2 -> http://127.0.0.3"
		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Code != "inc.remote" || res.Diags.Errs[0].Msg != want {
			t.Fatalf("diagnostics = %v, want one inc.remote %q", res.Diags.Error(), want)
		}
		if n := len(srv.hitsOf("127.0.0.3")); n != 0 {
			t.Errorf("the second host saw %d requests, want 0: the header must not follow", n)
		}
	})

	t.Run("the same host on another port is another origin", func(t *testing.T) {
		t.Parallel()

		const start = "http://127.0.0.2:8080/ci/start.yml"
		srv := serveStrat(t, false, to("http://127.0.0.2:8081/ci/zzz.yml"))
		w := stratSecretWorld(t, srv, map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(start),
			".glci/config.yml": secretRule(start),
		}, []string{"127.0.0.2"}, (&countingPassword{}).source())

		res := w.lint(t, false)

		want := `remote file "` + start + `"` + refusal + "http://127.0.0.2:8080 -> http://127.0.0.2:8081"
		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Msg != want {
			t.Fatalf("diagnostics = %v, want one refusal %q", res.Diags.Error(), want)
		}
		if n := len(srv.hitsOf("127.0.0.2:8081")); n != 0 {
			t.Errorf("the other port saw %d requests, want 0", n)
		}
	})

	t.Run("the same host and port after a downgrade from https to http is another origin", func(t *testing.T) {
		t.Parallel()

		skipWithoutRealGit(t)
		srv := serveStrat(t, true, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/start.yml") {
				http.Redirect(w, r, "http://"+r.Host+"/ci/zzz.yml", http.StatusFound)

				return
			}
			stratDefault(w, r)
		})
		start := srv.URL + "/ci/start.yml"
		caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
		cfg := "includes:\n  - match: " + start + "\n    strategy: http\n    token_secret: ZZZ_TOKEN\n    tls:\n      ca_file: certs/ca.pem\nsecrets:\n  - name: ZZZ_TOKEN\n"
		w := stratSecretWorld(t, srv, map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(start),
			"certs/ca.pem":     caPEM,
			".glci/config.yml": cfg,
		}, []string{"127.0.0.1"}, (&countingPassword{}).source())

		res := w.lint(t, false)

		hostPort := strings.TrimPrefix(srv.URL, "https://")
		want := `remote file "` + start + `"` + refusal + srv.URL + " -> http://" + hostPort
		if len(res.Diags.Errs) != 1 || res.Diags.Errs[0].Msg != want {
			t.Fatalf("diagnostics = %v, want one refusal %q", res.Diags.Error(), want)
		}
		if n := len(srv.requests()); n != 1 {
			t.Errorf("the server saw %d requests, want 1: only the first", n)
		}
	})

	t.Run("a redirect inside one origin is followed and keeps the token", func(t *testing.T) {
		t.Parallel()

		const start = "http://127.0.0.2/ci/start.yml"
		srv := serveStrat(t, false, to("/ci/zzz.yml"))
		w := stratSecretWorld(t, srv, map[string]string{
			".gitlab-ci.yml":   stratRemoteCI(start),
			".glci/config.yml": secretRule(start),
		}, []string{"127.0.0.2"}, (&countingPassword{}).source())

		res := w.lint(t, false)

		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
		}
		hits := srv.hitsOf("127.0.0.2")
		if len(hits) != 2 {
			t.Fatalf("the host saw %v, want the start and the target", hits)
		}
		for _, h := range hits {
			if got := h.Header.Get("Authorization"); got != "Bearer "+stratToken {
				t.Errorf("request %s carried Authorization %q, want the token", h.URI, got)
			}
		}
		if !slices.Contains(stratJobs(res), "zzz_remote") {
			t.Errorf("jobs = %v, want zzz_remote", stratJobs(res))
		}
	})
}

func TestURLOriginKeepsALookalikeHostApart(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		from string
		to   string
		same bool
	}{
		{"control: another case", "the same host", "https://gitlab.corp/a", "https://GitLab.corp/b", true},
		{"capital I with a dot above", "U+0130 lowers to ASCII i, yet Go dials xn--gitlab-qyd.corp", "https://gitlab.corp/a", "https://g\u0130tlab.corp/a", false},
		{"Kelvin sign", "U+212A lowers to ASCII k", "https://k.corp/a", "https://\u212a.corp/a", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			from, err := url.Parse(tt.from)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.from, err)
			}
			to, err := url.Parse(tt.to)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.to, err)
			}
			if got := urlOrigin(from) == urlOrigin(to); got != tt.same {
				t.Errorf("why: %s\na redirect from %q to %q is of one origin = %v, want %v", tt.why, tt.from, tt.to, got, tt.same)
			}
			chain := hops(&http.Request{URL: to, Response: &http.Response{Request: &http.Request{URL: from}}})
			if len(chain) != 2 {
				t.Fatalf("hops = %+v, want 2", chain)
			}
			if got := chain[0].Host == chain[1].Host; got != tt.same {
				t.Errorf("why: %s\nhops of a redirect from %q to %q name one host = %v, want %v", tt.why, tt.from, tt.to, got, tt.same)
			}
		})
	}
}

func TestURLOriginNormalizes(t *testing.T) {
	t.Parallel()

	tests := []struct{ addr, want string }{
		{"http://a.zzz.example/x", "http://a.zzz.example:80"},
		{"HTTP://A.ZZZ.Example:80/x", "http://a.zzz.example:80"},
		{"https://a.zzz.example/x", "https://a.zzz.example:443"},
		{"https://a.zzz.example:443/x", "https://a.zzz.example:443"},
		{"https://a.zzz.example./x", "https://a.zzz.example:443"},
		{"http://a.zzz.example:8080/x", "http://a.zzz.example:8080"},
		{"https://a.zzz.example:80/x", "https://a.zzz.example:80"},
	}
	for _, tt := range tests {
		u, err := url.Parse(tt.addr)
		if err != nil {
			t.Fatalf("Parse(%q): %v", tt.addr, err)
		}
		if got := urlOrigin(u); got != tt.want {
			t.Errorf("urlOrigin(%q) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}
