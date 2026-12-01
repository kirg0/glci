//go:build docker

package docker

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func openAt(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	c, err := Open(endpointOf(srv))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	return c
}

func TestPingReturnsTheAPIVersionOfTheAnswer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		handler http.HandlerFunc
		want    string
		why     string
	}{
		{
			name: "header on head",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Api-Version", "1.43")
				w.WriteHeader(http.StatusOK)
			},
			want: "1.43",
			why:  "the fast path carries the version in the Api-Version header",
		},
		{
			name: "header on the get fallback",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.WriteHeader(http.StatusMethodNotAllowed)

					return
				}
				w.Header().Set("Api-Version", "1.44")
				w.WriteHeader(http.StatusOK)
			},
			want: "1.44",
			why:  "the fallback answer is read the same way",
		},
		{
			name: "no header",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
			want: "",
			why:  "an answer without a version is an empty version, not an error and not a guess",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := openAt(t, tt.handler).Ping(t.Context())
			if err != nil {
				t.Fatalf("Ping: %v (%s)", err, tt.why)
			}
			if got != tt.want {
				t.Errorf("Ping version = %q, want %q (%s)", got, tt.want, tt.why)
			}
		})
	}
}

func TestPingReturnsNoVersionOnAnError(t *testing.T) {
	t.Parallel()

	c := openAt(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.43")
		http.Error(w, "denied", http.StatusForbidden)
	})
	got, err := c.Ping(t.Context())
	if err == nil {
		t.Fatal("Ping on a forbidden answer returned nil")
	}
	if got != "" {
		t.Errorf("Ping version = %q on an error, want empty", got)
	}
}

func TestSecurityOptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		body   string
		want   []string
		failed bool
		why    string
	}{
		{
			name: "rootless daemon",
			body: `{"ID":"zzz","SecurityOptions":["name=seccomp,profile=builtin","name=rootless"]}`,
			want: []string{"name=seccomp,profile=builtin", "name=rootless"},
			why:  "the list is returned whole, in the order of the daemon",
		},
		{
			name: "rootful daemon",
			body: `{"SecurityOptions":["name=seccomp,profile=builtin","name=cgroupns"]}`,
			want: []string{"name=seccomp,profile=builtin", "name=cgroupns"},
			why:  "no rootless entry, and none is added",
		},
		{
			name: "field absent",
			body: `{"ID":"zzz"}`,
			want: nil,
			why:  "an older daemon names no security options",
		},
		{
			name:   "server error",
			status: http.StatusInternalServerError,
			body:   `{"message":"zzz-broken"}`,
			failed: true,
			why:    "a status of 400 or above is an error, not an empty list",
		},
		{
			name:   "body that is not json",
			body:   `zzz not json`,
			failed: true,
			why:    "a body that does not parse is an error, not an empty list",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var paths []string
			c := openAt(t, func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				w.Header().Set("Api-Version", "1.45")
				if strings.HasSuffix(r.URL.Path, "/_ping") {
					w.WriteHeader(http.StatusOK)

					return
				}
				w.Header().Set("Content-Type", "application/json")
				if tt.status != 0 {
					w.WriteHeader(tt.status)
				}
				_, _ = w.Write([]byte(tt.body))
			})

			got, err := c.SecurityOptions(t.Context())
			if (err != nil) != tt.failed {
				t.Fatalf("SecurityOptions error = %v, want failure %t (%s)", err, tt.failed, tt.why)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("SecurityOptions (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
			asked := false
			for _, p := range paths {
				asked = asked || strings.HasSuffix(p, "/info")
			}
			if !asked {
				t.Errorf("the server saw %v, want a request for /info", paths)
			}
		})
	}
}

func TestMinAPIVersionIsAVersionNumber(t *testing.T) {
	t.Parallel()

	if !regexp.MustCompile(`^[1-9][0-9]*\.[0-9]+$`).MatchString(MinAPIVersion) {
		t.Errorf("MinAPIVersion = %q, want major.minor", MinAPIVersion)
	}
}
