package app

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/exec/docker/registryauth"
	"github.com/kirg0/glci/internal/testfs"
)

func TestParseImageRef(t *testing.T) {
	t.Parallel()

	tests := []struct {
		image string
		want  imageRef
	}{
		{"alpine", imageRef{"registry-1.docker.io", "library/alpine", "latest"}},
		{"alpine:3", imageRef{"registry-1.docker.io", "library/alpine", "3"}},
		{"ns/img", imageRef{"registry-1.docker.io", "ns/img", "latest"}},
		{"docker.io/library/alpine:3", imageRef{"registry-1.docker.io", "library/alpine", "3"}},
		{"docker.io/alpine", imageRef{"registry-1.docker.io", "library/alpine", "latest"}},
		{"index.docker.io/ns/img:2", imageRef{"registry-1.docker.io", "ns/img", "2"}},
		{"DOCKER.IO/ns/img", imageRef{"registry-1.docker.io", "ns/img", "latest"}},
		{"ghcr.io/org/repo:1", imageRef{"ghcr.io", "org/repo", "1"}},
		{"GHCR.IO/org/repo", imageRef{"ghcr.io", "org/repo", "latest"}},
		{"localhost:5000/img", imageRef{"localhost:5000", "img", "latest"}},
		{"host.example:5000/ns/img:tag", imageRef{"host.example:5000", "ns/img", "tag"}},
		{"localhost/img:1", imageRef{"localhost", "img", "1"}},
		{"alpine@sha256:abc", imageRef{"registry-1.docker.io", "library/alpine", "sha256:abc"}},
		{"ghcr.io/org/repo:1@sha256:abc", imageRef{"ghcr.io", "org/repo", "sha256:abc"}},
		{"host.example:5000/img@sha256:abc", imageRef{"host.example:5000", "img", "sha256:abc"}},
	}
	for _, tt := range tests {
		t.Run(tt.image, func(t *testing.T) {
			t.Parallel()

			got, err := parseImageRef(tt.image)
			if err != nil {
				t.Fatalf("parseImageRef(%q) error = %v", tt.image, err)
			}
			if got != tt.want {
				t.Errorf("parseImageRef(%q) = %+v, want %+v", tt.image, got, tt.want)
			}
		})
	}

	if _, err := parseImageRef("ghcr.io/"); err == nil {
		t.Error("parseImageRef(\"ghcr.io/\") error = nil, want a refusal: no repository")
	}
}

func TestParseChallenge(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		header string
		scheme string
		params map[string]string
	}{
		{"bearer", `Bearer realm="https://auth.example/token",service="reg.example",scope="repository:a/b:pull"`, "bearer",
			map[string]string{"realm": "https://auth.example/token", "service": "reg.example", "scope": "repository:a/b:pull"}},
		{"basic", `Basic realm="Registry"`, "basic", map[string]string{"realm": "Registry"}},
		{"upper case and spaces", `BEARER  Realm="https://auth.example/token" , Service=reg.example`, "bearer",
			map[string]string{"realm": "https://auth.example/token", "service": "reg.example"}},
		{"comma inside a quoted value", `Bearer realm="https://auth.example/token",scope="repository:a/b:pull,push"`, "bearer",
			map[string]string{"realm": "https://auth.example/token", "scope": "repository:a/b:pull,push"}},
		{"unterminated quote", `Bearer realm="https://auth.example/token`, "bearer", map[string]string{"realm": "https://auth.example/token"}},
		{"no parameters", `Negotiate`, "negotiate", map[string]string{}},
		{"empty", ``, "", map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := parseChallenge(tt.header)
			if got.scheme != tt.scheme {
				t.Errorf("scheme = %q, want %q", got.scheme, tt.scheme)
			}
			if diff := cmp.Diff(tt.params, got.params); diff != "" {
				t.Errorf("params (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRateLimitValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		header string
		want   int
		ok     bool
	}{
		{"100;w=21600", 100, true},
		{"76", 76, true},
		{" 5 ;w=60", 5, true},
		{"0;w=60", 0, true},
		{"", 0, false},
		{"-1;w=60", 0, false},
		{"many;w=60", 0, false},
		{";w=60", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.header, func(t *testing.T) {
			t.Parallel()

			got, ok := rateLimitValue(tt.header)
			if got != tt.want && tt.ok || ok != tt.ok {
				t.Errorf("rateLimitValue(%q) = (%d, %v), want (%d, %v)", tt.header, got, ok, tt.want, tt.ok)
			}
		})
	}
}

type seenRequest struct {
	method string
	host   string
	path   string
	query  url.Values
	auth   string
	accept string
	form   url.Values
}

type registryServer struct {
	*httptest.Server

	mu   sync.Mutex
	seen []seenRequest
}

func newRegistryServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, s *registryServer)) *registryServer {
	t.Helper()

	s := &registryServer{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := seenRequest{
			method: r.Method,
			host:   r.Host,
			path:   r.URL.Path,
			query:  r.URL.Query(),
			auth:   r.Header.Get("Authorization"),
			accept: r.Header.Get("Accept"),
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			req.form = r.PostForm
		}
		s.mu.Lock()
		s.seen = append(s.seen, req)
		s.mu.Unlock()
		handler(w, r, s)
	}))
	t.Cleanup(s.Close)

	return s
}

