package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
)

const (
	projectTokenValue = "Abcdefg1"
	projectCI         = "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n    \nzzz_root:\n  script: [echo zzz]\n"
)

type projectInstance struct {
	*httptest.Server
	mu    sync.Mutex
	paths []string
	token []string
}

func (p *projectInstance) seen() ([]string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]string(nil), p.paths...), append([]string(nil), p.token...)
}

func serveProjectInstance(t *testing.T) *projectInstance {
	t.Helper()

	p := &projectInstance{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.paths = append(p.paths, r.RequestURI)
		p.token = append(p.token, r.Header.Get("Private-Token"))
		p.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/personal_access_tokens/self"):
			_, _ = w.Write([]byte(`{"scopes":["api"]}`))
		case strings.Contains(r.RequestURI, "/repository/commits/"):
			_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef01234567"}`))
		case strings.Contains(r.RequestURI, "/repository/files/"):
			_, _ = w.Write([]byte("zzz_included:\n  script: [echo zzz]\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.Close)

	return p
}

type promptCounter struct {
	mu       sync.Mutex
	password string
	asked    int
}

func (c *promptCounter) IsTerminal() bool { return true }

func (c *promptCounter) ReadPassword(string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked++

	return []byte(c.password), nil
}

func (c *promptCounter) prompts() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.asked
}

func TestCheckAsksTheMasterPasswordOnceForTheProjectTokenAndTheChecks(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the allowlist is read only when git says local.yml is untracked, and the case is obligatory in the Linux job of CI", err)
	}

	tests := []struct {
		name      string
		password  string
		wantPass  bool
		wantToken string
		wantReqs  int
	}{
		{"the store opens", ssMaster, true, projectTokenValue, 3},
		{"the store stays closed", "", false, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			api := serveProjectInstance(t)
			root := ssScratch(t)
			files := map[string]string{
				".gitlab-ci.yml":   projectCI,
				".glci/config.yml": "gitlab:\n  url: " + api.URL + "\n  token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
				".glci/local.yml":  "allow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.1]\n",
			}
			for name, body := range files {
				path := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_TOKEN", value: projectTokenValue})
			initGitRepo(t, root)
			if out, err := gitIn(t, root, "add", "--", ".gitlab-ci.yml"); err != nil {
				t.Fatalf("git add: %v\n%s", err, out)
			}
			term := &promptCounter{password: tt.password}
			opts := app.LintOptions{
				File:          ".gitlab-ci.yml",
				Root:          root,
				ProfileInput:  app.ProfileInput{Source: "push", Ref: "main", Protected: true},
				Environ:       runtimeEnviron(nil),
				GitLabVersion: pinnedVersion,
			}

			res, err := app.Check(context.Background(), opts, app.CheckFlags{Prompt: true}, term, emitter(&recorder{}))

			if err != nil {
				t.Fatalf("Check = %v", err)
			}
			if n := term.prompts(); n != 1 {
				t.Errorf("the master password was prompted for %d times, want 1: phase 3 and the checks share one store", n)
			}
			var got check.Outcome
			for _, o := range res.Checks {
				if o.Spec.ID == check.IncProject {
					got = o
				}
			}
			if got.Spec.ID != check.IncProject {
				t.Fatalf("no outcome for inc.project among %d", len(res.Checks))
			}
			if pass := got.Result.Status == check.StatusPass; pass != tt.wantPass {
				t.Errorf("inc.project = %v (%q), want pass %t", got.Result.Status, got.Result.Detail, tt.wantPass)
			}
			paths, tokens := api.seen()
			if len(paths) != tt.wantReqs {
				t.Fatalf("the server saw %v, want %d requests", paths, tt.wantReqs)
			}
			for i, token := range tokens {
				if token != tt.wantToken {
					t.Errorf("request %s carried Private-Token %q, want %q", paths[i], token, tt.wantToken)
				}
			}
		})
	}
}
