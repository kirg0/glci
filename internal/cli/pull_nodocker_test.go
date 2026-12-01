//go:build !docker

package cli_test

import "testing"

func TestCheckRefusesPullWithoutTheDockerTag(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"always", "missing", "never", "zzz-not-a-policy", ""} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			got := runCLI(t, checkArgs(dir, "--pull", value))
			if got.code != 3 || got.stderr != pullRefusal || got.stdout != "" {
				t.Errorf("exit code %d, stderr %q, stdout %q; want 3, %q and nothing", got.code, got.stderr, got.stdout, pullRefusal)
			}
		})
	}
}