func (s *registryServer) requests() []seenRequest {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]seenRequest(nil), s.seen...)
}

func (s *registryServer) host() string { return s.Listener.Addr().String() }

func (s *registryServer) image(repoAndTag string) string { return s.host() + "/" + repoAndTag }

type rewriteHosts struct {
	base   http.RoundTripper
	target string
}

func (rw rewriteHosts) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "registry-1.docker.io" && r.URL.Host != "auth.docker.io" {
		return rw.base.RoundTrip(r)
	}
	c := r.Clone(r.Context())
	c.Host = r.URL.Host
	c.URL.Host = rw.target

	return rw.base.RoundTrip(c)
}

func (s *registryServer) adapter(t *testing.T, config string) *registryHTTP {
	t.Helper()

	file := filepath.Join(testfs.TempDir(t), "config.json")
	if config != "" {
		if err := os.WriteFile(file, []byte(config), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}
	client := s.Client()
	client.Transport = rewriteHosts{base: client.Transport, target: s.host()}

	return &registryHTTP{client: client, auth: registryauth.Resolver{ConfigPath: file}, creds: map[string]registryCreds{}}
}

func basicConfig(host, user, password string) string {
	return `{"auths":{"` + host + `":{"auth":"` + base64.StdEncoding.EncodeToString([]byte(user+":"+password)) + `"}}}`
}

func challengeBearer(s *registryServer) string {
	return `Bearer realm="` + s.URL + `/token",service="zzz-service"`
}

func writeToken(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

func TestManifestStatuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		want   check.RegistryManifest
	}{
		{"ok", http.StatusOK, check.ManifestExists},
		{"no content", http.StatusNoContent, check.ManifestExists},
		{"not found", http.StatusNotFound, check.ManifestNotFound},
		{"forbidden", http.StatusForbidden, check.ManifestDenied},
		{"unauthorized without a scheme", http.StatusUnauthorized, check.ManifestDenied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) { w.WriteHeader(tt.status) })
			got, err := srv.adapter(t, "").Manifest(context.Background(), srv.image("zzz/img:1"))
			if err != nil || got != tt.want {
				t.Fatalf("Manifest = (%v, %v), want (%v, nil)", got, err, tt.want)
			}
			reqs := srv.requests()
			if len(reqs) != 1 || reqs[0].method != http.MethodHead || reqs[0].path != "/v2/zzz/img/manifests/1" {
				t.Fatalf("requests = %+v, want one HEAD of /v2/zzz/img/manifests/1", reqs)
			}
			if !strings.Contains(reqs[0].accept, "application/vnd.oci.image.index.v1+json") || !strings.Contains(reqs[0].accept, "application/vnd.docker.distribution.manifest.v2+json") {
				t.Errorf("Accept = %q, want the manifest media types of OCI and Docker", reqs[0].accept)
			}
			if reqs[0].auth != "" {
				t.Errorf("Authorization = %q on the first request, want none", reqs[0].auth)
			}
		})
	}
}

