//go:build docker

package app

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/testnet"
)

func TestNewRuntimePingsEndpoint(t *testing.T) {
	t.Parallel()

	var paths atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths.Store(r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	if _, err := newRuntime().Ping(t.Context(), "tcp://"+srv.Listener.Addr().String()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if got := paths.Load(); got != "/_ping" {
		t.Errorf("server saw path %v, want /_ping", got)
	}
}

func TestNewRuntimeUnreachableEndpoint(t *testing.T) {
	t.Parallel()

	addr := testnet.RefusedAddr(t)

	if _, err := newRuntime().Ping(t.Context(), "tcp://"+addr); err == nil {
		t.Error("Ping on a closed port returned nil")
	}
}

func TestNewRuntimeRejectsEndpoint(t *testing.T) {
	t.Parallel()

	if _, err := newRuntime().Ping(t.Context(), "127.0.0.1:2375"); err == nil {
		t.Error("Ping on an endpoint without a scheme returned nil")
	}
}

func TestNewRuntimeImageInspectCarriesExposedPorts(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.44")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Id":"sha256:zzz","Os":"zzz-os","Architecture":"zzz-arch","Variant":"zzz-variant","Config":{"ExposedPorts":{"8080/tcp":{},"53/udp":{}}}}`))
	}))
	t.Cleanup(srv.Close)

	got, err := newRuntime().ImageInspect(t.Context(), "tcp://"+srv.Listener.Addr().String(), "zzz/x:1", "")
	if err != nil {
		t.Fatalf("ImageInspect: %v", err)
	}
	want := check.RuntimeImage{Found: true, OS: "zzz-os", Architecture: "zzz-arch", Variant: "zzz-variant", ExposedPorts: []string{"53/udp", "8080/tcp"}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ImageInspect (-want +got):\n%s", diff)
	}
}
