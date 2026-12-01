package app_test

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

const componentSHA = "0123456789abcdef0123456789abcdef01234567"

type componentInstance struct {
	*httptest.Server
	mu   sync.Mutex
	uris []string
}

func (c *componentInstance) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.uris)
}

func serveComponentInstance(t *testing.T) *componentInstance {
	t.Helper()

	c := &componentInstance{}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.uris = append(c.uris, r.RequestURI)
		c.mu.Unlock()
		switch {
		case strings.Contains(r.RequestURI, "/repository/commits/"):
			_, _ = w.Write([]byte(`{"id":"` + componentSHA + `"}`))
		case strings.Contains(r.RequestURI, "/repository/files/templates%2Fcomp.yml/raw"):
			_, _ = w.Write([]byte("zzz_from_component:\n  script: [echo zzz]\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(c.Close)

	return c
}

func lintComponent(t *testing.T, api *componentInstance, address string) (app.LintResult, error) {
	t.Helper()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml":   "include:\n  - component: " + address + "\nzzz_root:\n  script: [echo zzz]\n",
		".glci/config.yml": "gitlab:\n  url: " + api.URL + "\n",
	})

	return app.Lint(context.Background(), app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Profile: "default"},
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
		NoGit:         true,
	}, emitter(&recorder{}))
}

func TestLintFetchesAComponentOfTheConfiguredInstance(t *testing.T) {
	t.Parallel()

	api := serveComponentInstance(t)

	res, err := lintComponent(t, api, strings.TrimPrefix(api.URL, "http://")+"/grp/proj/comp@1.0.0")

	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	if _, ok := res.Pipeline.Jobs["zzz_from_component"]; !ok {
		t.Errorf("jobs = %v, want the job of the component among them", res.Pipeline.Order)
	}
	const wantFile = "/api/v4/projects/grp%2Fproj/repository/files/templates%2Fcomp.yml/raw?ref=" + componentSHA
	uris := api.seen()
	if !slices.Contains(uris, wantFile) {
		t.Errorf("the server saw %v, want %s among them", uris, wantFile)
	}
	if want := "/api/v4/projects/grp%2Fproj/repository/commits/1.0.0"; !slices.Contains(uris, want) {
		t.Errorf("the server saw %v, want %s among them: the tag is resolved to a commit first", uris, want)
	}
}

func TestLintRefusesAComponentOfAnotherHostWithoutAskingAnyServer(t *testing.T) {
	t.Parallel()

	api := serveComponentInstance(t)

	res, err := lintComponent(t, api, "other.zzz.example/grp/proj/comp@1.0.0")

	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if !res.Failed() {
		t.Fatal("Lint passed, want a failure")
	}
	var codes []string
	for _, e := range res.Diags.Errs {
		codes = append(codes, e.Code)
	}
	if !slices.Equal(codes, []string{"inc.component"}) {
		t.Errorf("codes = %v, want [inc.component]", codes)
	}
	if uris := api.seen(); len(uris) != 0 {
		t.Errorf("the server saw %v, want no request", uris)
	}
}

