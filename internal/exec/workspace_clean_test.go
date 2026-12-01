package exec

import (
	"context"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

func TestParseCleanFlags(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"empty defaults to ffdx", "", []string{"-ffdx"}},
		{"none disables", "none", nil},
		{"several words", "-ffdx -e keep", []string{"-ffdx", "-e", "keep"}},
		{"blank is empty", "  ", nil},
		{"quotes are not interpreted", "'-f -d'", []string{"'-f", "-d'"}},
	}
	for _, tt := range tests {
		got := ParseCleanFlags(tt.in)
		if len(got) == 0 && len(tt.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: ParseCleanFlags(%q) = %q, want %q", tt.name, tt.in, got, tt.want)
		}
	}
}

func TestParseSubmoduleStrategy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in      string
		want    SubmoduleStrategy
		wantErr bool
	}{
		{"", "none", false},
		{"none", "none", false},
		{"normal", "normal", false},
		{"recursive", "recursive", false},
		{"Normal", "", true},
		{"RECURSIVE", "", true},
		{"foo", "", true},
		{" normal", "", true},
	}
	for _, tt := range tests {
		got, err := ParseSubmoduleStrategy(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParseSubmoduleStrategy(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if !tt.wantErr && got != tt.want {
			t.Errorf("ParseSubmoduleStrategy(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSubmoduleStrategyValues(t *testing.T) {
	t.Parallel()
	tests := []struct {
		got  SubmoduleStrategy
		want string
	}{
		{SubmoduleNone, "none"},
		{SubmoduleNormal, "normal"},
		{SubmoduleRecursive, "recursive"},
	}
	for _, tt := range tests {
		if string(tt.got) != tt.want {
			t.Errorf("constant = %q, want %q", tt.got, tt.want)
		}
	}
}

func cleanWorkspace(repo string, flags []string) Workspace {
	return Workspace{Repo: repo, BuildsRoot: filepath.Join(filepath.Dir(repo), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitFetch, CleanFlags: flags}
}

func TestPrepareFetchCleanFlags(t *testing.T) {
	tests := []struct {
		name          string
		flags         string
		wantUntracked bool
		wantIgnored   bool
	}{
		{"default ffdx removes both", "", false, false},
		{"none keeps both", "none", true, true},
		{"ffd keeps ignored only", "-ffd", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateGit(t)
			repo, _ := newSource(t, "src", 2)
			if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("ignored.log\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			git(t, repo, "add", ".gitignore")
			git(t, repo, "commit", "-q", "-m", "ignore")
			w := cleanWorkspace(repo, ParseCleanFlags(tt.flags))
			dir := prepare(t, w)
			writeMarker(t, dir, "untracked.txt")
			writeMarker(t, dir, "ignored.log")
			if err := os.WriteFile(filepath.Join(dir, "f1.txt"), []byte("edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			prepare(t, w)
			if got := exists(filepath.Join(dir, "untracked.txt")); got != tt.wantUntracked {
				t.Errorf("untracked.txt exists = %v, want %v", got, tt.wantUntracked)
			}
			if got := exists(filepath.Join(dir, "ignored.log")); got != tt.wantIgnored {
				t.Errorf("ignored.log exists = %v, want %v", got, tt.wantIgnored)
			}
			if got := git(t, dir, "status", "--porcelain", "--", "f1.txt"); got != "" {
				t.Errorf("tracked file f1.txt still modified: %q", got)
			}
		})
	}
}

func TestPrepareCleanKeepsWorktreeOverlay(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	writeMarker(t, repo, "overlay-untracked.txt")
	if err := os.WriteFile(filepath.Join(repo, "f1.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, strategy := range []GitStrategy{GitClone, GitFetch} {
		w := cleanWorkspace(repo, ParseCleanFlags(""))
		w.Source = SourceWorktree
		w.Strategy = strategy
		w.Pipeline = 5
		dir := prepare(t, w)
		if !exists(filepath.Join(dir, "overlay-untracked.txt")) {
			t.Errorf("%s: overlay untracked file erased by clean", strategy)
		}
		got, err := os.ReadFile(filepath.Join(dir, "f1.txt"))
		if err != nil || string(got) != "dirty\n" {
			t.Errorf("%s: f1.txt = %q, %v; want overlaid dirty content", strategy, got, err)
		}
	}
}

type submoduleFixture struct {
	repo   string
	aSha   string
	bSha   string
	aLater string
}

func newSubmoduleFixture(t *testing.T) submoduleFixture {
	t.Helper()
	base := testfs.TempDir(t)
	bOrigin := filepath.Join(base, "b-origin")
	initRepo(t, bOrigin, 1, "b")
	aOrigin := filepath.Join(base, "a-origin")
	initRepo(t, aOrigin, 1, "a")
	git(t, aOrigin, "-c", "protocol.file.allow=always", "submodule", "add", "-q", bOrigin, "B")
	git(t, aOrigin, "commit", "-q", "-m", "add B")
	repo := filepath.Join(base, "src")
	initRepo(t, repo, 1, "s")
	git(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", aOrigin, "A")
	git(t, repo, "-c", "protocol.file.allow=always", "submodule", "update", "--init", "--recursive", "-q")
	git(t, repo, "commit", "-q", "-m", "add A")

	f := submoduleFixture{
		repo: repo,
		aSha: git(t, filepath.Join(repo, "A"), "rev-parse", "HEAD"),
		bSha: git(t, filepath.Join(repo, "A", "B"), "rev-parse", "HEAD"),
	}
	f.aLater = commitFile(t, filepath.Join(repo, "A"), "later.txt")

	if err := os.RemoveAll(aOrigin); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(bOrigin); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPrepareSubmodules(t *testing.T) {
	tests := []struct {
		strategy SubmoduleStrategy
		wantA    bool
		wantB    bool
	}{
		{SubmoduleNone, false, false},
		{SubmoduleNormal, true, false},
		{SubmoduleRecursive, true, true},
	}
	for _, tt := range tests {
		for _, gs := range []GitStrategy{GitClone, GitFetch} {
			t.Run(string(tt.strategy)+"/"+string(gs), func(t *testing.T) {
				isolateGit(t)
				f := newSubmoduleFixture(t)
				w := Workspace{Repo: f.repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: gs, Submodules: tt.strategy}
				dir := prepare(t, w)
				if gs == GitFetch {
					dir = prepare(t, w)
				}
				aDir := filepath.Join(dir, "A")
				bDir := filepath.Join(aDir, "B")

				if got := exists(filepath.Join(aDir, "a1.txt")); got != tt.wantA {
					t.Errorf("A/a1.txt exists = %v, want %v", got, tt.wantA)
				}
				if !tt.wantA {
					entries, err := os.ReadDir(aDir)
					if err != nil || len(entries) != 0 {
						t.Errorf("A has %d entries, err %v; want empty directory", len(entries), err)
					}
				}
				if got := exists(filepath.Join(bDir, "b1.txt")); got != tt.wantB {
					t.Errorf("A/B/b1.txt exists = %v, want %v", got, tt.wantB)
				}
				if tt.wantB {
					if got := git(t, bDir, "rev-parse", "HEAD"); got != f.bSha {
						t.Errorf("B HEAD = %s, want gitlink commit %s", got, f.bSha)
					}
				}
				if tt.wantA {
					if got := git(t, aDir, "rev-parse", "HEAD"); got != f.aSha {
						t.Errorf("A HEAD = %s, want gitlink commit %s (source A is at %s)", got, f.aSha, f.aLater)
					}
					if exists(filepath.Join(aDir, "later.txt")) {
						t.Errorf("A carries commit past the gitlink")
					}
				}
			})
		}
	}
}

func TestPrepareFetchCleansSubmodules(t *testing.T) {
	isolateGit(t)
	f := newSubmoduleFixture(t)
	w := Workspace{Repo: f.repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitFetch, Submodules: SubmoduleRecursive}
	dir := prepare(t, w)
	aDir := filepath.Join(dir, "A")
	writeMarker(t, aDir, "stale.txt")
	writeMarker(t, filepath.Join(aDir, "B"), "stale-b.txt")
	if err := os.WriteFile(filepath.Join(aDir, "a1.txt"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	prepare(t, w)
	for _, p := range []string{"stale.txt", filepath.Join("B", "stale-b.txt")} {
		if exists(filepath.Join(aDir, p)) {
			t.Errorf("%s survived submodule clean", p)
		}
	}
	if got := git(t, aDir, "status", "--porcelain", "--", "a1.txt"); got != "" {
		t.Errorf("submodule a1.txt still modified: %q", got)
	}
}

func TestPrepareSubmoduleNotInitializedInSource(t *testing.T) {
	isolateGit(t)
	f := newSubmoduleFixture(t)
	bare := filepath.Join(testfs.TempDir(t), "plain")
	git(t, filepath.Dir(bare), "clone", "-q", f.repo, bare)
	if exists(filepath.Join(bare, "A", "a1.txt")) {
		t.Fatal("fixture: plain clone must not populate the submodule")
	}
	for _, s := range []SubmoduleStrategy{SubmoduleNormal, SubmoduleRecursive} {
		w := Workspace{Repo: bare, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Submodules: s}
		_, err := w.Prepare(context.Background())
		if err == nil {
			t.Errorf("%s: Prepare succeeded on uninitialized submodule", s)
			continue
		}
		if !strings.Contains(err.Error(), "git submodule update --init") {
			t.Errorf("%s: error %q lacks hint \"git submodule update --init\"", s, err)
		}
	}
}

func TestPrepareSubmodulePathEscapesRepo(t *testing.T) {
	t.Run("dotdot in gitmodules", func(t *testing.T) {
		isolateGit(t)
		f := newSubmoduleFixture(t)
		git(t, f.repo, "config", "-f", ".gitmodules", "submodule.A.path", "../outside")
		git(t, f.repo, "add", ".gitmodules")
		git(t, f.repo, "commit", "-q", "-m", "hostile path")
		w := Workspace{Repo: f.repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Submodules: SubmoduleRecursive}
		dir, err := w.Prepare(context.Background())
		if err == nil {
			t.Fatalf("Prepare = %q, want error for .. submodule path", dir)
		}
	})

	t.Run("symlink outside repo", func(t *testing.T) {
		isolateGit(t)
		f := newSubmoduleFixture(t)
		outside := filepath.Join(filepath.Dir(f.repo), "outside-sub")
		git(t, filepath.Dir(f.repo), "clone", "-q", filepath.Join(f.repo, "A"), outside)
		if err := os.RemoveAll(filepath.Join(f.repo, "A")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(f.repo, "A")); err != nil {
			t.Skipf("os.Symlink unavailable (Developer Mode off or no privilege): %v", err)
		}
		w := Workspace{Repo: f.repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Submodules: SubmoduleNormal}
		dir, err := w.Prepare(context.Background())
		if err == nil {
			t.Fatalf("Prepare = %q, want error for submodule symlinked outside the repo", dir)
		}
	})
}

func TestPrepareNoneEmptySkipCleanAndSubmodules(t *testing.T) {
	t.Parallel()
	for _, s := range []GitStrategy{GitNone, GitEmpty} {
		root := filepath.Join(testfs.TempDir(t), "builds")
		w := Workspace{Repo: filepath.Join(testfs.TempDir(t), "absent"), BuildsRoot: root, Pipeline: 1, Source: SourceHead, Job: "build", Strategy: s, CleanFlags: ParseCleanFlags(""), Submodules: SubmoduleRecursive}
		dir := prepare(t, w)
		writeMarker(t, dir, "keep.me")
		prepare(t, w)
		wantKept := s == GitNone
		if got := exists(filepath.Join(dir, "keep.me")); got != wantKept {
			t.Errorf("%s: marker exists = %v, want %v", s, got, wantKept)
		}
		if exists(filepath.Join(dir, ".git")) {
			t.Errorf("%s: .git appeared in workspace", s)
		}
	}
}

func TestPrepareSharedNeverCleansUserTree(t *testing.T) {
	isolateGit(t)
	f := newSubmoduleFixture(t)
	writeMarker(t, f.repo, "user-untracked.txt")
	root := filepath.Join(testfs.TempDir(t), "builds")
	for _, gs := range []GitStrategy{GitClone, GitFetch} {
		w := Workspace{Repo: f.repo, BuildsRoot: root, Pipeline: 1, Mode: WorkspaceShared, Source: SourceHead, Job: "build", Strategy: gs, CleanFlags: ParseCleanFlags(""), Submodules: SubmoduleRecursive}
		before := git(t, f.repo, "status", "--porcelain")
		if _, err := w.Prepare(context.Background()); err != nil {
			t.Fatalf("%s: Prepare: %v", gs, err)
		}
		if !exists(filepath.Join(f.repo, "user-untracked.txt")) {
			t.Errorf("%s: shared mode cleaned the user's working tree", gs)
		}
		if after := git(t, f.repo, "status", "--porcelain"); after != before {
			t.Errorf("%s: git status changed: %q -> %q", gs, before, after)
		}
		if exists(filepath.Join(f.repo, "A", "later.txt")) == false {
			t.Errorf("%s: user's submodule checkout was reset", gs)
		}
	}
}

func TestPrepareUnknownSubmoduleStrategy(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 1)
	tests := []struct {
		strategy GitStrategy
		wantErr  bool
	}{
		{GitClone, true},
		{GitFetch, true},
		{GitNone, false},
		{GitEmpty, false},
	}
	for _, tt := range tests {
		root := filepath.Join(testfs.TempDir(t), "builds")
		w := Workspace{Repo: repo, BuildsRoot: root, Pipeline: 1, Source: SourceHead, Job: "build", Strategy: tt.strategy, Submodules: "Recursive"}
		dir, err := w.Prepare(context.Background())
		if tt.wantErr {
			if err == nil {
				t.Errorf("%s: Prepare = %q, want error for unknown Submodules", tt.strategy, dir)
			}
			if exists(root) {
				t.Errorf("%s: BuildsRoot created on failure", tt.strategy)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: Prepare error: %v, want success (submodules forced to none)", tt.strategy, err)
			continue
		}
		if !exists(dir) {
			t.Errorf("%s: workspace dir %q not created", tt.strategy, dir)
		}
	}
}

func TestPrepareSubmoduleGlobPathIsLiteral(t *testing.T) {
	isolateGit(t)
	base := testfs.TempDir(t)
	origin := filepath.Join(base, "origin")
	initRepo(t, origin, 1, "g")
	repo := filepath.Join(base, "src")
	initRepo(t, repo, 1, "s")
	if err := osexecGit(repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", origin, "v[1]"); err != nil {
		t.Skipf("git refuses glob characters in submodule path: %v", err)
	}
	git(t, repo, "commit", "-q", "-m", "add glob submodule")
	if err := os.RemoveAll(origin); err != nil {
		t.Fatal(err)
	}
	for _, gs := range []GitStrategy{GitClone, GitFetch} {
		w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: gs, Submodules: SubmoduleNormal}
		dir := prepare(t, w)
		if !exists(filepath.Join(dir, "v[1]", "g1.txt")) {
			t.Errorf("%s: submodule v[1] not populated", gs)
		}
	}
}

func TestPrepareSubmoduleNameMappedToTwoPaths(t *testing.T) {
	isolateGit(t)
	f := newSubmoduleFixture(t)
	git(t, f.repo, "config", "-f", ".gitmodules", "--add", "submodule.A.path", "elsewhere")
	git(t, f.repo, "add", ".gitmodules")
	git(t, f.repo, "commit", "-q", "-m", "second path for A")
	for _, s := range []SubmoduleStrategy{SubmoduleNormal, SubmoduleRecursive} {
		w := Workspace{Repo: f.repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Submodules: s}
		dir, err := w.Prepare(context.Background())
		if err == nil {
			t.Errorf("%s: Prepare = %q, want error for one name mapped to two paths", s, dir)
			continue
		}
		if !strings.Contains(err.Error(), "maps submodule") {
			t.Errorf("%s: error %q lacks \"maps submodule\"", s, err)
		}
	}
}

func osexecGit(dir string, args ...string) error {
	cmd := osexec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}
