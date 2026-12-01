package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

type templateHit struct {
	URI           string
	Authorization string
	PrivateToken  string
}

type templateServer struct {
	*httptest.Server
	mu   sync.Mutex
	seen []templateHit
}

func (s *templateServer) hits() []templateHit {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]templateHit(nil), s.seen...)
}

func serveTemplates(t *testing.T, handler http.HandlerFunc) *templateServer {
	t.Helper()

	s := &templateServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seen = append(s.seen, templateHit{URI: r.RequestURI, Authorization: r.Header.Get("Authorization"), PrivateToken: r.Header.Get("PRIVATE-TOKEN")})
		s.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(s.Close)

	return s
}

func templateAdapter(s *templateServer) *includeTemplate {
	return newIncludeTemplateAt(quickRemote(), s.URL+"/gitlab-org/gitlab/-/raw/")
}

func templateFailureOf(t *testing.T, err error) *resolve.TemplateError {
	t.Helper()

	failure, ok := errors.AsType[*resolve.TemplateError](err)
	if !ok {
		t.Fatalf("error = %v (%T), want a *resolve.TemplateError", err, err)
	}

	return failure
}

func TestIncludeTemplateAsksTheTagOfTheTargetVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		request resolve.TemplateRequest
		wantURI string
	}{
		{"a minor", resolve.TemplateRequest{Name: "Jobs/Build.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)}, "/gitlab-org/gitlab/-/raw/v18.11.0-ee/lib/gitlab/ci/templates/Jobs/Build.gitlab-ci.yml"},
		{"a patch release", resolve.TemplateRequest{Name: "Jobs/Build.gitlab-ci.yml", Version: gitlabver.New(17, 3, 2)}, "/gitlab-org/gitlab/-/raw/v17.3.2-ee/lib/gitlab/ci/templates/Jobs/Build.gitlab-ci.yml"},
		{"a name without a directory", resolve.TemplateRequest{Name: "Auto-DevOps.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)}, "/gitlab-org/gitlab/-/raw/v18.11.0-ee/lib/gitlab/ci/templates/Auto-DevOps.gitlab-ci.yml"},
		{"a nested directory", resolve.TemplateRequest{Name: "Security/SAST/Zzz.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)}, "/gitlab-org/gitlab/-/raw/v18.11.0-ee/lib/gitlab/ci/templates/Security/SAST/Zzz.gitlab-ci.yml"},
		{"a character that needs escaping", resolve.TemplateRequest{Name: "Jobs/A b?c#d.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)}, "/gitlab-org/gitlab/-/raw/v18.11.0-ee/lib/gitlab/ci/templates/Jobs/A%20b%3Fc%23d.gitlab-ci.yml"},
		{"an encoded slash stays one segment", resolve.TemplateRequest{Name: "Jobs/a%2fb.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)}, "/gitlab-org/gitlab/-/raw/v18.11.0-ee/lib/gitlab/ci/templates/Jobs/a%252fb.gitlab-ci.yml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := serveTemplates(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("zzz_job:\n  script: echo zzz\n"))
			})

			got, err := templateAdapter(s).Get(t.Context(), tt.request)
			body := got.Body

			if err != nil {
				t.Fatalf("Get = %v", err)
			}
			if want := "zzz_job:\n  script: echo zzz\n"; string(body) != want {
				t.Errorf("body = %q, want %q", body, want)
			}
			var uris []string
			for _, h := range s.hits() {
				uris = append(uris, h.URI)
			}
			if diff := cmp.Diff([]string{tt.wantURI}, uris); diff != "" {
				t.Errorf("request URIs (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeTemplateSendsNoCredentials(t *testing.T) {
	t.Parallel()

	s := serveTemplates(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("zzz_job:\n  script: echo zzz\n"))
	})

	if _, err := templateAdapter(s).Get(t.Context(), resolve.TemplateRequest{Name: "Jobs/Build.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)}); err != nil {
		t.Fatalf("Get = %v", err)
	}

	hits := s.hits()
	if len(hits) != 1 {
		t.Fatalf("requests = %v, want one", hits)
	}
	if hits[0].Authorization != "" || hits[0].PrivateToken != "" {
		t.Errorf("request carried Authorization %q and PRIVATE-TOKEN %q, want neither: the source is public", hits[0].Authorization, hits[0].PrivateToken)
	}
}

func TestIncludeTemplateClassifiesAnswersByStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		handler  http.HandlerFunc
		want     resolve.TemplateFailure
		wantHits int
	}{
		{"not found", func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) }, resolve.TemplateMissing, 1},
		{"server error after the retries", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, resolve.TemplateTransport, 3},
		{"forbidden", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }, resolve.TemplateTransport, 1},
		{"a redirect is not followed", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://"+r.Host+"/elsewhere")
			w.WriteHeader(http.StatusFound)
		}, resolve.TemplateTransport, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := serveTemplates(t, tt.handler)

			_, err := templateAdapter(s).Get(t.Context(), resolve.TemplateRequest{Name: "Jobs/Build.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)})

			if err == nil {
				t.Fatal("Get = nil, want a failure")
			}
			if got := templateFailureOf(t, err).Failure; got != tt.want {
				t.Errorf("failure = %d, want %d; error: %v", got, tt.want, err)
			}
			if n := len(s.hits()); n != tt.wantHits {
				t.Errorf("server saw %d requests (%v), want %d", n, s.hits(), tt.wantHits)
			}
		})
	}
}

func TestIncludeTemplateDoesNotFollowARedirect(t *testing.T) {
	t.Parallel()

	target := serveTemplates(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("zzz_job:\n  script: echo zzz\n"))
	})
	origin := serveTemplates(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", target.URL+"/elsewhere.yml")
		w.WriteHeader(http.StatusFound)
	})

	body, err := templateAdapter(origin).Get(t.Context(), resolve.TemplateRequest{Name: "Jobs/Build.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)})

	if err == nil {
		t.Fatalf("Get = %q, want a failure: a redirect is not followed", body.Body)
	}
	if got := templateFailureOf(t, err).Failure; got != resolve.TemplateTransport {
		t.Errorf("failure = %d, want %d (Transport)", got, resolve.TemplateTransport)
	}
	if hits := target.hits(); len(hits) != 0 {
		t.Errorf("the redirect target saw %v, want nothing", hits)
	}
}

func TestIncludeTemplateKeepsTheTransportCause(t *testing.T) {
	t.Parallel()

	s := serveTemplates(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })

	_, err := templateAdapter(s).Get(t.Context(), resolve.TemplateRequest{Name: "Jobs/Build.gitlab-ci.yml", Version: gitlabver.New(18, 11, 0)})

	failure, ok := errors.AsType[*resolve.RemoteError](err)
	if !ok {
		t.Fatalf("error = %v (%T), want a *resolve.RemoteError underneath", err, err)
	}
	if failure.Failure != resolve.RemoteHTTPStatus || failure.Status != http.StatusForbidden {
		t.Errorf("cause = %v status %d, want RemoteHTTPStatus 403", failure.Failure, failure.Status)
	}
	if !strings.Contains(templateFailureOf(t, err).Error(), "could not be fetched") {
		t.Errorf("text = %q, want it to say the template could not be fetched", err)
	}
}

func TestIncludeTemplateDefaultSourceIsTheGitLabRepository(t *testing.T) {
	t.Parallel()

	if got, want := newIncludeTemplate(quickRemote()).base, "https://gitlab.com/gitlab-org/gitlab/-/raw/"; got != want {
		t.Errorf("base = %q, want %q", got, want)
	}
}