func TestManifestServerError(t *testing.T) {
	t.Parallel()

	srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) { w.WriteHeader(http.StatusBadGateway) })
	got, err := srv.adapter(t, "").Manifest(context.Background(), srv.image("zzz/img:1"))
	if err == nil || !strings.Contains(err.Error(), "502 Bad Gateway") {
		t.Errorf("Manifest = (%v, %v), want an error naming 502 Bad Gateway", got, err)
	}
}

func TestManifestBearerAnonymous(t *testing.T) {
	t.Parallel()

	srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
		switch {
		case r.URL.Path == "/token":
			writeToken(w, `{"token":"zzz-token"}`)
		case r.Header.Get("Authorization") == "Bearer zzz-token":
			w.WriteHeader(http.StatusOK)
		default:
			w.Header().Set("WWW-Authenticate", challengeBearer(s))
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	got, err := srv.adapter(t, "").Manifest(context.Background(), srv.image("zzz/img:1"))
	if err != nil || got != check.ManifestExists {
		t.Fatalf("Manifest = (%v, %v), want (exists, nil)", got, err)
	}
	reqs := srv.requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %+v, want HEAD, token GET, HEAD again", reqs)
	}
	token := reqs[1]
	if token.method != http.MethodGet || token.path != "/token" || token.auth != "" {
		t.Errorf("token request = %+v, want an anonymous GET of /token", token)
	}
	if token.query.Get("service") != "zzz-service" || token.query.Get("scope") != "repository:zzz/img:pull" {
		t.Errorf("token query = %v, want service zzz-service and scope repository:zzz/img:pull", token.query)
	}
	if reqs[2].method != http.MethodHead || reqs[2].auth != "Bearer zzz-token" {
		t.Errorf("retry = %+v, want a HEAD with the bearer token", reqs[2])
	}
}

func TestManifestBearerRefusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		token int
		retry int
	}{
		{"token endpoint refuses", http.StatusUnauthorized, 0},
		{"token endpoint forbids", http.StatusForbidden, 0},
		{"retry refused", http.StatusOK, http.StatusUnauthorized},
		{"retry forbidden", http.StatusOK, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
				switch {
				case r.URL.Path == "/token" && tt.token != http.StatusOK:
					w.WriteHeader(tt.token)
				case r.URL.Path == "/token":
					writeToken(w, `{"token":"zzz-token"}`)
				case r.Header.Get("Authorization") != "":
					w.WriteHeader(tt.retry)
				default:
					w.Header().Set("WWW-Authenticate", challengeBearer(s))
					w.WriteHeader(http.StatusUnauthorized)
				}
			})
			got, err := srv.adapter(t, "").Manifest(context.Background(), srv.image("zzz/img:1"))
			if err != nil || got != check.ManifestDenied {
				t.Errorf("Manifest = (%v, %v), want (denied, nil)", got, err)
			}
		})
	}
}

