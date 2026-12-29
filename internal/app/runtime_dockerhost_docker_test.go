//go:build docker

package app_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

type hitCounter struct {
	addr string
	hits atomic.Int64
}

func newHitCounter(t *testing.T) *hitCounter {
	t.Helper()

	c := &hitCounter{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c.hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c.addr = "tcp://" + srv.Listener.Addr().String()

	return c
}

func runtimeCheck(t *testing.T) check.Check {
	t.Helper()

	for _, c := range check.EnvChecks() {
		if c.ID == check.EnvRuntime {
			return c
		}
	}
	t.Fatalf("check.EnvChecks has no %s in a build with the docker tag", check.EnvRuntime)

	return check.Check{}
}

func TestDockerHostReachesTheCheckEnvOnBothPaths(t *testing.T) {
	t.Parallel()

	paths := func(t *testing.T) config.CachePaths { return config.ResolveCachePaths(stateTempDir(t), "") }
	tests := []struct {
		name string
		env  func(t *testing.T, flag, environHost string) *check.Env
	}{
		{name: "NewCheckEnvFor", env: func(_ *testing.T, flag, environHost string) *check.Env {
			return app.NewCheckEnvFor(config.Checks{}, false, app.CheckInputs{
				NoGit: true, Environ: []string{"DOCKER_HOST=" + environHost}, DockerHost: flag,
			})
		}},
		{name: "NewCheckEnvFor with a state store", env: func(t *testing.T, flag, environHost string) *check.Env {
			dir := paths(t).Dir

			return app.NewCheckEnvFor(config.Checks{}, false, app.CheckInputs{
				Root: dir, NoGit: true, Environ: []string{"DOCKER_HOST=" + environHost, "GLCI_CACHE_DIR=" + dir}, DockerHost: flag,
			})
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			flagged := newHitCounter(t)
			ambient := newHitCounter(t)
			r := runtimeCheck(t).Run(t.Context(), tc.env(t, flagged.addr, ambient.addr))
			want := "the container runtime answers at " + flagged.addr + ", set by --docker-host"
			if r.Status != check.StatusPass || r.Detail != want {
				t.Errorf("env.runtime = %s %q, want pass %q", r.Status, r.Detail, want)
			}
			if got := flagged.hits.Load(); got != 1 {
				t.Errorf("the server behind the flag got %d requests, want 1", got)
			}
			if got := ambient.hits.Load(); got != 0 {
				t.Errorf("the DOCKER_HOST server got %d requests under the flag, want 0", got)
			}
		})
	}

	t.Run("control: NewCheckEnvFor without the flag asks DOCKER_HOST", func(t *testing.T) {
		t.Parallel()

		ambient := newHitCounter(t)
		env := app.NewCheckEnvFor(config.Checks{}, false, app.CheckInputs{NoGit: true, Environ: []string{"DOCKER_HOST=" + ambient.addr}})
		r := runtimeCheck(t).Run(t.Context(), env)
		if want := "the container runtime answers at " + ambient.addr; r.Status != check.StatusPass || r.Detail != want {
			t.Errorf("env.runtime = %s %q, want pass %q", r.Status, r.Detail, want)
		}
		if got := ambient.hits.Load(); got != 1 {
			t.Errorf("the DOCKER_HOST server got %d requests, want 1", got)
		}
	})
}

func readStateTop(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatalf("state.json is not a JSON object: %v\n%s", err, data)
	}

	return top
}

func TestDockerHostLeavesTheRuntimeKeyOfStateJSONAlone(t *testing.T) {
	t.Parallel()

	seededRuntime := config.RuntimeRecord{Endpoint: "tcp://zzz-seeded.invalid:1", Candidates: []string{"tcp://zzz-seeded.invalid:1"}}
	tests := []struct {
		name   string
		seeded bool
		fails  bool
		why    string
	}{
		{name: "pass over a seeded record", seeded: true, why: "a pass under the flag does not replace the autodetect record"},
		{name: "fail over a seeded record", seeded: true, fails: true, why: "a fail under the flag does not touch the autodetect record"},
		{name: "pass over a file without the key", why: "a pass under the flag does not add the key"},
		{name: "fail over a file without the key", fails: true, why: "a fail under the flag does not add the key"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			paths := config.ResolveCachePaths(stateTempDir(t), "")
			file := config.StateFile{Paths: paths}
			if tc.seeded {
				if err := file.SaveRuntime(t.Context(), seededRuntime); err != nil {
					t.Fatalf("seed runtime: %v", err)
				}
			}
			seedResource := map[string]config.StateRecord{"url:https://example.com/zzz-seed.yml": {
				Status: "pass", Detail: "kept", CheckedAt: time.Now().Add(-time.Minute), TTL: 15 * time.Minute,
			}}
			if err := file.Save(t.Context(), seedResource); err != nil {
				t.Fatalf("seed resources: %v", err)
			}
			before := readStateTop(t, paths.State)
			if _, has := before["runtime"]; has != tc.seeded {
				t.Fatalf("control: the seeded file holds the runtime key = %v, want %v", has, tc.seeded)
			}

			flag := newHitCounter(t).addr
			if tc.fails {
				flag = "tcp://127.0.0.1:1"
			}
			env := app.NewCheckEnvFor(config.Checks{}, false, app.CheckInputs{
				Root: paths.Dir, NoGit: true, Environ: []string{"GLCI_CACHE_DIR=" + paths.Dir}, DockerHost: flag,
			})
			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			r := runtimeCheck(t).Run(t.Context(), env)
			if wantFail := tc.fails; (r.Status == check.StatusFail) != wantFail {
				t.Fatalf("env.runtime = %s %q, want fail = %v", r.Status, r.Detail, wantFail)
			}
			p := &stateProbe{}
			if _, err := env.Resource(t.Context(), stateKey, p.fn); err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if err := env.Persist(t.Context()); err != nil {
				t.Fatalf("Persist = %v", err)
			}

			after := readStateTop(t, paths.State)
			var resources map[string]json.RawMessage
			if err := json.Unmarshal(after["resources"], &resources); err != nil {
				t.Fatalf("resources of state.json: %v", err)
			}
			if _, written := resources[string(stateKey)]; !written {
				t.Fatalf("control: Persist wrote no resource record, the comparison below proves nothing: %s", after["resources"])
			}
			if diff := cmp.Diff(string(before["runtime"]), string(after["runtime"])); diff != "" {
				t.Errorf("runtime key (-before +after):\n%s\nwhy: %s", diff, tc.why)
			}
			if _, has := after["runtime"]; has != tc.seeded {
				t.Errorf("runtime key present = %v, want %v (%s)", has, tc.seeded, tc.why)
			}
		})
	}
}
