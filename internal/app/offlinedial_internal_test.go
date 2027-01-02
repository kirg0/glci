package app

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

type countingDialer struct {
	to    string
	dials atomic.Int32
}

func (d *countingDialer) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	d.dials.Add(1)

	return (&net.Dialer{}).DialContext(ctx, network, d.to)
}

type countedServer struct {
	*httptest.Server
	dialer *countingDialer
	hits   atomic.Int32
}

func serveCounted(t *testing.T) *countedServer {
	t.Helper()

	s := &countedServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		switch {
		case strings.HasSuffix(r.URL.Path, "/zzz.yml"):
			_, _ = w.Write([]byte("zzz_remote:\n  script: [echo zzz]\n"))
		case strings.Contains(r.RequestURI, "/repository/commits/"):
			_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef01234567"}`))
		case strings.Contains(r.RequestURI, "/repository/files/"):
			_, _ = w.Write([]byte("zzz_fetched:\n  script: [echo zzz]\n"))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(s.Close)
	s.dialer = &countingDialer{to: s.Listener.Addr().String()}

	return s
}

func TestNetDialerUnderOfflineRefusesWithoutDialing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		with func(*countingDialer) check.Dialer
	}{
		{"a given dialer", func(d *countingDialer) check.Dialer { return d }},
		{"the default dialer", func(*countingDialer) check.Dialer { return nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveCounted(t)

			conn, err := netDialer(true, tt.with(srv.dialer)).DialContext(context.Background(), "tcp", srv.Listener.Addr().String())

			if conn != nil {
				_ = conn.Close()
				t.Error("a connection was opened under --offline")
			}
			if !errors.Is(err, check.ErrOffline) {
				t.Errorf("err = %v, want check.ErrOffline", err)
			}
			if n := srv.dialer.dials.Load(); n != 0 {
				t.Errorf("the dialer was called %d times, want 0", n)
			}
		})
	}
}

func TestNetDialerWithoutOfflineDialsThroughTheGivenDialer(t *testing.T) {
	t.Parallel()

	srv := serveCounted(t)

	conn, err := netDialer(false, srv.dialer).DialContext(context.Background(), "tcp", "zzz.example:80")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	_ = conn.Close()

	if n := srv.dialer.dials.Load(); n != 1 {
		t.Errorf("the dialer was called %d times, want 1: the control of the offline cases", n)
	}
}

func TestEveryHTTPPortDialsThroughTheDialerItIsGiven(t *testing.T) {
	t.Parallel()

	ports := []struct {
		name string
		call func(srv *countedServer, d check.Dialer) error
	}{
		{"include http", func(srv *countedServer, d check.Dialer) error {
			_, err := newIncludeHTTP(1<<20, d).fetch(context.Background(), srv.URL+"/ci/zzz.yml", nil)

			return err
		}},
		{"registry, manifest", func(srv *countedServer, d check.Dialer) error {
			_, err := newRegistryHTTP().dialing(d).Manifest(context.Background(), "ghcr.io/zzz/img:1")

			return err
		}},
		{"registry, rate limit", func(srv *countedServer, d check.Dialer) error {
			_, err := newRegistryHTTP().dialing(d).RateLimit(context.Background())

			return err
		}},
		{"gitlab api", func(srv *countedServer, d check.Dialer) error {
			_, err := newGitLabHTTP(d).GetJSON(context.Background(), srv.URL+"/api/v4/application/settings", []byte("zzz"))

			return err
		}},
	}
	for _, p := range ports {
		t.Run(p.name+"/offline", func(t *testing.T) {
			t.Parallel()

			srv := serveCounted(t)

			err := p.call(srv, netDialer(true, srv.dialer))

			if err == nil {
				t.Error("the call succeeded under --offline, want a refusal")
			}
			if n := srv.dialer.dials.Load(); n != 0 {
				t.Errorf("the dialer was called %d times, want 0", n)
			}
			if n := srv.hits.Load(); n != 0 {
				t.Errorf("the server saw %d requests, want 0", n)
			}
		})
		t.Run(p.name+"/control", func(t *testing.T) {
			t.Parallel()

			srv := serveCounted(t)

			_ = p.call(srv, netDialer(false, srv.dialer))

			if n := srv.dialer.dials.Load(); n == 0 {
				t.Error("the dialer was never called without --offline: the port ignores the seam")
			}
		})
	}
}

