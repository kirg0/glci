package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	zzzCommit  = "0123456789abcdef0123456789abcdef01234567"
	zzzCommit2 = "fedcba9876543210fedcba9876543210fedcba98"
	zzzToken   = "glpat-zzz-token"
	selfPath   = "/api/v4/personal_access_tokens/self"
)

type projectHit struct {
	Method string
	URI    string
	Token  string
}

type gitlabFake struct {
	*httptest.Server
	mu   sync.Mutex
	seen []projectHit
	hits atomic.Int32
}

func (g *gitlabFake) requests() []projectHit {
	g.mu.Lock()
	defer g.mu.Unlock()

	return append([]projectHit(nil), g.seen...)
}

func (g *gitlabFake) uris() []string {
	var out []string
	for _, r := range g.requests() {
		out = append(out, r.URI)
	}

	return out
}

func (g *gitlabFake) count(prefix string) int {
	n := 0
	for _, r := range g.requests() {
		if strings.HasPrefix(r.URI, prefix) {
			n++
		}
	}

	return n
}

func serveGitLab(t *testing.T, handler http.HandlerFunc) *gitlabFake {
	t.Helper()

	g := &gitlabFake{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.hits.Add(1)
		g.mu.Lock()
		g.seen = append(g.seen, projectHit{Method: r.Method, URI: r.RequestURI, Token: r.Header.Get("Private-Token")})
		g.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(g.Close)

	return g
}

func jsonAnswer(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

type gitlabRoutes struct {
	self    func(w http.ResponseWriter)
	commits func(w http.ResponseWriter, ref string)
	files   func(w http.ResponseWriter, file string)
}

func healthy() gitlabRoutes {
	return gitlabRoutes{
		self: func(w http.ResponseWriter) { jsonAnswer(w, http.StatusOK, `{"scopes":["read_api"]}`) },
		commits: func(w http.ResponseWriter, _ string) {
			jsonAnswer(w, http.StatusOK, `{"id":"`+zzzCommit+`"}`)
		},
		files: func(w http.ResponseWriter, file string) {
			_, _ = w.Write([]byte("zzz_job:\n  script: echo " + file + "\n"))
		},
	}
}

func (r gitlabRoutes) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == selfPath:
			r.self(w)
		case strings.Contains(req.RequestURI, "/repository/commits/"):
			_, ref, _ := strings.Cut(req.RequestURI, "/repository/commits/")
			r.commits(w, ref)
		case strings.Contains(req.RequestURI, "/repository/files/"):
			_, rest, _ := strings.Cut(req.RequestURI, "/repository/files/")
			file, _, _ := strings.Cut(rest, "/raw")
			r.files(w, file)
		default:
			http.NotFound(w, req)
		}
	}
}

func tokenOf(value string) func() ([]byte, error) {
	return func() ([]byte, error) { return []byte(value), nil }
}

func projectAdapter(g *gitlabFake, token func() ([]byte, error)) *includeProject {
	return newIncludeProject(quickRemote(), config.GitLab{URL: g.URL + "/"}, token)
}

func failureClass(t *testing.T, err error) resolve.ProjectFailure {
	t.Helper()

	var got *resolve.ProjectError
	if !errors.As(err, &got) {
		t.Fatalf("error = %v (%T), want a *resolve.ProjectError", err, err)
	}

	return got.Failure
}

func TestIncludeProjectAsksTheCommitThenTheFileAtThatCommit(t *testing.T) {
	t.Parallel()

	g := serveGitLab(t, healthy().handler())
	p := projectAdapter(g, tokenOf(zzzToken))

	got, err := p.Get(t.Context(), resolve.ProjectRequest{Project: "group/sub/proj", Ref: "main", File: "ci/a.yml"})

	if err != nil {
		t.Fatalf("Get = %v, want the file", err)
	}
	wantURIs := []string{
		"/api/v4/personal_access_tokens/self",
		"/api/v4/projects/group%2Fsub%2Fproj/repository/commits/main",
		"/api/v4/projects/group%2Fsub%2Fproj/repository/files/ci%2Fa.yml/raw?ref=" + zzzCommit,
	}
	if diff := cmp.Diff(wantURIs, g.uris()); diff != "" {
		t.Errorf("request URIs (-want +got):\n%s", diff)
	}
	for _, r := range g.requests() {
		if r.Method != http.MethodGet || r.Token != zzzToken {
			t.Errorf("request %s %s carried token %q, want a GET with the token", r.Method, r.URI, r.Token)
		}
	}
	if got.SHA != zzzCommit {
		t.Errorf("SHA = %q, want %q", got.SHA, zzzCommit)
	}
	if want := "zzz_job:\n  script: echo ci%2Fa.yml\n"; string(got.Body) != want {
		t.Errorf("body = %q, want %q", got.Body, want)
	}
}

