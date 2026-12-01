//go:build docker

package docker

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func jsonAnswer(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Api-Version", "1.57")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func TestHostInfoFromTheAnswer(t *testing.T) {
	t.Parallel()

	c := openAt(t, func(w http.ResponseWriter, _ *http.Request) {
		jsonAnswer(w, http.StatusOK, `{"ID":"zzz","OSType":"zzz-os","Architecture":"zzz-arch","SecurityOptions":["name=a","name=b"]}`)
	})
	got, err := c.HostInfo(t.Context())
	if err != nil {
		t.Fatalf("HostInfo: %v", err)
	}
	want := HostInfo{SecurityOptions: []string{"name=a", "name=b"}, OSType: "zzz-os", Architecture: "zzz-arch"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("HostInfo (-want +got):\n%s", diff)
	}
}

func TestHostInfoFailure(t *testing.T) {
	t.Parallel()

	c := openAt(t, func(w http.ResponseWriter, _ *http.Request) {
		jsonAnswer(w, http.StatusInternalServerError, `{"message":"zzz-daemon-broke"}`)
	})
	got, err := c.HostInfo(t.Context())
	if err == nil {
		t.Fatalf("HostInfo = %+v, nil; want an error", got)
	}
	if diff := cmp.Diff(HostInfo{}, got); diff != "" {
		t.Errorf("HostInfo on an error (-want +got):\n%s", diff)
	}
}

type imageServer struct {
	mu    sync.Mutex
	paths []string
	query []string
}

func (s *imageServer) record(r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/_ping") {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = append(s.paths, r.URL.Path)
	s.query = append(s.query, r.URL.Query().Get("platform"))
}

func TestLocalImageFromTheAnswer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		want    LocalImage
		wantErr string
		why     string
	}{
		{"found", http.StatusOK, `{"Id":"sha256:zzz","Os":"zzz-os","Architecture":"zzz-arch","Variant":"zzz-variant"}`,
			LocalImage{Found: true, OS: "zzz-os", Architecture: "zzz-arch", Variant: "zzz-variant"}, "", "the platform of the image is returned whole"},
		{"found without a variant", http.StatusOK, `{"Id":"sha256:zzz","Os":"linux","Architecture":"amd64"}`,
			LocalImage{Found: true, OS: "linux", Architecture: "amd64"}, "", "a missing variant stays empty"},
		{"exposed ports", http.StatusOK, `{"Id":"sha256:zzz","Os":"linux","Architecture":"amd64","Config":{"ExposedPorts":{"8080/tcp":{},"53/udp":{},"80":{},"443/tcp":{},"9/tcp":{}}}}`,
			LocalImage{Found: true, OS: "linux", Architecture: "amd64", ExposedPorts: []string{"443/tcp", "53/udp", "80", "8080/tcp", "9/tcp"}}, "", "the keys come back as the daemon spells them, in string order"},
		{"config without ports", http.StatusOK, `{"Id":"sha256:zzz","Os":"linux","Architecture":"amd64","Config":{"Image":"zzz"}}`,
			LocalImage{Found: true, OS: "linux", Architecture: "amd64"}, "", "no ExposedPorts key leaves the list nil"},
		{"empty ports object", http.StatusOK, `{"Id":"sha256:zzz","Os":"linux","Architecture":"amd64","Config":{"ExposedPorts":{}}}`,
			LocalImage{Found: true, OS: "linux", Architecture: "amd64"}, "", "an empty ExposedPorts object leaves the list nil"},
		{"not found with a config", http.StatusNotFound, `{"message":"No such image: zzz/x:1","Config":{"ExposedPorts":{"80/tcp":{}}}}`, LocalImage{}, "", "an absent image carries no ports whatever the body holds"},
		{"not found", http.StatusNotFound, `{"message":"No such image: zzz/x:1"}`, LocalImage{}, "", "an absent image is an answer, not an error"},
		{"daemon error", http.StatusInternalServerError, `{"message":"zzz-daemon-broke"}`, LocalImage{}, `inspect image "zzz/x:1"`, "any other failure is an error that names the image"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := &imageServer{}
			c := openAt(t, func(w http.ResponseWriter, r *http.Request) {
				srv.record(r)
				jsonAnswer(w, tt.status, tt.body)
			})
			got, err := c.LocalImage(t.Context(), "zzz/x:1", "")
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("LocalImage: %v (%s)", err, tt.why)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("LocalImage error = %v, want it to hold %q (%s)", err, tt.wantErr, tt.why)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("LocalImage (-want +got), %s:\n%s", tt.why, diff)
			}
			if len(srv.paths) != 1 || !strings.HasSuffix(srv.paths[0], "/images/zzz/x:1/json") {
				t.Errorf("requests = %v, want one inspect of zzz/x:1", srv.paths)
			}
			if srv.query[0] != "" {
				t.Errorf("platform query = %q without a platform, want none", srv.query[0])
			}
		})
	}
}