func TestManifestBasic(t *testing.T) {
	t.Parallel()

	handler := func(w http.ResponseWriter, r *http.Request, _ *registryServer) {
		if r.Header.Get("Authorization") == "Basic "+base64.StdEncoding.EncodeToString([]byte("zzz-user:zzz-pw")) {
			w.WriteHeader(http.StatusOK)

			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="zzz"`)
		w.WriteHeader(http.StatusUnauthorized)
	}

	t.Run("with static credentials", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, handler)
		got, err := srv.adapter(t, basicConfig(srv.host(), "zzz-user", "zzz-pw")).Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestExists {
			t.Errorf("Manifest = (%v, %v), want (exists, nil)", got, err)
		}
	})
	t.Run("without credentials", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, handler)
		got, err := srv.adapter(t, "").Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestDenied {
			t.Errorf("Manifest = (%v, %v), want (denied, nil)", got, err)
		}
		if n := len(srv.requests()); n != 1 {
			t.Errorf("%d requests, want 1: a Basic challenge without credentials ends the exchange", n)
		}
	})
	t.Run("wrong credentials", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, handler)
		got, err := srv.adapter(t, basicConfig(srv.host(), "zzz-user", "zzz-other")).Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestDenied {
			t.Errorf("Manifest = (%v, %v), want (denied, nil)", got, err)
		}
	})
}

func TestManifestHelperCredentialsAreNotUsed(t *testing.T) {
	t.Parallel()

	config := `{"credHelpers":{"HOST":"zzzhelper"}}`
	t.Run("anonymous access works", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) { w.WriteHeader(http.StatusOK) })
		got, err := srv.adapter(t, strings.Replace(config, "HOST", srv.host(), 1)).Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestExists {
			t.Errorf("Manifest = (%v, %v), want (exists, nil)", got, err)
		}
	})
	t.Run("a refusal stays unverified", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) {
			w.WriteHeader(http.StatusUnauthorized)
		})
		got, err := srv.adapter(t, strings.Replace(config, "HOST", srv.host(), 1)).Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestUnverified {
			t.Errorf("Manifest = (%v, %v), want (unverified, nil)", got, err)
		}
		for _, r := range srv.requests() {
			if r.auth != "" {
				t.Errorf("request %+v carries Authorization, want none: the helper holds the credentials", r)
			}
		}
	})
	t.Run("a token refusal stays unverified", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
			if r.URL.Path == "/token" {
				w.WriteHeader(http.StatusUnauthorized)

				return
			}
			w.Header().Set("WWW-Authenticate", challengeBearer(s))
			w.WriteHeader(http.StatusUnauthorized)
		})
		got, err := srv.adapter(t, strings.Replace(config, "HOST", srv.host(), 1)).Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestUnverified {
			t.Errorf("Manifest = (%v, %v), want (unverified, nil)", got, err)
		}
	})
}

func TestTokenExchange(t *testing.T) {
	t.Parallel()

	t.Run("basic credentials go to the token endpoint", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
			switch {
			case r.URL.Path == "/token":
				writeToken(w, `{"access_token":"zzz-access"}`)
			case r.Header.Get("Authorization") == "Bearer zzz-access":
				w.WriteHeader(http.StatusOK)
			default:
				w.Header().Set("WWW-Authenticate", challengeBearer(s))
				w.WriteHeader(http.StatusUnauthorized)
			}
		})
		got, err := srv.adapter(t, basicConfig(srv.host(), "zzz-user", "zzz-pw")).Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestExists {
			t.Fatalf("Manifest = (%v, %v), want (exists, nil)", got, err)
		}
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("zzz-user:zzz-pw"))
		if auth := srv.requests()[1].auth; auth != want {
			t.Errorf("token request Authorization = %q, want %q", auth, want)
		}
	})
	t.Run("registry token needs no endpoint", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
			switch {
			case r.Header.Get("Authorization") == "Bearer zzz-static":
				w.WriteHeader(http.StatusOK)
			default:
				w.Header().Set("WWW-Authenticate", challengeBearer(s))
				w.WriteHeader(http.StatusUnauthorized)
			}
		})
		config := `{"auths":{"` + srv.host() + `":{"registrytoken":"zzz-static"}}}`
		got, err := srv.adapter(t, config).Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestExists {
			t.Fatalf("Manifest = (%v, %v), want (exists, nil)", got, err)
		}
		for _, r := range srv.requests() {
			if r.path == "/token" {
				t.Errorf("the token endpoint was asked: %+v", r)
			}
		}
	})
	t.Run("identity token is refreshed by POST", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
			switch {
			case r.URL.Path == "/token":
				writeToken(w, `{"token":"zzz-fresh"}`)
			case r.Header.Get("Authorization") == "Bearer zzz-fresh":
				w.WriteHeader(http.StatusOK)
			default:
				w.Header().Set("WWW-Authenticate", challengeBearer(s))
				w.WriteHeader(http.StatusUnauthorized)
			}
		})
		config := `{"auths":{"` + srv.host() + `":{"identitytoken":"zzz-identity"}}}`
		got, err := srv.adapter(t, config).Manifest(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got != check.ManifestExists {
			t.Fatalf("Manifest = (%v, %v), want (exists, nil)", got, err)
		}
		post := srv.requests()[1]
		want := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {"zzz-identity"},
			"client_id":     {"glci"},
			"service":       {"zzz-service"},
			"scope":         {"repository:zzz/img:pull"},
		}
		if post.method != http.MethodPost || post.auth != "" {
			t.Errorf("token request = %+v, want a POST without Authorization", post)
		}
		if diff := cmp.Diff(want, post.form); diff != "" {
			t.Errorf("token form (-want +got):\n%s", diff)
		}
	})
	t.Run("challenge scope wins", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
			switch {
			case r.URL.Path == "/token":
				writeToken(w, `{"token":"zzz-token"}`)
			case r.Header.Get("Authorization") != "":
				w.WriteHeader(http.StatusOK)
			default:
				w.Header().Set("WWW-Authenticate", challengeBearer(s)+`,scope="repository:zzz/other:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
			}
		})
		if _, err := srv.adapter(t, "").Manifest(context.Background(), srv.image("zzz/img:1")); err != nil {
			t.Fatalf("Manifest error = %v", err)
		}
		if scope := srv.requests()[1].query.Get("scope"); scope != "repository:zzz/other:pull" {
			t.Errorf("token scope = %q, want the one of the challenge", scope)
		}
	})
}