func TestIncludeProjectEscapesAnEmptyAndASlashedRef(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		ref  string
		want string
	}{
		{"no ref asks HEAD", "", "/api/v4/projects/g%2Fp/repository/commits/HEAD"},
		{"a slash in the ref", "feature/zzz", "/api/v4/projects/g%2Fp/repository/commits/feature%2Fzzz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := serveGitLab(t, healthy().handler())

			_, err := projectAdapter(g, nil).Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: tt.ref, File: "a.yml"})

			if err != nil {
				t.Fatalf("Get = %v", err)
			}
			if got := g.uris(); len(got) != 2 || got[0] != tt.want {
				t.Errorf("request URIs = %v, want the commit request %q first", got, tt.want)
			}
		})
	}
}

func TestIncludeProjectSendsTheTokenOnlyWhenOneIsConfigured(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		token     func() ([]byte, error)
		wantToken string
		wantURIs  int
	}{
		{"with a token", tokenOf(zzzToken), zzzToken, 3},
		{"anonymous", nil, "", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := serveGitLab(t, healthy().handler())

			if _, err := projectAdapter(g, tt.token).Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: "a.yml"}); err != nil {
				t.Fatalf("Get = %v", err)
			}

			reqs := g.requests()
			if len(reqs) != tt.wantURIs {
				t.Fatalf("requests = %v, want %d", reqs, tt.wantURIs)
			}
			for _, r := range reqs {
				if r.Token != tt.wantToken {
					t.Errorf("request %s carried Private-Token %q, want %q", r.URI, r.Token, tt.wantToken)
				}
			}
		})
	}
}

func TestIncludeProjectClassifiesAnswersByStatusAndMessage(t *testing.T) {
	t.Parallel()

	const (
		project = `{"message":"404 Project Not Found"}`
		commit  = `{"message":"404 Commit Not Found"}`
		file    = `{"message":"404 File Not Found"}`
		other   = `{"message":"404 zzz Not Found"}`
	)
	tests := []struct {
		name   string
		stage  string
		status int
		body   string
		token  bool
		want   resolve.ProjectFailure
	}{
		{"commits: project not found", "commits", 404, project, true, resolve.ProjectNotFound},
		{"commits: commit not found", "commits", 404, commit, true, resolve.ProjectRefMissing},
		{"commits: file message", "commits", 404, file, true, resolve.ProjectFileMissing},
		{"commits: unknown message", "commits", 404, other, true, resolve.ProjectNotFound},
		{"commits: not JSON", "commits", 404, "zzz", true, resolve.ProjectNotFound},
		{"commits: 401 with a token", "commits", 401, `{"message":"401 Unauthorized"}`, true, resolve.ProjectTokenInvalid},
		{"commits: 403 with a token", "commits", 403, `{"message":"403 Forbidden"}`, true, resolve.ProjectNotFound},
		{"commits: 401 anonymous", "commits", 401, `{"message":"401 Unauthorized"}`, false, resolve.ProjectNotFound},
		{"commits: 403 anonymous", "commits", 403, `{"message":"403 Forbidden"}`, false, resolve.ProjectNotFound},
		{"commits: 404 anonymous", "commits", 404, commit, false, resolve.ProjectRefMissing},
		{"commits: 400", "commits", 400, "zzz", true, resolve.ProjectTransport},
		{"commits: 500", "commits", 500, "zzz", true, resolve.ProjectTransport},
		{"files: project not found", "files", 404, project, true, resolve.ProjectNotFound},
		{"files: commit not found", "files", 404, commit, true, resolve.ProjectRefMissing},
		{"files: file not found", "files", 404, file, true, resolve.ProjectFileMissing},
		{"files: unknown message", "files", 404, other, true, resolve.ProjectFileMissing},
		{"files: not JSON", "files", 404, "zzz", true, resolve.ProjectFileMissing},
		{"files: 401 with a token", "files", 401, `{"message":"401 Unauthorized"}`, true, resolve.ProjectTokenInvalid},
		{"files: 403 with a token", "files", 403, `{"message":"403 Forbidden"}`, true, resolve.ProjectNotFound},
		{"files: 401 anonymous", "files", 401, `{"message":"401 Unauthorized"}`, false, resolve.ProjectNotFound},
		{"files: 403 anonymous", "files", 403, `{"message":"403 Forbidden"}`, false, resolve.ProjectNotFound},
		{"files: 500", "files", 500, "zzz", true, resolve.ProjectTransport},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			routes := healthy()
			answer := func(w http.ResponseWriter) { jsonAnswer(w, tt.status, tt.body) }
			if tt.stage == "commits" {
				routes.commits = func(w http.ResponseWriter, _ string) { answer(w) }
			} else {
				routes.files = func(w http.ResponseWriter, _ string) { answer(w) }
			}
			g := serveGitLab(t, routes.handler())
			var token func() ([]byte, error)
			if tt.token {
				token = tokenOf(zzzToken)
			}

			_, err := projectAdapter(g, token).Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: "a.yml"})

			if got := failureClass(t, err); got != tt.want {
				t.Errorf("failure = %d, want %d (error: %v)", got, tt.want, err)
			}
		})
	}
}

