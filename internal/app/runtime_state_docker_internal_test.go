//go:build docker

package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

func TestEnvRuntimeRecordsTheAnsweringEndpointInState(t *testing.T) {
	t.Parallel()

	var pings atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			pings.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	host := "tcp://" + srv.Listener.Addr().String()

	paths := config.ResolveCachePaths("", filepath.Join(testfs.TempDir(t), "cache"))
	file := config.StateFile{Paths: paths}
	wantCandidates := []string{host, "unix:///var/run/docker.sock"}
	if runtime.GOOS == "windows" {
		wantCandidates = []string{host, "npipe:////./pipe/docker_engine", "npipe:////./pipe/podman-machine-default"}
	}

	var c check.Check
	for _, candidate := range check.EnvChecks() {
		if candidate.ID == check.EnvRuntime {
			c = candidate
		}
	}
	if c.Run == nil {
		t.Fatalf("check.EnvChecks has no %s in a build with the docker tag", check.EnvRuntime)
	}

	for run := range 2 {
		env := check.NewEnv(check.EnvOptions{
			Runtime: newRuntime(),
			State:   stateStore{file: file},
			Environ: vars.LookupIn([]string{"DOCKER_HOST=" + host}),
		})
		if err := env.Restore(t.Context()); err != nil {
			t.Fatalf("run %d: Restore = %v", run, err)
		}
		r := c.Run(t.Context(), env)
		if r.Status != check.StatusPass || r.Detail != "the container runtime answers at "+host {
			t.Fatalf("run %d: %s %q, want a pass at %s", run, r.Status, r.Detail, host)
		}
		if err := env.Persist(t.Context()); err != nil {
			t.Fatalf("run %d: Persist = %v", run, err)
		}

		got, err := file.LoadRuntime(t.Context())
		if err != nil {
			t.Fatalf("run %d: LoadRuntime = %v", run, err)
		}
		if diff := cmp.Diff(config.RuntimeRecord{Endpoint: host, Candidates: wantCandidates}, got); diff != "" {
			t.Errorf("run %d: state.json runtime (-want +got):\n%s", run, diff)
		}
	}
	if got := pings.Load(); got != 2 {
		t.Errorf("the stand-in server saw %d /_ping, want 2: one per run", got)
	}
}
