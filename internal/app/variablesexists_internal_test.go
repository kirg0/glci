package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

func TestRunVariablesGivesIncludeRulesNoTreeWithoutGit(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	r := newRunVariables(context.Background(), root, LintOptions{NoGit: true, Environ: []string{}}, vars.Local{DefaultBranch: "main"})

	if got := r.include().Exists(); got != nil {
		t.Errorf("Exists() = %v under NoGit, want nil: every exists: clause is true with a reason", got)
	}
	if r.include().Changes == nil {
		t.Error("Changes is nil, want a producer that answers true for a pipeline without a diff")
	}
}

func TestRunVariablesGivesIncludeRulesTheCommittedTree(t *testing.T) {
	t.Parallel()

	skipWithoutRealGit(t)
	root := testfs.TempDir(t)
	nothing := filepath.Join(root, "no-such-gitconfig")
	git := func(args ...string) {
		t.Helper()

		cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false", "-c", "user.name=glci", "-c", "user.email=glci@example.invalid"}, args...)...)
		cmd.Dir = root
		cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "--initial-branch=main")
	if err := os.MkdirAll(filepath.Join(root, "ci"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ci", "committed.yml"), []byte("zzz: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "ci/committed.yml")
	git("commit", "-m", "the committed file")
	if err := os.WriteFile(filepath.Join(root, "ci", "untracked.yml"), []byte("zzz: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := newRunVariables(context.Background(), root, LintOptions{Environ: []string{}}, vars.Local{DefaultBranch: "main"})
	exists := r.include().Exists()
	if exists == nil {
		t.Fatal("Exists() = nil on a repository with a commit, want the tree of HEAD")
	}

	tests := []struct {
		name string
		path string
		want bool
	}{
		{name: "a committed file", path: "ci/committed.yml", want: true},
		{name: "a file git does not track", path: "ci/untracked.yml", want: false},
		{name: "a file nowhere", path: "ci/zzz-nowhere.yml", want: false},
	}
	for _, tt := range tests {
		got := exists.Eval(model.Exists{Paths: []string{tt.path}}, nil)
		if got.Satisfied != tt.want {
			t.Errorf("%s: exists %q = %v, want %v (reason %q)", tt.name, tt.path, got.Satisfied, tt.want, got.Reason)
		}
		if got.Satisfied && got.Match != rules.ExistsMatchExact {
			t.Errorf("%s: match = %v, want an exact match found in the tree, not the unseen answer", tt.name, got.Match)
		}
	}
}
