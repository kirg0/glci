package cli_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/testfs"
)

const remoteJobFile = "zzz_remote_job:\n  stage: test\n  script:\n    - echo zzz\n"

func serveIncludes(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)

	return srv, &hits
}

func TestLintFetchesRemoteIncludes(t *testing.T) {
	t.Parallel()

	srv, hits := serveIncludes(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(remoteJobFile)) })
	dir := testfs.TempDir(t)
	allowLocalNetwork(t, dir)
	path := filepath.Join(dir, "ci.yml")
	writeFile(t, path, "include:\n  - remote: "+srv.URL+"/ci/zzz.yml\n"+okConfig)

	lint := runCLI(t, []string{"lint", "-C", dir, "-f", path})
	dump := runCLI(t, []string{"dump", "-C", dir, "-f", path, "--form", "merged", "--refresh-includes"})

	if lint.code != 0 {
		t.Fatalf("lint exit code = %d, want 0 (stderr: %q)", lint.code, lint.stderr)
	}
	if strings.Contains(lint.stderr, "inc.skipped") {
		t.Errorf("lint stderr = %q, want no skip: the remote form is fetched", lint.stderr)
	}
	if dump.code != 0 {
		t.Fatalf("dump exit code = %d, want 0 (stderr: %q)", dump.code, dump.stderr)
	}
	lines, diags := report.Canon("stdout.yml", []byte(dump.stdout))
	if !diags.IsEmpty() {
		t.Fatalf("the canonicaliser cannot read stdout: %v\n%s", diags.Error(), dump.stdout)
	}
	if want := `zzz_remote_job.script[0]: "echo zzz"`; !containsLine(lines, want) {
		t.Errorf("merged document has no line %q; it holds:\n%s", want, strings.Join(lines, "\n"))
	}
	if n := hits.Load(); n != 2 {
		t.Errorf("server saw %d requests, want 2: lint fills the cache and dump --refresh-includes fetches past it", n)
	}
}

func TestLintFollowsARemoteIncludeRedirectToAnotherHostAndWarns(t *testing.T) {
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
	hop, _ := serveIncludes(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/ci/zzz.yml", http.StatusFound)
	})
	dir := testfs.TempDir(t)
	allowLocalNetwork(t, dir)
	path := filepath.Join(dir, "ci.yml")
	writeFile(t, path, "include:\n  - remote: "+hop.URL+"/ci/zzz.yml\n"+okConfig)

	got := runCLI(t, []string{"lint", "-C", dir, "-f", path})

	if got.code != 0 {
		t.Fatalf("lint exit code = %d, want 0: a warning does not fail the run (stderr: %q)", got.code, got.stderr)
	}
	if n := targetHits.Load(); n != 1 {
		t.Errorf("the redirect target saw %d requests, want 1: the redirect is followed", n)
	}
	for _, want := range []string{"inc.remote", "redirects to another host: 127.0.0.1 -> 127.0.0.2"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("lint stderr = %q, want it to hold %q", got.stderr, want)
		}
	}
}

func TestLintReportsARemoteIncludeThatAnswers404(t *testing.T) {
	t.Parallel()

	srv, hits := serveIncludes(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	dir := testfs.TempDir(t)
	allowLocalNetwork(t, dir)
	path := filepath.Join(dir, "ci.yml")
	writeFile(t, path, "include:\n  - remote: "+srv.URL+"/ci/zzz.yml\n"+okConfig)

	got := runCLI(t, []string{"lint", "-C", dir, "-f", path, "--output", "json"})

	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2 (stdout: %q)", got.code, got.stdout)
	}
	var found []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var event struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("line %q does not parse as JSON: %v", line, err)
		}
		if event.Event == "error" {
			found = append(found, event.Data)
		}
	}
	if len(found) != 1 {
		t.Fatalf("stream holds %d error events, want 1:\n%s", len(found), got.stdout)
	}
	if code := found[0]["code"]; code != "inc.remote" {
		t.Errorf("error code = %v, want inc.remote", code)
	}
	if want := `remote file "` + srv.URL + `/ci/zzz.yml" answered HTTP 404`; found[0]["message"] != want {
		t.Errorf("error message = %v, want %q", found[0]["message"], want)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("server saw %d requests, want 1: a 404 is not retried", n)
	}
}
