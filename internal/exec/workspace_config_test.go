package exec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

func userGitConfig(t *testing.T, body string) {
	t.Helper()
	cfg := filepath.Join(testfs.TempDir(t), "gitconfig")
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func TestWorkspaceCheckoutIgnoresUserLineEndings(t *testing.T) {
	tests := []struct {
		name   string
		config string
		attrs  bool
	}{
		{"autocrlf", "[core]\n\tautocrlf = true\n", false},
		{"eol with text attribute", "[core]\n\teol = crlf\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateGit(t)
			repo, _ := newSource(t, "src", 1)
			if tt.attrs {
				if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.txt text\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				git(t, repo, "add", ".gitattributes")
				git(t, repo, "commit", "-q", "-m", "attributes")
			}
			if err := os.WriteFile(filepath.Join(repo, "x.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			git(t, repo, "add", "x.txt")
			git(t, repo, "commit", "-q", "-m", "x")

			w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitFetch}

			control := filepath.Join(testfs.TempDir(t), "control")
			userGitConfig(t, tt.config)
			git(t, filepath.Dir(control), "clone", "-q", repo, control)
			if got := readFile(t, filepath.Join(control, "x.txt")); !strings.Contains(got, "\r\n") {
				t.Fatalf("control clone with the user config kept LF (%q): the fixture proves nothing", got)
			}

			dir := prepare(t, w)
			if got := readFile(t, filepath.Join(dir, "x.txt")); got != "one\ntwo\n" {
				t.Errorf("after clone x.txt = %q, want LF", got)
			}

			if err := os.WriteFile(filepath.Join(repo, "y.txt"), []byte("three\nfour\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			git(t, repo, "add", "y.txt")
			git(t, repo, "commit", "-q", "-m", "y")
			prepare(t, w)
			for name, want := range map[string]string{"x.txt": "one\ntwo\n", "y.txt": "three\nfour\n"} {
				if got := readFile(t, filepath.Join(dir, name)); got != want {
					t.Errorf("after fetch %s = %q, want %q", name, got, want)
				}
			}
		})
	}
}

func TestWorkspaceCleanFlagsWithoutForceFailAsGitDefaults(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	userGitConfig(t, "[clean]\n\trequireForce = false\n")

	w := cleanWorkspace(repo, []string{"-dx"})
	prepare(t, Workspace{Repo: repo, BuildsRoot: w.BuildsRoot, Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitFetch})
	_, err := w.Prepare(context.Background())
	if err == nil || !strings.Contains(err.Error(), "requireForce") {
		t.Fatalf("Prepare with -dx under clean.requireForce=false error = %v, want git clean refusing with requireForce", err)
	}

	w = cleanWorkspace(repo, []string{"-ffdx"})
	if _, err := w.Prepare(context.Background()); err != nil {
		t.Errorf("control: Prepare with -ffdx error = %v", err)
	}
}

func TestWorktreeOverlayKeepsTheUserLineEndingConfig(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 1)
	head := git(t, repo, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "f1.txt"), []byte("f1.txt\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	userGitConfig(t, "[core]\n\tautocrlf = true\n")
	if got := git(t, repo, "diff", "--stat"); got != "" {
		t.Fatalf("source diff under autocrlf = %q, want empty: the fixture proves nothing", got)
	}

	w := worktreeWS(repo, filepath.Join(testfs.TempDir(t), "builds"), head, "build")
	dir := prepare(t, w)
	if got := readFile(t, filepath.Join(dir, "f1.txt")); got != "f1.txt\n" {
		t.Errorf("f1.txt = %q, want LF from the index, not overlaid", got)
	}
}
