package cli_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestRefreshIncludesIsHonouredByTheResolvingCommands(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{"lint", []string{"lint"}},
		{"dump", []string{"dump", "--form", "merged"}},
		{"list", []string{"list"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, hits := serveIncludes(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(remoteJobFile)) })
			dir := testfs.TempDir(t)
			allowLocalNetwork(t, dir)
			path := filepath.Join(dir, "ci.yml")
			writeFile(t, path, "include:\n  - remote: "+srv.URL+"/ci/zzz.yml\n"+okConfig)
			run := func(extra ...string) cliRun {
				args := append(append([]string{}, tt.args...), "-C", dir, "-f", path)

				return runCLI(t, append(args, extra...))
			}
			steps := []struct {
				label string
				extra []string
				hits  int32
			}{
				{"the first run fills the cache", nil, 1},
				{"the second run is served from it", nil, 1},
				{"--refresh-includes asks the server again", []string{"--refresh-includes"}, 2},
				{"the run after the refresh is served from the cache", nil, 2},
			}

			for _, s := range steps {
				got := run(s.extra...)
				if got.code != 0 {
					t.Fatalf("%s: exit code = %d, want 0 (stderr: %q)", s.label, got.code, got.stderr)
				}
				if strings.Contains(got.stderr, "not implemented") {
					t.Errorf("%s: stderr = %q, want the flag implemented", s.label, got.stderr)
				}
				if n := hits.Load(); n != s.hits {
					t.Errorf("%s: the server has seen %d requests, want %d", s.label, n, s.hits)
				}
			}
		})
	}
}

func TestLintWarnsOfAnotherHostRedirectAgainWhenTheBodyComesFromTheCache(t *testing.T) {
	t.Parallel()

	l, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skipf("cannot listen on 127.0.0.2, so no second host name exists on this machine: %v", err)
	}
	var targetHits atomic.Int32
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte(remoteJobFile))
	}))
	target.Listener = l
	target.Start()
	t.Cleanup(target.Close)
	hop, hopHits := serveIncludes(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/ci/zzz.yml", http.StatusFound)
	})
	dir := testfs.TempDir(t)
	allowLocalNetwork(t, dir)
	path := filepath.Join(dir, "ci.yml")
	writeFile(t, path, "include:\n  - remote: "+hop.URL+"/ci/zzz.yml\n"+okConfig)
	const warning = "redirects to another host: 127.0.0.1 -> 127.0.0.2"

	loaded := runCLI(t, []string{"lint", "-C", dir, "-f", path})
	cached := runCLI(t, []string{"lint", "-C", dir, "-f", path})

	if !strings.Contains(loaded.stderr, warning) {
		t.Fatalf("the control run stderr = %q, want %q", loaded.stderr, warning)
	}
	if cached.code != 0 {
		t.Fatalf("the cached run exit code = %d, want 0 (stderr: %q)", cached.code, cached.stderr)
	}
	if !strings.Contains(cached.stderr, warning) {
		t.Errorf("the cached run stderr = %q, want it to warn %q as the loading run did", cached.stderr, warning)
	}
	if hopHits.Load() != 1 || targetHits.Load() != 1 {
		t.Errorf("hop saw %d and target %d requests, want 1 and 1: the second run is served from the cache", hopHits.Load(), targetHits.Load())
	}
}