func TestLocalImageSendsThePlatform(t *testing.T) {
	t.Parallel()

	srv := &imageServer{}
	c := openAt(t, func(w http.ResponseWriter, r *http.Request) {
		srv.record(r)
		jsonAnswer(w, http.StatusOK, `{"Id":"sha256:zzz","Os":"linux","Architecture":"arm64"}`)
	})
	got, err := c.LocalImage(t.Context(), "zzz/x:1", "linux/arm64")
	if err != nil || !got.Found {
		t.Fatalf("LocalImage = (%+v, %v), want a found image", got, err)
	}
	if len(srv.query) != 1 || !strings.Contains(srv.query[0], `"architecture":"arm64"`) || !strings.Contains(srv.query[0], `"os":"linux"`) {
		t.Errorf("platform query = %q, want a JSON platform of linux/arm64", srv.query)
	}
}

func TestLocalImageRefusesAMalformedPlatformBeforeAsking(t *testing.T) {
	t.Parallel()

	srv := &imageServer{}
	c := openAt(t, func(w http.ResponseWriter, r *http.Request) {
		srv.record(r)
		jsonAnswer(w, http.StatusOK, `{"Id":"sha256:zzz"}`)
	})
	got, err := c.LocalImage(t.Context(), "zzz/x:1", "zzz//")
	if err == nil {
		t.Fatalf("LocalImage = %+v, nil; want a refusal of the platform", got)
	}
	if len(srv.paths) != 0 {
		t.Errorf("the daemon was asked %v, want no request", srv.paths)
	}
}

func TestHostInfoOfARealDaemon(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	got, err := c.HostInfo(ctx)
	if err != nil {
		t.Fatalf("HostInfo: %v", err)
	}
	if got.OSType != "linux" && got.OSType != "windows" {
		t.Errorf("OSType = %q, want linux or windows", got.OSType)
	}
	known := map[string]bool{
		"x86_64": true, "aarch64": true, "armv7l": true, "armv6l": true, "s390x": true, "ppc64le": true, "riscv64": true, "i386": true,
		"amd64": true, "arm64": true, "arm": true, "386": true,
	}
	if !known[got.Architecture] {
		t.Errorf("Architecture = %q, want a uname -m spelling (Docker) or a GOARCH one (Podman) that the check normalizes", got.Architecture)
	}
}

func TestLocalImageOfARealDaemon(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	want, err := c.api.ImageInspect(ctx, testImage)
	if err != nil {
		t.Fatalf("ImageInspect %s: %v", testImage, err)
	}
	got, err := c.LocalImage(ctx, testImage, "")
	if err != nil {
		t.Fatalf("LocalImage %s: %v", testImage, err)
	}
	if !got.Found || got.OS != want.Os || got.Architecture != want.Architecture || got.Variant != want.Variant {
		t.Errorf("LocalImage = %+v, want %s/%s variant %q of the daemon", got, want.Os, want.Architecture, want.Variant)
	}
	if got.OS == "" || got.Architecture == "" {
		t.Errorf("LocalImage = %+v, want the platform filled in", got)
	}

	absent, err := c.LocalImage(ctx, unresolvable, "")
	if err != nil || !cmp.Equal(absent, LocalImage{}) {
		t.Errorf("LocalImage of an absent image = (%+v, %v), want an empty result and no error", absent, err)
	}
}

func TestInspectSendsThePlatformOnlyToADaemonThatTakesIt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		apiVersion   string
		wantPlatform bool
	}{
		{"daemon below 1.49", "1.44", false},
		{"daemon at 1.49", "1.49", true},
		{"daemon above 1.49", "1.57", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := &imageServer{}
			c := openAt(t, func(w http.ResponseWriter, r *http.Request) {
				srv.record(r)
				w.Header().Set("Api-Version", tt.apiVersion)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Id":"sha256:zzz","Os":"linux","Architecture":"arm64"}`))
			})
			platform, err := parsePlatform("linux/arm64")
			if err != nil {
				t.Fatalf("parsePlatform: %v", err)
			}

			got, err := c.LocalImage(t.Context(), "zzz/x:1", "linux/arm64")
			if err != nil || !got.Found {
				t.Fatalf("LocalImage = (%+v, %v), want a found image", got, err)
			}
			present, err := c.imagePresent(t.Context(), "zzz/x:1", platform)
			if err != nil || !present {
				t.Fatalf("imagePresent = (%v, %v), want true", present, err)
			}

			if len(srv.query) != 2 {
				t.Fatalf("inspect requests = %d, want 2 (LocalImage, imagePresent)", len(srv.query))
			}
			for i, q := range srv.query {
				if sent := q != ""; sent != tt.wantPlatform {
					t.Errorf("inspect %d: platform query %q, want it sent = %v for API %s", i, q, tt.wantPlatform, tt.apiVersion)
				}
			}
		})
	}
}