func TestIncludeProjectReadsTheScopesOnceAndOnlyTheRightScopesPass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		self   func(w http.ResponseWriter)
		want   resolve.ProjectFailure
		passes bool
		hits   int
	}{
		{"read_api", func(w http.ResponseWriter) { jsonAnswer(w, 200, `{"scopes":["read_api"]}`) }, 0, true, 1},
		{"api", func(w http.ResponseWriter) { jsonAnswer(w, 200, `{"scopes":["read_user","api"]}`) }, 0, true, 1},
		{"read_repository only", func(w http.ResponseWriter) { jsonAnswer(w, 200, `{"scopes":["read_repository"]}`) }, resolve.ProjectTokenScope, false, 1},
		{"no scopes", func(w http.ResponseWriter) { jsonAnswer(w, 200, `{"scopes":[]}`) }, resolve.ProjectTokenScope, false, 1},
		{"a bare 403", func(w http.ResponseWriter) { jsonAnswer(w, 403, `{"message":"403 Forbidden"}`) }, resolve.ProjectTokenRefused, false, 1},
		{"403 insufficient_scope", func(w http.ResponseWriter) { jsonAnswer(w, 403, `{"error":"insufficient_scope"}`) }, resolve.ProjectTokenScope, false, 1},
		{"401", func(w http.ResponseWriter) { jsonAnswer(w, 401, `{"message":"401 Unauthorized"}`) }, resolve.ProjectTokenInvalid, false, 1},
		{"404 on an instance older than 15.5", func(w http.ResponseWriter) { jsonAnswer(w, 404, `{"error":"404 Not Found"}`) }, 0, true, 1},
		{"not JSON", func(w http.ResponseWriter) { _, _ = w.Write([]byte("zzz")) }, resolve.ProjectTransport, false, 1},
		{"a 500", func(w http.ResponseWriter) { jsonAnswer(w, 500, "zzz") }, resolve.ProjectTransport, false, includeAttempts},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			routes := healthy()
			routes.self = tt.self
			g := serveGitLab(t, routes.handler())
			p := projectAdapter(g, tokenOf(zzzToken))

			var errsGot []error
			for _, file := range []string{"a.yml", "b.yml", "c.yml"} {
				_, err := p.Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: file})
				errsGot = append(errsGot, err)
			}

			for i, err := range errsGot {
				switch {
				case tt.passes && err != nil:
					t.Errorf("file %d: Get = %v, want it to pass", i, err)
				case !tt.passes:
					if got := failureClass(t, err); got != tt.want {
						t.Errorf("file %d: failure = %d, want %d", i, got, tt.want)
					}
				}
			}
			if n := g.count(selfPath); n != tt.hits {
				t.Errorf("the scopes were asked %d times in a run of three files, want %d: one question, retried only as the transport retries", n, tt.hits)
			}
			if !tt.passes && g.count("/api/v4/projects/") != 0 {
				t.Errorf("requests = %v, want no project request after a token failure", g.uris())
			}
		})
	}
}