type dropSink struct {
	mu  sync.Mutex
	got int
}

func (s *dropSink) Emit(events.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got++
}

var offlineIncludeForms = []string{"project", "template", "component", "remote"}

func offlineInclude(srv *countedServer, form string) string {
	switch form {
	case "project":
		return "  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
	case "template":
		return "  - template: Zzz.gitlab-ci.yml\n"
	case "component":
		return "  - component: " + strings.TrimPrefix(srv.URL, "http://") + "/grp/proj/comp@1.0.0\n"
	default:
		return "  - remote: " + srv.URL + "/ci/zzz.yml\n"
	}
}

func offlineRepo(t *testing.T, srv *countedServer, files map[string]string, forms ...string) (string, string) {
	t.Helper()

	if len(forms) == 0 {
		forms = offlineIncludeForms
	}
	root := testfs.TempDir(t)
	block := "include:\n"
	for _, form := range forms {
		block += offlineInclude(srv, form)
	}
	files[".gitlab-ci.yml"] = block + "zzz_root:\n  image: ghcr.io/zzz/img:1\n  script: [echo zzz]\n"
	files[".glci/config.yml"] = "gitlab:\n  url: " + srv.URL + "\n"
	for rel, src := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root, filepath.Join(testfs.TempDir(t), "cache")
}

func offlineOptions(srv *countedServer, root, cacheDir string, offline bool) LintOptions {
	return LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  ProfileInput{Profile: "default"},
		Environ:       []string{"GLCI_CACHE_DIR=" + cacheDir, "HTTPS_PROXY=http://" + srv.Listener.Addr().String()},
		GitLabVersion: gitlabver.LatestKnown().String(),
		NoGit:         !hasGitDir(root),
		Offline:       offline,
		Dialer:        srv.dialer,
	}
}

func offlineEmitter() *events.Emitter {
	return events.NewEmitter(&dropSink{}, func() time.Time { return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC) })
}

func TestOfflineLintOverEveryIncludeFormDialsNothing(t *testing.T) {
	t.Parallel()

	for _, form := range offlineIncludeForms {
		t.Run(form, func(t *testing.T) {
			t.Parallel()

			srv := serveCounted(t)
			root, cacheDir := offlineRepo(t, srv, map[string]string{}, form)

			res, err := Lint(context.Background(), offlineOptions(srv, root, cacheDir, true), offlineEmitter())

			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if res.Diags.Len() != 1 {
				t.Fatalf("diagnostics = %v, want the one refusal of the form with no copy in the cache", res.Diags.Error())
			}
			if e := res.Diags.Errs[0]; !strings.Contains(e.Msg, "--offline forbids fetching it") {
				t.Errorf("diagnostic %s: %q, want a cache refusal only", e.Code, e.Msg)
			}
			if n := srv.dialer.dials.Load(); n != 0 {
				t.Errorf("the dialer was called %d times, want 0 (SPEC section 24.3)", n)
			}
			if n := srv.hits.Load(); n != 0 {
				t.Errorf("the server saw %d requests, want 0", n)
			}
		})
	}
}

func TestOfflineLintControlDialsWithoutOffline(t *testing.T) {
	t.Parallel()

	srv := serveCounted(t)
	root, cacheDir := offlineRepo(t, srv, map[string]string{})

	if _, err := Lint(context.Background(), offlineOptions(srv, root, cacheDir, false), offlineEmitter()); err != nil {
		t.Fatalf("Lint: %v", err)
	}

	if n := srv.dialer.dials.Load(); n == 0 {
		t.Error("the dialer was never called without --offline: the seam does not reach the includes")
	}
	if n := srv.hits.Load(); n == 0 {
		t.Error("the server saw no request without --offline")
	}
}

