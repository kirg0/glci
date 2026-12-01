package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	projectInclude = "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
	projectFile    = "zzz_included:\n  script: [echo zzz]\n"
	projectToken   = "Abcdefg1"
	allowLoopback  = "allow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.1]\n"
)

type apiHit struct {
	URI   string
	Token string
}

type gitlabAPI struct {
	*httptest.Server
	mu   sync.Mutex
	seen []apiHit
}

func (g *gitlabAPI) hits(substr string) []apiHit {
	g.mu.Lock()
	defer g.mu.Unlock()

	var out []apiHit
	for _, h := range g.seen {
		if strings.Contains(h.URI, substr) {
			out = append(out, h)
		}
	}

	return out
}

func serveGitLabAPI(t *testing.T, fileStatus int, fileBody string) *gitlabAPI {
	t.Helper()

	g := &gitlabAPI{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.seen = append(g.seen, apiHit{URI: r.RequestURI, Token: r.Header.Get("Private-Token")})
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/personal_access_tokens/self"):
			_, _ = w.Write([]byte(`{"scopes":["read_api"]}`))
		case strings.Contains(r.RequestURI, "/repository/commits/"):
			_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef01234567"}`))
		case strings.Contains(r.RequestURI, "/repository/files/"):
			w.WriteHeader(fileStatus)
			_, _ = w.Write([]byte(fileBody))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(g.Close)

	return g
}

type projectCase struct {
	api    *gitlabAPI
	local  string
	token  bool
	master string
	extra  []string
	ci     string
}

func (c projectCase) run(t *testing.T) (cliRun, map[string]streamedCheck) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the allowlist is read only when git says local.yml is untracked, and the case is obligatory in the Linux job of CI", err)
	}
	t.Setenv("GLCI_MASTER_PASSWORD", c.master)

	config := "gitlab:\n  url: " + c.api.URL + "\n"
	if c.token {
		config += "  token_secret: ZZZ_TOKEN\n"
	}
	config += "secrets:\n  - name: ZZZ_TOKEN\n"
	files := map[string]string{
		".gitlab-ci.yml":    c.ci + treeConfig,
		".glci/config.yml":  config,
		".glci/secrets.enc": string(checkStoreBytes(t, 1, map[string]string{"ZZZ_TOKEN": projectToken})),
	}
	if c.local != "" {
		files[".glci/local.yml"] = c.local
	}
	dir := secretsScratch(t)
	writeTree(t, dir, files)
	gitInit(t, dir)
	gitRun(t, dir, "add", "--", ".gitlab-ci.yml")

	args := append([]string{"check", "-C", dir, "--source", "push", "--ref", "main", "--output", "json", "--skip-checks", egressUnrelatedFailures}, c.extra...)
	got := runCLI(t, args)

	return got, checksByID(t, streamedChecks(t, got.stdout))
}

