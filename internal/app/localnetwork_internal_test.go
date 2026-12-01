package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func allowLocalNetwork(t *testing.T, root string) {
	t.Helper()

	skipWithoutRealGit(t)
	path := filepath.Join(root, ".glci", "local.yml")
	prior, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(prior, "allow_local_network: true\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	nothing := filepath.Join(root, "no-such-gitconfig")
	cmd := exec.Command("git", "init", "--initial-branch=main")
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
}

func hasGitDir(root string) bool {
	_, err := os.Stat(filepath.Join(root, ".git"))

	return err == nil
}