func TestLintExpandsTheServerFQDNFromTheConfiguredInstance(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml":    "include:\n  - local: /ci/$CI_SERVER_FQDN.yml\nzzz_root:\n  script: [echo zzz]\n",
		"ci/gitlab.zzz.yml": "zzz_named_by_fqdn:\n  script: [echo zzz]\n",
		"ci/other.zzz.yml":  "zzz_other:\n  script: [echo zzz]\n",
	}
	withURL := func(url string) map[string]string {
		out := maps.Clone(files)
		out[".glci/config.yml"] = "gitlab:\n  url: " + url + "\n"

		return out
	}
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"https on the default port", withURL("https://gitlab.zzz/"), []string{"zzz_named_by_fqdn", "zzz_root"}},
		{"another host", withURL("https://other.zzz"), []string{"zzz_other", "zzz_root"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, err := app.Lint(context.Background(), app.LintOptions{
				File:          ".gitlab-ci.yml",
				Root:          writeRepo(t, tt.files),
				ProfileInput:  app.ProfileInput{Profile: "default"},
				Environ:       runtimeEnviron(nil),
				GitLabVersion: pinnedVersion,
				NoGit:         true,
			}, emitter(&recorder{}))

			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if got := slices.Sorted(maps.Keys(res.Pipeline.Jobs)); !slices.Equal(got, tt.want) {
				t.Errorf("jobs = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLintFetchesAComponentNamedByTheServerFQDNVariable(t *testing.T) {
	t.Parallel()

	api := serveComponentInstance(t)

	res, err := lintComponent(t, api, "$CI_SERVER_FQDN/grp/proj/comp@1.0.0")

	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	if _, ok := res.Pipeline.Jobs["zzz_from_component"]; !ok {
		t.Errorf("jobs = %v, want the job of the component among them", res.Pipeline.Order)
	}
}

func includedJobs(t *testing.T, ci, url, source string, remote bool) map[string]bool {
	t.Helper()

	files := map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": "gitlab:\n  url: " + url + "\n"}
	root := writeRepo(t, files)
	if remote {
		initGitRepo(t, root)
		if out, err := gitIn(t, root, "remote", "add", "origin", "https://gitlab.zzz.example/grp/proj.git"); err != nil {
			t.Fatalf("git remote add: %v\n%s", err, out)
		}
	}
	rec := &recorder{}
	res, err := app.List(context.Background(), app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Profile: "default", Source: source, Ref: "feature"},
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
		NoGit:         !remote,
	}, emitter(rec))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if res.Failed() {
		t.Fatalf("the run failed: %v", res.Diags.Error())
	}
	var payload *events.PipelineResolved
	for _, ev := range rec.got {
		if d, ok := ev.Data.(events.PipelineResolved); ok {
			payload = &d
		}
	}
	if payload == nil {
		t.Fatalf("stream = %v, want a pipeline_resolved", rec.types())
	}
	got := map[string]bool{}
	for _, j := range payload.Jobs {
		got[j.Name] = j.Included
	}

	return got
}

func TestJobRulesSeeTheServerAndProjectURLsOfTheConfiguredInstance(t *testing.T) {
	t.Parallel()

	const (
		url     = "https://gitlab.zzz.example"
		another = "https://other.zzz.example"
	)
	tests := []struct {
		name   string
		source string
		expr   string
		remote bool
	}{
		{"CI_SERVER_URL", "push", "$CI_SERVER_URL == \"" + url + "\"", false},
		{"CI_PROJECT_URL", "push", "$CI_PROJECT_URL == \"" + url + "/grp/proj\"", true},
		{"CI_MERGE_REQUEST_PROJECT_URL", "merge_request_event", "$CI_MERGE_REQUEST_PROJECT_URL == \"" + url + "/grp/proj\"", true},
		{"CI_MERGE_REQUEST_SOURCE_PROJECT_URL", "merge_request_event", "$CI_MERGE_REQUEST_SOURCE_PROJECT_URL == \"" + url + "/grp/proj\"", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.remote {
				if _, err := exec.LookPath("git"); err != nil {
					t.Skipf("git is not on PATH (%v); the project path is read from the remote, and the case is obligatory in the Linux job of CI", err)
				}
			}
			ci := "zzz_job:\n  script: [echo zzz]\n  rules:\n    - if: '" + tt.expr + "'\n"

			if got := includedJobs(t, ci, url, tt.source, tt.remote); !got["zzz_job"] {
				t.Errorf("jobs = %v, want zzz_job included under gitlab.url %s", got, url)
			}
			if got := includedJobs(t, ci, another, tt.source, tt.remote); got["zzz_job"] {
				t.Errorf("jobs = %v, want zzz_job excluded under gitlab.url %s: the control", got, another)
			}
		})
	}
}

func TestJobRulesSeeTheServerURLWithoutTheUserinfoOfGitlabURL(t *testing.T) {
	t.Parallel()

	const (
		written = "https://zzzuser:zzzpass@gitlab.zzz.example/"
		shown   = "https://gitlab.zzz.example"
	)
	ci := "zzz_job:\n  script: [echo zzz]\n  rules:\n    - if: '$CI_SERVER_URL == \"" + shown + "\"'\n" +
		"zzz_leak:\n  script: [echo zzz]\n  rules:\n    - if: '$CI_SERVER_URL =~ /zzzpass/'\n"

	got := includedJobs(t, ci, written, "push", false)

	if !got["zzz_job"] {
		t.Errorf("jobs = %v, want zzz_job included: CI_SERVER_URL is %s", got, shown)
	}
	if got["zzz_leak"] {
		t.Errorf("jobs = %v, want zzz_leak excluded: CI_SERVER_URL holds the password", got)
	}
}