func TestTokenEndpointProblems(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		realm   func(s *registryServer) string
		token   func(w http.ResponseWriter)
		wantErr string
	}{
		{"plain http realm", func(s *registryServer) string { return strings.Replace(s.URL, "https://", "http://", 1) + "/token" }, nil, "names no https token endpoint"},
		{"no realm", func(*registryServer) string { return "" }, nil, "names no https token endpoint"},
		{"server error", nil, func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }, "500 Internal Server Error"},
		{"not JSON", nil, func(w http.ResponseWriter) { writeToken(w, `zzz not json`) }, "answered no JSON object"},
		{"no token", nil, func(w http.ResponseWriter) { writeToken(w, `{"expires_in":60}`) }, "answered no token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
				if r.URL.Path == "/token" {
					tt.token(w)

					return
				}
				realm := s.URL + "/token"
				if tt.realm != nil {
					realm = tt.realm(s)
				}
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+realm+`"`)
				w.WriteHeader(http.StatusUnauthorized)
			})
			config := basicConfig(srv.host(), "zzz-user", "zzz-secret-pw")
			_, err := srv.adapter(t, config).Manifest(context.Background(), srv.image("zzz/img:1"))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Manifest error = %v, want it to hold %q", err, tt.wantErr)
			}
			for _, secret := range []string{"zzz-secret-pw", "zzz-user", base64.StdEncoding.EncodeToString([]byte("zzz-user:zzz-secret-pw"))} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q leaks %q", err, secret)
				}
			}
		})
	}
}

func TestLoginStates(t *testing.T) {
	t.Parallel()

	t.Run("anonymous asks nothing", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) { w.WriteHeader(http.StatusOK) })
		got, err := srv.adapter(t, "").Login(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got.State != check.LoginAnonymous || len(got.Warnings) != 0 {
			t.Errorf("Login = (%+v, %v), want anonymous", got, err)
		}
		if n := len(srv.requests()); n != 0 {
			t.Errorf("%d requests, want none for anonymous access", n)
		}
	})
	t.Run("helper asks nothing", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) { w.WriteHeader(http.StatusOK) })
		config := `{"credHelpers":{"` + srv.host() + `":"zzzhelper"}}`
		got, err := srv.adapter(t, config).Login(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got.State != check.LoginHelper || got.Helper != "docker-credential-zzzhelper" {
			t.Errorf("Login = (%+v, %v), want the helper docker-credential-zzzhelper", got, err)
		}
		if n := len(srv.requests()); n != 0 {
			t.Errorf("%d requests, want none: the helper holds the credentials", n)
		}
	})
	t.Run("unreadable config warns", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) { w.WriteHeader(http.StatusOK) })
		got, err := srv.adapter(t, `{"auths":`).Login(context.Background(), srv.image("zzz/img:1"))
		if err != nil || got.State != check.LoginAnonymous || len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "are not used") {
			t.Errorf("Login = (%+v, %v), want anonymous with one warning", got, err)
		}
	})
	t.Run("traversal in the config is an error", func(t *testing.T) {
		t.Parallel()

		srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) { w.WriteHeader(http.StatusOK) })
		_, err := srv.adapter(t, `{"credsStore":"../evil"}`).Login(context.Background(), srv.image("zzz/img:1"))
		if !errors.Is(err, registryauth.ErrPathTraversal) {
			t.Errorf("Login error = %v, want ErrPathTraversal", err)
		}
	})
}