func TestIncludeProjectAsksTheCommitOncePerProjectAndRef(t *testing.T) {
	t.Parallel()

	routes := healthy()
	routes.commits = func(w http.ResponseWriter, ref string) {
		sha := zzzCommit
		if ref == "other" {
			sha = zzzCommit2
		}
		jsonAnswer(w, http.StatusOK, `{"id":"`+sha+`"}`)
	}
	g := serveGitLab(t, routes.handler())
	p := projectAdapter(g, nil)

	var shas []string
	for _, req := range []resolve.ProjectRequest{
		{Project: "g/p", Ref: "main", File: "a.yml"},
		{Project: "g/p", Ref: "main", File: "b.yml"},
		{Project: "g/p", Ref: "other", File: "a.yml"},
		{Project: "g/q", Ref: "main", File: "a.yml"},
		{Project: "g/p", Ref: "", File: "a.yml"},
		{Project: "g/p", Ref: "HEAD", File: "b.yml"},
	} {
		got, err := p.Get(t.Context(), req)
		if err != nil {
			t.Fatalf("Get(%+v) = %v", req, err)
		}
		shas = append(shas, got.SHA)
	}

	wantCommits := []string{
		"/api/v4/projects/g%2Fp/repository/commits/main",
		"/api/v4/projects/g%2Fp/repository/commits/other",
		"/api/v4/projects/g%2Fq/repository/commits/main",
		"/api/v4/projects/g%2Fp/repository/commits/HEAD",
	}
	var gotCommits []string
	for _, uri := range g.uris() {
		if strings.Contains(uri, "/commits/") {
			gotCommits = append(gotCommits, uri)
		}
	}
	if diff := cmp.Diff(wantCommits, gotCommits); diff != "" {
		t.Errorf("commit requests (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{zzzCommit, zzzCommit, zzzCommit2, zzzCommit, zzzCommit, zzzCommit}, shas); diff != "" {
		t.Errorf("resolved commits (-want +got):\n%s", diff)
	}
}

func TestIncludeProjectDoesNotFollowARedirectAndNeverSendsTheTokenOn(t *testing.T) {
	t.Parallel()

	target := serveGitLab(t, healthy().handler())
	routes := healthy()
	routes.commits = func(w http.ResponseWriter, _ string) {
		w.Header().Set("Location", target.URL+"/api/v4/projects/g%2Fp/repository/commits/main")
		w.WriteHeader(http.StatusFound)
	}
	origin := serveGitLab(t, routes.handler())

	_, err := projectAdapter(origin, tokenOf(zzzToken)).Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: "a.yml"})

	if got := failureClass(t, err); got != resolve.ProjectTransport {
		t.Errorf("failure = %d, want %d (Transport); error: %v", got, resolve.ProjectTransport, err)
	}
	if n := target.hits.Load(); n != 0 {
		t.Errorf("the redirect target saw %d requests (%v), want 0: the token must not leave the host", n, target.requests())
	}
	if n := origin.count("/api/v4/projects/"); n != 1 {
		t.Errorf("the origin saw %d project requests (%v), want 1: a 3xx is not retried", n, origin.uris())
	}
}

func projectConfig(g *gitlabFake, allow map[string][]string) config.Result {
	return config.Result{
		Config: config.Config{GitLab: config.GitLab{URL: g.URL, TokenSecret: "ZZZ_TOKEN"}},
		Local:  config.Local{AllowSecretHosts: allow},
	}
}

type countingPassword struct {
	asked atomic.Int32
}

func (c *countingPassword) source() *secretSource {
	return &secretSource{password: func(string, *secrets.File) (check.SecretsState, error) {
		c.asked.Add(1)

		return check.SecretsState{StorePresent: true, Password: []byte("zzz-master")}, nil
	}}
}

