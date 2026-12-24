package cli_test

import (
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

var blockedText = regexp.MustCompile(`remote file "[^"]+" could not be fetched because URL is blocked: Requests to [a-z ]+ are not allowed`)

func TestRemoteIncludeOnALocalAddressEndsWithTheCodeOfItsCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		code int
		args func(dir, path, addr string) []string
	}{
		{"lint", 2, func(dir, path, _ string) []string { return []string{"lint", "-C", dir, "-f", path} }},
		{"dump", 2, func(dir, path, _ string) []string {
			return []string{"dump", "-C", dir, "-f", path, "--form", "merged"}
		}},
		{"includes test", 3, func(dir, _, _ string) []string { return []string{"includes", "test", "-C", dir} }},
		{"includes refresh", 3, func(dir, _, _ string) []string { return []string{"includes", "refresh", "-C", dir} }},
		{"includes pin", 3, func(dir, _, addr string) []string { return []string{"includes", "pin", addr, "a.yml", "-C", dir} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, hits := serveIncludes(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(remoteJobFile)) })
			addr := srv.URL + "/ci/zzz.yml"
			dir := testfs.TempDir(t)
			path := filepath.Join(dir, ".gitlab-ci.yml")
			writeFile(t, path, "include:\n  - remote: "+addr+"\n"+okConfig)

			got := runCLI(t, tt.args(dir, path, addr))

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (docs/adr/0372 D3)\nstderr: %s", got.code, tt.code, got.stderr)
			}
			if !blockedText.MatchString(got.stderr) {
				t.Errorf("stderr = %q, want it to match %s", got.stderr, blockedText)
			}
			if n := hits.Load(); n != 0 {
				t.Errorf("the server saw %d requests, want 0: the refusal is before the connection", n)
			}
			if tt.name == "includes pin" {
				if want := "hint: GitLab refuses the pipeline: Remote file could not be fetched because URL is blocked: "; !strings.Contains(got.stderr, want) {
					t.Errorf("stderr = %q, want it to hold %q", got.stderr, want)
				}
				if want := "; set allow_local_network: true in .glci/local.yml to fetch it with glci anyway\n"; !strings.Contains(got.stderr, want) {
					t.Errorf("stderr = %q, want the advice at the end of the message line: %q", got.stderr, want)
				}
			}

			allowLocalNetwork(t, dir)
			control := runCLI(t, tt.args(dir, path, addr))

			if control.code != 0 {
				t.Errorf("control with allow_local_network: exit code = %d, want 0\nstderr: %s", control.code, control.stderr)
			}
			if n := hits.Load(); n == 0 {
				t.Error("control with allow_local_network: the server saw no request, so the refusal above is not the key's doing")
			}
		})
	}
}

func TestAllowLocalNetworkIsIgnoredWithAWarningUnderNoGit(t *testing.T) {
	t.Parallel()

	srv, hits := serveIncludes(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(remoteJobFile)) })
	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":  "include:\n  - remote: " + srv.URL + "/ci/zzz.yml\n" + okConfig,
		".glci/local.yml": "allow_local_network: true\n",
	})

	got := runCLI(t, []string{"lint", "-C", dir, "--no-git"})

	if got.code != 2 {
		t.Errorf("exit code = %d, want 2: the key is dropped when git does not confirm the file\nstderr: %s", got.code, got.stderr)
	}
	if !blockedText.MatchString(got.stderr) {
		t.Errorf("stderr = %q, want it to match %s", got.stderr, blockedText)
	}
	if want := "allow_local_network is ignored: whether git tracks the file is unknown"; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to hold %q", got.stderr, want)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the server saw %d requests, want 0", n)
	}
}