func TestLoginWithStaticCredentials(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		bearer bool
		want   check.LoginState
	}{
		{"accepted", http.StatusOK, false, check.LoginAccepted},
		{"unauthorized", http.StatusUnauthorized, false, check.LoginDenied},
		{"forbidden", http.StatusForbidden, false, check.LoginDenied},
		{"token refused", http.StatusUnauthorized, true, check.LoginDenied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, s *registryServer) {
				switch {
				case r.URL.Path == "/token":
					w.WriteHeader(http.StatusUnauthorized)
				case tt.bearer:
					w.Header().Set("WWW-Authenticate", challengeBearer(s))
					w.WriteHeader(http.StatusUnauthorized)
				case r.Header.Get("Authorization") == "":
					w.Header().Set("WWW-Authenticate", `Basic realm="zzz"`)
					w.WriteHeader(http.StatusUnauthorized)
				default:
					w.WriteHeader(tt.status)
				}
			})
			got, err := srv.adapter(t, basicConfig(srv.host(), "zzz-user", "zzz-pw")).Login(context.Background(), srv.image("zzz/img:1"))
			if err != nil || got.State != tt.want {
				t.Fatalf("Login = (%+v, %v), want state %v", got, err, tt.want)
			}
			for _, r := range srv.requests() {
				if r.path != "/token" && r.path != "/v2/" {
					t.Errorf("request to %q, want only /v2/ and the token endpoint", r.path)
				}
			}
		})
	}
}

func TestLoginServerError(t *testing.T) {
	t.Parallel()

	srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	got, err := srv.adapter(t, basicConfig(srv.host(), "zzz-user", "zzz-secret-pw")).Login(context.Background(), srv.image("zzz/img:1"))
	if err == nil || !strings.Contains(err.Error(), "503 Service Unavailable") {
		t.Fatalf("Login = (%+v, %v), want an error naming 503", got, err)
	}
	if strings.Contains(err.Error(), "zzz-secret-pw") {
		t.Errorf("error %q leaks the password", err)
	}
}

func TestRateLimitHeaders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		limit   string
		remain  string
		want    check.RateLimit
		wantErr bool
	}{
		{"window suffix", http.StatusOK, "100;w=21600", "76;w=21600", check.RateLimit{Known: true, Limit: 100, Remaining: 76}, false},
		{"bare numbers", http.StatusOK, "200", "0", check.RateLimit{Known: true, Limit: 200, Remaining: 0}, false},
		{"exhausted answer still reports", http.StatusTooManyRequests, "100;w=21600", "0;w=21600", check.RateLimit{Known: true, Limit: 100, Remaining: 0}, false},
		{"no headers", http.StatusOK, "", "", check.RateLimit{}, false},
		{"unreadable headers", http.StatusOK, "many", "few", check.RateLimit{}, false},
		{"only one header", http.StatusOK, "100;w=60", "", check.RateLimit{}, false},
		{"no headers on an error", http.StatusInternalServerError, "", "", check.RateLimit{}, true},
		{"no headers on 429", http.StatusTooManyRequests, "", "", check.RateLimit{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, _ *registryServer) {
				if r.URL.Path == "/token" {
					writeToken(w, `{"token":"zzz-token"}`)

					return
				}
				if tt.limit != "" {
					w.Header().Set("ratelimit-limit", tt.limit)
				}
				if tt.remain != "" {
					w.Header().Set("ratelimit-remaining", tt.remain)
				}
				w.WriteHeader(tt.status)
			})
			got, err := srv.adapter(t, "").RateLimit(context.Background())
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("RateLimit = (%+v, %v), want (%+v, error %v)", got, err, tt.want, tt.wantErr)
			}
			reqs := srv.requests()
			if len(reqs) != 2 {
				t.Fatalf("requests = %+v, want a token GET and a HEAD", reqs)
			}
			token, head := reqs[0], reqs[1]
			if token.host != "auth.docker.io" || token.path != "/token" ||
				token.query.Get("service") != "registry.docker.io" || token.query.Get("scope") != "repository:ratelimitpreview/test:pull" {
				t.Errorf("token request = %+v, want auth.docker.io/token for service registry.docker.io and the ratelimitpreview scope", token)
			}
			if head.method != http.MethodHead || head.host != "registry-1.docker.io" || head.path != "/v2/ratelimitpreview/test/manifests/latest" || head.auth != "Bearer zzz-token" {
				t.Errorf("probe = %+v, want a bearer HEAD of registry-1.docker.io/v2/ratelimitpreview/test/manifests/latest", head)
			}
		})
	}
}

