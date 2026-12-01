package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func allowLocalNetwork(t *testing.T, dir string) {
	t.Helper()

	skipWithoutGit(t)
	path := filepath.Join(dir, ".glci", "local.yml")
	prior, err := os.ReadFile(path)
	if strings.Contains(string(prior), "allow_local_network: true") {
		return
	}
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(prior, "allow_local_network: true\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	gitInit(t, dir)
}

func askGitInRepos(args []string) []string {
	var dir string
	for i, a := range args {
		if a == "-C" && i+1 < len(args) {
			dir = args[i+1]
		}
	}
	if dir == "" {
		return args
	}
	local, err := os.ReadFile(filepath.Join(dir, ".glci", "local.yml"))
	if err != nil || !strings.Contains(string(local), "allow_local_network: true") {
		return args
	}
	out := make([]string, 0, len(args))
	for _, a := range args {
		if a != "--no-git" {
			out = append(out, a)
		}
	}

	return out
}

func localTreeDir(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := treeDir(t, files)
	allowLocalNetwork(t, dir)

	return dir
}

func trustLocalNetwork(dir string) {
	path := filepath.Join(dir, ".glci", "local.yml")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte("allow_local_network: true\n"), 0o600)
	cmd := exec.Command("git", "init", "--initial-branch=main")
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
	_ = cmd.Run()
}

const gitChecks = "env.git.head,env.git.remote,env.git.dirty,env.git.shallow,env.git.detached,env.gitignore"