func storeWithToken(t *testing.T, name, value string) string {
	t.Helper()

	root := testfs.TempDir(t)
	v, err := secrets.Create([]byte("zzz-master"), secrets.KDFParams{Time: 1, MemoryKiB: 8, Threads: 1})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := v.Set(name, secrets.Secret{Value: []byte(value)}); err != nil {
		t.Fatalf("Set: %v", err)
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

func TestIncludeProjectDeniesAHostOutsideTheAllowlistBeforeAnyRequestOrPassword(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		allow map[string][]string
	}{
		{"no allowlist", nil},
		{"another host", map[string][]string{"ZZZ_TOKEN": {"gitlab.zzz.example"}}},
		{"another secret", map[string][]string{"ZZZ_OTHER": {"127.0.0.1"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := serveGitLab(t, healthy().handler())
			root := storeWithToken(t, "ZZZ_TOKEN", zzzToken)
			pw := &countingPassword{}
			p := projectAdapter(g, projectToken(root, projectConfig(g, tt.allow), pw.source()))

			_, err := p.Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: "a.yml"})

			var got *resolve.ProjectError
			if !errors.As(err, &got) || got.Failure != resolve.ProjectEgressDenied {
				t.Fatalf("error = %v, want an EgressDenied ProjectError", err)
			}
			if got.Host != "127.0.0.1" {
				t.Errorf("Host = %q, want 127.0.0.1", got.Host)
			}
			if n := g.hits.Load(); n != 0 {
				t.Errorf("the server saw %d requests (%v), want 0", n, g.uris())
			}
			if n := pw.asked.Load(); n != 0 {
				t.Errorf("the master password was asked %d times, want 0: a token that may not leave needs no store", n)
			}
		})
	}
}

func TestIncludeProjectReadsTheTokenFromTheStoreOnceForAllowedHost(t *testing.T) {
	t.Parallel()

	g := serveGitLab(t, healthy().handler())
	root := storeWithToken(t, "ZZZ_TOKEN", zzzToken)
	pw := &countingPassword{}
	allow := map[string][]string{"ZZZ_TOKEN": {"127.0.0.1"}}
	p := projectAdapter(g, projectToken(root, projectConfig(g, allow), pw.source()))

	for _, file := range []string{"a.yml", "b.yml"} {
		if _, err := p.Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: file}); err != nil {
			t.Fatalf("Get(%s) = %v", file, err)
		}
	}

	if n := pw.asked.Load(); n != 1 {
		t.Errorf("the master password was asked %d times, want 1", n)
	}
	for _, r := range g.requests() {
		if r.Token != zzzToken {
			t.Errorf("request %s carried Private-Token %q, want the token of the store", r.URI, r.Token)
		}
	}
	if len(g.requests()) == 0 {
		t.Fatalf("the server saw no request, so the token header was never checked")
	}
}

func TestIncludeProjectReportsAMissingSecretAsUnreadable(t *testing.T) {
	t.Parallel()

	g := serveGitLab(t, healthy().handler())
	root := storeWithToken(t, "ZZZ_OTHER", zzzToken)
	allow := map[string][]string{"ZZZ_TOKEN": {"127.0.0.1"}}
	p := projectAdapter(g, projectToken(root, projectConfig(g, allow), (&countingPassword{}).source()))

	_, err := p.Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: "a.yml"})

	var got *resolve.ProjectError
	if !errors.As(err, &got) || got.Failure != resolve.ProjectTokenUnreadable {
		t.Fatalf("error = %v, want a TokenUnreadable ProjectError", err)
	}
	if !strings.Contains(err.Error(), `holds no "ZZZ_TOKEN"`) {
		t.Errorf("error = %q, want it to name the missing secret", err)
	}
	if n := g.hits.Load(); n != 0 {
		t.Errorf("the server saw %d requests, want 0", n)
	}
}

func TestIncludeProjectIsAbsentWithoutAGitLabURL(t *testing.T) {
	t.Parallel()

	for _, url := range []string{"", "  "} {
		got := newIncludeProject(quickRemote(), config.GitLab{URL: url}, nil)

		if got != nil {
			t.Errorf("newIncludeProject(url %q) = %v, want nil so that include:project stays inc.skipped", url, got)
		}
		if port := got.port(); port != nil {
			t.Errorf("port of a nil adapter = %v, want a nil interface, not a typed nil", port)
		}
	}
}