func TestRateLimitTokenRefused(t *testing.T) {
	t.Parallel()

	srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err := srv.adapter(t, "").RateLimit(context.Background())
	if !errors.Is(err, errTokenDenied) {
		t.Errorf("RateLimit error = %v, want errTokenDenied", err)
	}
	if n := len(srv.requests()); n != 1 {
		t.Errorf("%d requests, want 1: no probe without a token", n)
	}
}

func TestRateLimitUsesStaticDockerHubCredentials(t *testing.T) {
	t.Parallel()

	srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, _ *registryServer) {
		if r.URL.Path == "/token" {
			writeToken(w, `{"token":"zzz-token"}`)

			return
		}
		w.Header().Set("ratelimit-limit", "5000;w=86400")
		w.Header().Set("ratelimit-remaining", "4999;w=86400")
	})
	got, err := srv.adapter(t, basicConfig("docker.io", "zzz-user", "zzz-pw")).RateLimit(context.Background())
	if err != nil || got != (check.RateLimit{Known: true, Limit: 5000, Remaining: 4999}) {
		t.Fatalf("RateLimit = (%+v, %v), want 4999 of 5000", got, err)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("zzz-user:zzz-pw"))
	if auth := srv.requests()[0].auth; auth != want {
		t.Errorf("token request Authorization = %q, want %q: a logged-in client has its own limit", auth, want)
	}
}

func TestRegistryAdapterRefusesPlainHTTP(t *testing.T) {
	t.Parallel()

	var hits int
	var mu sync.Mutex
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(plain.Close)

	reg := &registryHTTP{client: &http.Client{}, creds: map[string]registryCreds{}, auth: registryauth.Resolver{ConfigPath: filepath.Join(testfs.TempDir(t), "config.json")}}
	got, err := reg.Manifest(context.Background(), plain.Listener.Addr().String()+"/zzz/img:1")
	if err == nil {
		t.Errorf("Manifest over an HTTPS URL to a plain HTTP server = (%v, nil), want a transport error", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 0 {
		t.Errorf("the plain HTTP server was served %d requests, want 0", hits)
	}
}

type plainServer struct {
	*httptest.Server

	mu   sync.Mutex
	seen []string
}

func newPlainServer(t *testing.T) *plainServer {
	t.Helper()

	p := &plainServer{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.seen = append(p.seen, r.Method+" "+r.URL.Path+" auth="+r.Header.Get("Authorization"))
		p.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(p.Close)

	return p
}

func (p *plainServer) requests() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]string(nil), p.seen...)
}

func (s *registryServer) productionAdapter(t *testing.T, config string) *registryHTTP {
	t.Helper()

	reg := s.adapter(t, config)
	reg.client.CheckRedirect = newRegistryHTTP().client.CheckRedirect

	return reg
}