func eventCodes(t *testing.T, stream string) []string {
	t.Helper()

	var out []string
	for _, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Code string `json:"code"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %q is not JSON: %v", line, err)
		}
		if ev.Event == "error" || ev.Event == "warning" {
			out = append(out, ev.Event+":"+ev.Data.Code)
		}
	}

	return out
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckFetchesAProjectIncludeWithTheTokenOfTheStore(t *testing.T) {
	api := serveGitLabAPI(t, http.StatusOK, projectFile)

	got, byID := projectCase{api: api, local: allowLoopback, token: true, master: checkStoreMaster, ci: projectInclude}.run(t)

	if got.code != 0 {
		t.Errorf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if v := byID["inc.project"].verdict(); v != "pass" {
		t.Errorf("inc.project = %s (%q), want pass", v, byID["inc.project"].Detail)
	}
	if !strings.Contains(byID["pipe.empty"].Detail, "created with 3 jobs") {
		t.Errorf("pipe.empty = %q, want 3 jobs: the included job joins the two of the root file", byID["pipe.empty"].Detail)
	}
	reqs := api.hits("/api/v4/")
	if len(reqs) != 3 {
		t.Fatalf("the server saw %v, want three requests: the scopes, the commit and the file", reqs)
	}
	for _, r := range reqs {
		if r.Token != projectToken {
			t.Errorf("request %s carried Private-Token %q, want the secret of the store", r.URI, r.Token)
		}
	}
	if strings.Contains(got.stdout+got.stderr, projectToken) {
		t.Errorf("the output holds the value of the token")
	}

	_, control := projectCase{api: serveGitLabAPI(t, http.StatusOK, projectFile), local: allowLoopback, token: true, master: checkStoreMaster}.run(t)
	if v := control["inc.project"].verdict(); v != "skip/not_applicable" {
		t.Errorf("control without the include: inc.project = %s, want skip/not_applicable", v)
	}
	if !strings.Contains(control["pipe.empty"].Detail, "created with 2 jobs") {
		t.Errorf("control without the include: pipe.empty = %q, want 2 jobs", control["pipe.empty"].Detail)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckFetchesAProjectIncludeAnonymouslyWithoutATokenSecret(t *testing.T) {
	api := serveGitLabAPI(t, http.StatusOK, projectFile)

	got, byID := projectCase{api: api, ci: projectInclude}.run(t)

	if got.code != 0 {
		t.Errorf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if v := byID["inc.project"].verdict(); v != "pass" {
		t.Errorf("inc.project = %s (%q), want pass", v, byID["inc.project"].Detail)
	}
	reqs := api.hits("/api/v4/")
	if len(reqs) != 2 {
		t.Fatalf("the server saw %v, want the commit and the file only: no token, no scopes request", reqs)
	}
	for _, r := range reqs {
		if r.Token != "" {
			t.Errorf("request %s carried Private-Token %q, want none", r.URI, r.Token)
		}
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckWithAClosedStoreSkipsProjectIncludesAndAsksTheServerNothing(t *testing.T) {
	api := serveGitLabAPI(t, http.StatusOK, projectFile)

	got, byID := projectCase{api: api, local: allowLoopback, token: true, ci: projectInclude, extra: []string{"--non-interactive"}}.run(t)

	if v := byID["inc.project"].verdict(); v != "skip/depends_failed" {
		t.Errorf("inc.project = %s (%q), want skip/depends_failed: sec.store failed", v, byID["inc.project"].Detail)
	}
	if v := byID["sec.store"].verdict(); v != "fail" {
		t.Errorf("sec.store = %s, want fail under --non-interactive without a password", v)
	}
	if got.code != 4 {
		t.Errorf("exit code = %d, want 4: a failed Block check\nstderr: %s", got.code, got.stderr)
	}
	if reqs := api.hits("/api/v4/"); len(reqs) != 0 {
		t.Errorf("the server saw %v, want nothing: the token is not readable", reqs)
	}
	if codes := eventCodes(t, got.stdout); !slices.Contains(codes, "error:inc.skipped") {
		t.Errorf("stream events = %v, want the inc.skipped diagnostic of the unfetched include", codes)
	}
	if want := "secrets store is closed"; !strings.Contains(got.stdout, want) {
		t.Errorf("stream holds no %q", want)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckWithATokenOutsideTheAllowlistFailsWithoutARequest(t *testing.T) {
	api := serveGitLabAPI(t, http.StatusOK, projectFile)

	got, byID := projectCase{api: api, token: true, master: checkStoreMaster, ci: projectInclude}.run(t)

	if v := byID["inc.project"].verdict(); v != "fail" {
		t.Errorf("inc.project = %s (%q), want fail", v, byID["inc.project"].Detail)
	}
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2: the configuration did not resolve\nstderr: %s", got.code, got.stderr)
	}
	if reqs := api.hits("/api/v4/"); len(reqs) != 0 {
		t.Errorf("the server saw %v, want nothing: the host is not in allow_secret_hosts", reqs)
	}
	if want := "list the host under allow_secret_hosts of local.yml"; !strings.Contains(got.stdout, want) {
		t.Errorf("stream holds no %q", want)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckReportsAProjectFileThatAnswers404WithBlock(t *testing.T) {
	api := serveGitLabAPI(t, http.StatusNotFound, `{"message":"404 File Not Found"}`)

	got, byID := projectCase{api: api, local: allowLoopback, token: true, master: checkStoreMaster, ci: projectInclude}.run(t)

	if v := byID["inc.project"].verdict(); v != "fail" || byID["inc.project"].Severity != "block" {
		t.Errorf("inc.project = %s at %q, want fail at block", v, byID["inc.project"].Severity)
	}
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if want := `project \"g/p\" has no file \"ci/a.yml\" at ref \"main\"`; !strings.Contains(got.stdout, want) {
		t.Errorf("stream holds no %q", want)
	}
	if codes := eventCodes(t, got.stdout); !slices.Contains(codes, "error:inc.project") {
		t.Errorf("stream events = %v, want an inc.project error", codes)
	}
}
