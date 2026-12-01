package gitctx_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	wantSubject = "want: the repository the adapter was pointed at"
	wantOrigin  = "https://example.invalid/group/want.git"
	wantBranch  = "refs/heads/main"

	decoySubject = "decoy: the repository the environment points at"
	decoyOrigin  = "https://example.invalid/group/decoy.git"
	decoyBranch  = "decoy-branch"
)

func decoyPair(t *testing.T) (wanted, decoy *repo) {
	t.Helper()

	wanted = newRepo(t)
	wanted.commit("want-only.txt", "want\n", wantSubject+"\n")
	wanted.git("remote", "add", "origin", wantOrigin)

	decoy = newRepo(t)
	decoy.commit("decoy-only.txt", "decoy\n", decoySubject+"\n")
	decoy.git("branch", "-m", decoyBranch)
	decoy.git("remote", "add", "origin", decoyOrigin)

	return wanted, decoy
}

func TestCLIRunIgnoresAPoisonedGitEnvironment(t *testing.T) {
	wanted, decoy := decoyPair(t)

	// Expectations before any Setenv: the fixture helpers run git too
	head := wanted.git("rev-parse", "HEAD")
	questions := []struct {
		name string
		args []string
		want string
	}{
		{"git_dir", []string{"rev-parse", "--git-dir"}, ".git"},
		{"head", []string{"rev-parse", "--verify", "--quiet", "HEAD"}, head},
		{"branch", []string{"symbolic-ref", "--quiet", "HEAD"}, wantBranch},
		{"remote_url", []string{"remote", "get-url", "origin"}, wantOrigin},
		{"subject", []string{"log", "-1", "--format=%s"}, wantSubject},
	}

	decoyConfig := filepath.Join(testfs.TempDir(t), "decoy.gitconfig")
	if err := os.WriteFile(decoyConfig, []byte("[i18n]\n\tlogOutputEncoding = UTF-16\n"), 0o666); err != nil {
		t.Fatalf("writing the decoy global configuration: %v", err)
	}

	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{"git_dir", map[string]string{"GIT_DIR": filepath.Join(decoy.dir, ".git")}},
		{"work_tree", map[string]string{"GIT_WORK_TREE": decoy.dir}},
		{"common_dir", map[string]string{"GIT_COMMON_DIR": filepath.Join(decoy.dir, ".git")}},
		{"index_file", map[string]string{"GIT_INDEX_FILE": filepath.Join(decoy.dir, ".git", "index")}},
		{"object_directory", map[string]string{"GIT_OBJECT_DIRECTORY": filepath.Join(decoy.dir, ".git", "objects")}},
		{"config_injection_worktree", map[string]string{
			"GIT_CONFIG_COUNT":   "1",
			"GIT_CONFIG_KEY_0":   "core.worktree",
			"GIT_CONFIG_VALUE_0": decoy.dir,
		}},
		{"config_injection_encoding", map[string]string{
			"GIT_CONFIG_COUNT":   "1",
			"GIT_CONFIG_KEY_0":   "i18n.logOutputEncoding",
			"GIT_CONFIG_VALUE_0": "UTF-16",
		}},
		{"config_global_file", map[string]string{"GIT_CONFIG_GLOBAL": decoyConfig}},
		// Unconditional: on Windows git reads git_dir as GIT_DIR, elsewhere it must stay harmless
		{"lowercase_git_dir", map[string]string{"git_dir": filepath.Join(decoy.dir, ".git")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, value := range tc.env {
				t.Setenv(name, value)
			}

			for _, q := range questions {
				out, err := gitctx.CLI{}.Run(context.Background(), wanted.dir, q.args...)
				if err != nil {
					t.Errorf("Run(want, %s) failed: %v; the environment must not reach git", strings.Join(q.args, " "), err)
					continue
				}
				if got := trimAnswer(out); got != q.want {
					t.Errorf("Run(want, %s) = %q, want %q: the environment reached git and changed the answer the given directory holds",
						strings.Join(q.args, " "), got, q.want)
				}
			}

			// Not a reader question: the only answer GIT_WORK_TREE moves
			out, err := gitctx.CLI{}.Run(context.Background(), wanted.dir, "rev-parse", "--show-toplevel")
			if err != nil {
				t.Errorf("Run(want, rev-parse --show-toplevel) failed: %v", err)
			} else if got := trimAnswer(out); !samePath(got, wanted.dir) {
				t.Errorf("the working tree is %q, want %q: the environment moved it", got, wanted.dir)
			}
		})
	}
}

func TestCLIRunKeepsWhatIsNotGitsNamespace(t *testing.T) {
	r := newRepo(t)
	r.commit("file.txt", "content\n", "subject\n")

	const marker = "inherited-home-marker"
	home := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[glci \"test\"]\n\tmarker = "+marker+"\n"), 0o666); err != nil {
		t.Fatalf("writing the global configuration: %v", err)
	}
	// HOME and USERPROFILE both: either may be the one this git reads; empty XDG_CONFIG_HOME keeps the developer's config out
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", testfs.TempDir(t))

	out, err := gitctx.CLI{}.Run(context.Background(), r.dir, "config", "--get", "glci.test.marker")
	if err != nil {
		t.Fatalf("Run(config --get glci.test.marker) failed: %v; the global configuration under HOME was not read, so HOME did not reach git", err)
	}
	if got := trimAnswer(out); got != marker {
		t.Errorf("git answered %q, want %q: HOME is not in git's namespace and must be inherited", got, marker)
	}
}

func trimAnswer(out string) string {
	if i := strings.IndexByte(out, '\n'); i >= 0 {
		out = out[:i]
	}

	return strings.TrimRight(out, "\r")
}

func samePath(a, b string) bool {
	resolve := func(p string) string {
		p = filepath.FromSlash(p)
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}

		return filepath.Clean(p)
	}
	a, b = resolve(a), resolve(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}

	return a == b
}
