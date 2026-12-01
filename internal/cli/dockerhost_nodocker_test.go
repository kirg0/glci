//go:build !docker

package cli_test

import (
	"testing"
)

func TestCheckRefusesDockerHostWithoutTheDockerTag(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		extra []string
	}{
		{name: "an address", extra: []string{"--docker-host", "tcp://127.0.0.1:1"}},
		{name: "a bare word", extra: []string{"--docker-host", "zzz-not-an-address"}},
		{name: "an empty value", extra: []string{"--docker-host", ""}},
		{name: "json output", extra: []string{"--docker-host", "tcp://127.0.0.1:1", "--output", "json"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			got := runCLI(t, checkArgs(dir, tc.extra...))
			if got.code != 3 || got.stderr != dockerHostRefusal || got.stdout != "" {
				t.Errorf("exit code %d, stderr %q, stdout %q; want 3, %q and nothing", got.code, got.stderr, got.stdout, dockerHostRefusal)
			}
		})
	}
}

func TestCheckWithoutDockerHostStaysTheSameWithoutTheDockerTag(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	got := runCLI(t, checkArgs(dir, "--output", "json"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	rt := checksByID(t, streamedChecks(t, got.stdout))["env.runtime"]
	if rt.verdict() != "skip/not_implemented" {
		t.Errorf("env.runtime = %s (%q), want skip/not_implemented", rt.verdict(), rt.Detail)
	}
}
