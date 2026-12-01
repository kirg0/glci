//go:build docker

package cli_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kiril/glci/internal/testnet"
)

const (
	dockerHostPassPrefix = "the container runtime answers at "
	dockerHostFailPrefix = "no container runtime answers /_ping at "
	dockerHostSuffix     = ", set by --docker-host"
)

type countingRuntime struct {
	addr string
	hits atomic.Int64
}

func newCountingRuntime(t *testing.T) *countingRuntime {
	t.Helper()

	c := &countingRuntime{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c.hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c.addr = "tcp://" + srv.Listener.Addr().String()

	return c
}

func closedAddress(t *testing.T) string {
	t.Helper()

	addr := testnet.RefusedAddr(t)

	return "tcp://" + addr
}

func TestCheckDockerHostAnswers(t *testing.T) {
	t.Parallel()

	srv := newCountingRuntime(t)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	got := runCLI(t, checkArgs(dir, "--docker-host", srv.addr, "--output", "json"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	rt := checksByID(t, streamedChecks(t, got.stdout))["env.runtime"]
	want := dockerHostPassPrefix + srv.addr + dockerHostSuffix
	if rt.Status != "pass" || rt.Detail != want {
		t.Errorf("env.runtime = %s %q, want pass %q", rt.Status, rt.Detail, want)
	}
	if hits := srv.hits.Load(); hits != 1 {
		t.Errorf("the server behind the flag got %d requests, want 1", hits)
	}

	plain := runCLI(t, checkArgs(dir, "--docker-host", srv.addr))
	if plain.code != 0 || !strings.Contains(plain.stdout, want) {
		t.Errorf("plain: exit code %d, stdout lacks %q\n%s", plain.code, want, plain.stdout)
	}
}

func TestCheckDockerHostSilent(t *testing.T) {
	t.Parallel()

	addr := closedAddress(t)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	got := runCLI(t, checkArgs(dir, "--docker-host", addr, "--output", "json"))
	if got.code != 4 {
		t.Fatalf("exit code = %d, want 4 (the TestMain runtime answers, and must not be asked)\nstderr: %s", got.code, got.stderr)
	}
	rt := checksByID(t, streamedChecks(t, got.stdout))["env.runtime"]
	want := dockerHostFailPrefix + addr + dockerHostSuffix
	if rt.Status != "fail" || rt.Detail != want {
		t.Errorf("env.runtime = %s %q, want fail %q", rt.Status, rt.Detail, want)
	}

	plain := runCLI(t, checkArgs(dir, "--docker-host", addr))
	if plain.code != 4 || !strings.Contains(plain.stdout, want) {
		t.Errorf("plain: exit code %d, stdout lacks %q\n%s", plain.code, want, plain.stdout)
	}
}

func TestCheckDockerHostIsNotAskedBeyondTheFlag(t *testing.T) {
	flagged := newCountingRuntime(t)
	env := newCountingRuntime(t)
	t.Setenv("DOCKER_HOST", env.addr)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})

	control := runCLI(t, checkArgs(dir, "--output", "json"))
	if control.code != 0 {
		t.Fatalf("control: exit code = %d, want 0\nstderr: %s", control.code, control.stderr)
	}
	if hits := env.hits.Load(); hits == 0 {
		t.Fatal("control: the DOCKER_HOST server got no request without the flag; the count below proves nothing")
	}
	before := env.hits.Load()

	got := runCLI(t, checkArgs(dir, "--docker-host", flagged.addr, "--output", "json"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if hits := flagged.hits.Load(); hits != 1 {
		t.Errorf("the server behind the flag got %d requests, want 1", hits)
	}
	if after := env.hits.Load(); after != before {
		t.Errorf("the DOCKER_HOST server got %d requests under the flag, want none", after-before)
	}
}

func TestCheckDockerHostNeedsAnAddress(t *testing.T) {
	t.Parallel()

	const want = "glci: --docker-host needs an address\n"
	for _, tc := range []struct {
		name  string
		value string
		json  bool
	}{
		{name: "empty plain", value: ""},
		{name: "empty json", value: "", json: true},
		{name: "blank plain", value: " \t"},
		{name: "blank json", value: " \t", json: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			extra := []string{"--docker-host", tc.value}
			if tc.json {
				extra = append(extra, "--output", "json")
			}
			got := runCLI(t, checkArgs(dir, extra...))
			if got.code != 3 || got.stderr != want || got.stdout != "" {
				t.Errorf("exit code %d, stderr %q, stdout %q; want 3, %q and nothing", got.code, got.stderr, got.stdout, want)
			}
		})
	}
}