func TestOfflineCheckOverEveryIncludeFormAndTheRegistryDialsNothing(t *testing.T) {
	t.Parallel()

	srv := serveCounted(t)
	root, cacheDir := offlineRepo(t, srv, map[string]string{})

	res, err := Check(context.Background(), offlineOptions(srv, root, cacheDir, true), CheckFlags{}, nil, offlineEmitter())

	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if len(res.Checks) == 0 {
		t.Fatal("no check ran: the run proves nothing")
	}
	if n := srv.dialer.dials.Load(); n != 0 {
		t.Errorf("the dialer was called %d times, want 0 (SPEC section 24.3)", n)
	}
	if n := srv.hits.Load(); n != 0 {
		t.Errorf("the server saw %d requests, want 0", n)
	}
}

func TestOfflineCheckControlDialsWithoutOffline(t *testing.T) {
	t.Parallel()

	srv := serveCounted(t)
	root, cacheDir := offlineRepo(t, srv, map[string]string{})

	if _, err := Check(context.Background(), offlineOptions(srv, root, cacheDir, false), CheckFlags{}, nil, offlineEmitter()); err != nil {
		t.Fatalf("Check: %v", err)
	}

	if n := srv.dialer.dials.Load(); n == 0 {
		t.Error("the dialer was never called without --offline: the seam does not reach the checks")
	}
}

func TestOfflineInitDoesNotAskTheInstanceForLimits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		offline bool
		reached bool
	}{
		{"offline", true, false},
		{"control, online", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveCounted(t)
			var out, prompt bytes.Buffer
			r := initRun{
				Init: Init{
					Store: SecretStore{Out: &out, Prompt: &prompt},
					Lint:  LintOptions{Offline: tt.offline, Dialer: srv.dialer},
					Ctx:   context.Background(),
				},
				interactive: true,
			}

			r.limits(config.Result{}, "ZZZ_TOKEN", srv.URL, []byte("zzz-token"), false)

			if got := srv.dialer.dials.Load() > 0; got != tt.reached {
				t.Errorf("dialer reached = %t, want %t", got, tt.reached)
			}
			if got := srv.hits.Load() > 0; got != tt.reached {
				t.Errorf("server reached = %t, want %t", got, tt.reached)
			}
		})
	}
}

func TestOfflineProjectIncludeNeitherProbesTheTokenNorOpensTheStore(t *testing.T) {
	t.Parallel()

	skipWithoutRealGit(t)
	tests := []struct {
		name    string
		offline bool
		opened  int32
		probes  int
	}{
		{"offline", true, 0, 0},
		{"control, online", false, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := serveGitLab(t, healthy().handler())
			root := storeWithToken(t, "ZZZ_TOKEN", zzzToken)
			files := map[string]string{
				".gitlab-ci.yml":   "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\nzzz_root:\n  script: [echo zzz]\n",
				".glci/config.yml": "gitlab:\n  url: " + g.URL + "\n  token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
				".glci/local.yml":  "allow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.1]\n",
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
			var opened atomic.Int32
			session := newIncludeSession(&secretSource{password: func(string, *secrets.File) (check.SecretsState, error) {
				opened.Add(1)

				return check.SecretsState{StorePresent: true, Password: []byte("zzz-master")}, nil
			}})
			t.Cleanup(session.wipe)
			opts := LintOptions{
				File: ".gitlab-ci.yml", Root: root, GitLabVersion: "17.11.0", session: session, Offline: tt.offline,
				Environ: []string{"GLCI_CACHE_DIR=" + filepath.Join(testfs.TempDir(t), "cache")},
			}

			res, err := Lint(context.Background(), opts, offlineEmitter())

			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if tt.offline && !res.Failed() {
				t.Error("diagnostics = none, want the refusal of the project file: the cache is empty")
			}
			if n := opened.Load(); n != tt.opened {
				t.Errorf("the store was opened %d times, want %d", n, tt.opened)
			}
			if n := g.count(selfPath); n != tt.probes {
				t.Errorf("the scopes were asked %d times, want %d", n, tt.probes)
			}
			if tt.offline {
				if got := g.uris(); len(got) != 0 {
					t.Errorf("the instance saw %v, want no request", got)
				}
			}
		})
	}
}
