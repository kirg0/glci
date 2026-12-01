//go:build docker

package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

type fakeDaemon struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

func (d *fakeDaemon) paths() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	return append([]string(nil), d.requests...)
}

func serveDaemon(t *testing.T, present map[string]bool) *fakeDaemon {
	t.Helper()

	d := &fakeDaemon{}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.requests = append(d.requests, r.Method+" "+r.URL.Path)
		d.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("API-Version", "1.49")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			_, _ = w.Write([]byte("OK"))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/images/") && strings.HasSuffix(r.URL.Path, "/json"):
			for ref, ok := range present {
				if ok && strings.Contains(r.URL.Path, "/images/"+ref+"/json") {
					_, _ = w.Write([]byte(`{"Id":"sha256:0000000000000000000000000000000000000000000000000000000000000000","Os":"linux","Architecture":"amd64"}`))

					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such image"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not served by the fake"}`))
		}
	}))
	t.Cleanup(d.Close)

	return d
}

func openFake(t *testing.T, d *fakeDaemon, opts ...Option) *Client {
	t.Helper()

	c, err := Open("tcp://"+d.Listener.Addr().String(), opts...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	return c
}

func pulls(d *fakeDaemon) []string {
	var out []string
	for _, p := range d.paths() {
		if strings.HasPrefix(p, "POST ") && strings.Contains(p, "/images/create") {
			out = append(out, p)
		}
	}

	return out
}

func TestEnsureImageUnderOfflinePullsNothing(t *testing.T) {
	t.Parallel()

	const image = "zzz.invalid/job:1"
	tests := []struct {
		name     string
		present  bool
		offline  bool
		policies []string
		wantErr  string
		wantPull bool
		why      string
	}{
		{name: "absent under offline", offline: true, wantErr: `image "zzz.invalid/job:1" is not present locally, and --offline pulls no image`, why: "docs/adr/0372 D5"},
		{name: "absent under offline despite always", offline: true, policies: []string{pullAlways}, wantErr: `image "zzz.invalid/job:1" is not present locally, and --offline pulls no image`, why: "docs/adr/0372 D5: offline outranks the pull policy of the job"},
		{name: "absent under offline despite if-not-present", offline: true, policies: []string{pullIfNotPresent}, wantErr: `image "zzz.invalid/job:1" is not present locally, and --offline pulls no image`, why: "docs/adr/0372 D5: offline outranks the pull policy of the job"},
		{name: "present under offline despite always", present: true, offline: true, policies: []string{pullAlways}, why: "a local image is used, and always does not pull under offline"},
		{name: "present under offline", present: true, offline: true, why: "control: a local image needs no pull"},
		{name: "absent online, if-not-present", wantPull: true, wantErr: "pull", why: "control: the same absence online tries a pull, so the rows above differ by the flag alone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			d := serveDaemon(t, map[string]bool{image: tt.present})
			c := openFake(t, d)

			err := c.ensureImage(t.Context(), image, nil, tt.policies, tt.offline, &warnings{})

			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("ensureImage = %v, want nil (%s)", err, tt.why)
			case tt.wantErr != "" && !tt.wantPull && (err == nil || err.Error() != tt.wantErr):
				t.Errorf("ensureImage = %v, want %q (%s)", err, tt.wantErr, tt.why)
			case tt.wantPull && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("ensureImage = %v, want an error holding %q (%s)", err, tt.wantErr, tt.why)
			}
			if got := pulls(d); (len(got) != 0) != tt.wantPull {
				t.Errorf("pull requests = %v, want a pull = %v (%s)", got, tt.wantPull, tt.why)
			}
		})
	}
}

func TestCreateJobUnderOfflineRefusesAnAbsentImageBeforeStart(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		image string
		svc   string
		want  string
	}{
		{"the job image", unresolvable, "", `image "` + unresolvable + `" is not present locally, and --offline pulls no image`},
		{"a service image", testImage, unresolvable, `service "zzz-svc": image "` + unresolvable + `" is not present locally, and --offline pulls no image`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := openClient(t, WithDockerConfig(filepath.Join(testfs.TempDir(t), "config.json")))
			spec := newSpec(t, testfs.TempDir(t))
			spec.Image = tt.image
			spec.Offline = true
			spec.PullPolicy = []string{pullAlways}
			if tt.svc != "" {
				spec.Services = []ServiceContainer{{Name: "zzz-svc", Image: tt.svc, PullPolicy: []string{pullAlways}}}
			}

			s, err := c.CreateJob(context.Background(), spec)

			if err == nil {
				removeContainer(t, c, s.ID())
				t.Fatalf("CreateJob succeeded, want %q", tt.want)
			}
			if err.Error() != tt.want {
				t.Errorf("CreateJob error = %q, want %q (docs/adr/0372 D5)", err, tt.want)
			}
			assertNoContainer(t, c, spec)
		})
	}
}