func TestRegistryRefusesARedirectToPlainHTTP(t *testing.T) {
	t.Parallel()

	const password = "zzz-secret-pw"
	basicOK := "Basic " + base64.StdEncoding.EncodeToString([]byte("zzz-user:"+password))

	tests := []struct {
		name    string
		handler func(plain *plainServer) func(w http.ResponseWriter, r *http.Request, s *registryServer)
		config  bool
	}{
		{"anonymous manifest", func(p *plainServer) func(http.ResponseWriter, *http.Request, *registryServer) {
			return func(w http.ResponseWriter, r *http.Request, _ *registryServer) {
				http.Redirect(w, r, p.URL+r.URL.Path, http.StatusTemporaryRedirect)
			}
		}, false},
		{"manifest after Basic credentials", func(p *plainServer) func(http.ResponseWriter, *http.Request, *registryServer) {
			return func(w http.ResponseWriter, r *http.Request, _ *registryServer) {
				if r.Header.Get("Authorization") == basicOK {
					http.Redirect(w, r, p.URL+r.URL.Path, http.StatusFound)

					return
				}
				w.Header().Set("WWW-Authenticate", `Basic realm="zzz"`)
				w.WriteHeader(http.StatusUnauthorized)
			}
		}, true},
		{"token request", func(p *plainServer) func(http.ResponseWriter, *http.Request, *registryServer) {
			return func(w http.ResponseWriter, r *http.Request, s *registryServer) {
				if r.URL.Path == "/token" {
					http.Redirect(w, r, p.URL+"/token", http.StatusTemporaryRedirect)

					return
				}
				w.Header().Set("WWW-Authenticate", challengeBearer(s))
				w.WriteHeader(http.StatusUnauthorized)
			}
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			plain := newPlainServer(t)
			srv := newRegistryServer(t, tt.handler(plain))
			config := ""
			if tt.config {
				config = basicConfig(srv.host(), "zzz-user", password)
			}

			got, err := srv.productionAdapter(t, config).Manifest(context.Background(), srv.image("zzz/img:1"))
			if err == nil {
				t.Fatalf("Manifest = (%v, nil), want an error: the redirect leaves HTTPS", got)
			}
			if seen := plain.requests(); len(seen) != 0 {
				t.Errorf("the plain HTTP server got %q, want no request", seen)
			}
			for _, secret := range []string{password, "zzz-user", strings.TrimPrefix(basicOK, "Basic ")} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q leaks %q", err, secret)
				}
			}
		})
	}
}

func TestRegistryHTTPSRedirectIsFollowed(t *testing.T) {
	t.Parallel()

	srv := newRegistryServer(t, func(w http.ResponseWriter, r *http.Request, _ *registryServer) {
		if r.URL.Path == "/v2/zzz/img/manifests/1" {
			http.Redirect(w, r, "/v2/zzz/moved/manifests/1", http.StatusTemporaryRedirect)

			return
		}
		w.WriteHeader(http.StatusOK)
	})
	got, err := srv.productionAdapter(t, "").Manifest(context.Background(), srv.image("zzz/img:1"))
	if err != nil || got != check.ManifestExists {
		t.Errorf("Manifest = (%v, %v), want (exists, nil): a redirect inside HTTPS is fine", got, err)
	}
}

func TestRegistryRefusesAPlainHTTPRealmWithoutSendingCredentials(t *testing.T) {
	t.Parallel()

	const password = "zzz-secret-pw"
	realm := newPlainServer(t)
	srv := newRegistryServer(t, func(w http.ResponseWriter, _ *http.Request, _ *registryServer) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+realm.URL+`/token",service="zzz-service"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err := srv.productionAdapter(t, basicConfig(srv.host(), "zzz-user", password)).Manifest(context.Background(), srv.image("zzz/img:1"))
	if err == nil || !strings.Contains(err.Error(), "names no https token endpoint") {
		t.Fatalf("Manifest error = %v, want a refusal of the realm", err)
	}
	if seen := realm.requests(); len(seen) != 0 {
		t.Errorf("the plain HTTP realm got %q, want no request", seen)
	}
	if strings.Contains(err.Error(), password) {
		t.Errorf("error %q leaks the password", err)
	}
}
