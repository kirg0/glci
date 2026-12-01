package exec

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

func TestParseWorkspaceMode(t *testing.T) {
	t.Parallel()
	valid := []struct {
		in   string
		want WorkspaceMode
	}{
		{"isolated", WorkspaceIsolated},
		{"shared", WorkspaceShared},
	}
	for _, c := range valid {
		got, err := ParseWorkspaceMode(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseWorkspaceMode(%q) = %q, %v; want %q, nil", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{"", "Isolated", "SHARED", " shared", "shared ", "isolated\n", "bind", "none", "shared,isolated"} {
		_, err := ParseWorkspaceMode(in)
		if err == nil {
			t.Errorf("ParseWorkspaceMode(%q) accepted", in)
			continue
		}
		msg := err.Error()
		for _, frag := range []string{"--workspace", strconv.Quote(in), "isolated", "shared"} {
			if !strings.Contains(msg, frag) {
				t.Errorf("ParseWorkspaceMode(%q) error %q lacks %q", in, msg, frag)
			}
		}
	}
}

func TestParseWorkspaceSource(t *testing.T) {
	t.Parallel()
	valid := []struct {
		in   string
		want WorkspaceSource
	}{
		{"head", SourceHead},
		{"worktree", SourceWorktree},
	}
	for _, c := range valid {
		got, err := ParseWorkspaceSource(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseWorkspaceSource(%q) = %q, %v; want %q, nil", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{"", "HEAD", "Worktree", " head", "head ", "worktree\n", "index", "dirty"} {
		_, err := ParseWorkspaceSource(in)
		if err == nil {
			t.Errorf("ParseWorkspaceSource(%q) accepted", in)
			continue
		}
		msg := err.Error()
		for _, frag := range []string{"--workspace-source", strconv.Quote(in), "head", "worktree"} {
			if !strings.Contains(msg, frag) {
				t.Errorf("ParseWorkspaceSource(%q) error %q lacks %q", in, msg, frag)
			}
		}
	}
}

func TestWorkspaceLabels(t *testing.T) {
	t.Parallel()
	modes := []struct {
		got  WorkspaceMode
		want string
	}{
		{WorkspaceIsolated, "isolated"},
		{WorkspaceShared, "shared"},
	}
	for _, c := range modes {
		if string(c.got) != c.want {
			t.Errorf("mode label = %q, want %q", c.got, c.want)
		}
	}
	sources := []struct {
		got  WorkspaceSource
		want string
	}{
		{SourceHead, "head"},
		{SourceWorktree, "worktree"},
	}
	for _, c := range sources {
		if string(c.got) != c.want {
			t.Errorf("source label = %q, want %q", c.got, c.want)
		}
	}
}

func TestConcurrency(t *testing.T) {
	t.Parallel()
	cases := []struct {
		mode WorkspaceMode
		req  int
		want int
		warn bool
		why  string
	}{
		{WorkspaceShared, 1, 1, false, "shared with 1 is already serial"},
		{WorkspaceShared, 4, 1, true, "shared forces 1"},
		{WorkspaceShared, 0, 1, true, "shared with 0 forces 1"},
		{WorkspaceIsolated, 1, 1, false, "isolated keeps 1"},
		{WorkspaceIsolated, 4, 4, false, "isolated keeps 4"},
		{WorkspaceIsolated, 0, 0, false, "isolated keeps 0"},
		{"", 4, 4, false, "empty mode is isolated"},
		{"", 1, 1, false, "empty mode is isolated"},
	}
	for _, c := range cases {
		got, err := Concurrency(c.mode, c.req)
		if got != c.want {
			t.Errorf("Concurrency(%q, %d) = %d, want %d (%s)", c.mode, c.req, got, c.want, c.why)
		}
		if (err != nil) != c.warn {
			t.Errorf("Concurrency(%q, %d) warning = %v, want warning %v (%s)", c.mode, c.req, err, c.warn, c.why)
		}
	}
}

func TestSharedWarnings(t *testing.T) {
	t.Parallel()
	jobs := []JobIsolation{
		{Job: "plain"},
		{Job: "build", ArtifactPaths: true, Dependencies: true, CachePolicy: true},
		{Job: "test", CachePolicy: true},
		{Job: "deploy", ArtifactPaths: true, CachePolicy: true},
		{Job: "lint"},
	}
	for _, mode := range []WorkspaceMode{WorkspaceIsolated, ""} {
		if got := SharedWarnings(mode, jobs); got != nil {
			t.Errorf("SharedWarnings(%q) = %v, want nil", mode, got)
		}
	}

	want := []struct{ job, key string }{
		{"build", "artifacts:paths"},
		{"build", "dependencies"},
		{"build", "cache:policy"},
		{"test", "cache:policy"},
		{"deploy", "artifacts:paths"},
		{"deploy", "cache:policy"},
	}
	got := SharedWarnings(WorkspaceShared, jobs)
	if len(got) != len(want) {
		t.Fatalf("SharedWarnings(shared) = %d warnings %v, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		msg := got[i].Error()
		if !strings.Contains(msg, w.job) || !strings.Contains(msg, w.key) {
			t.Errorf("warning %d = %q, want job %q and key %q", i, msg, w.job, w.key)
		}
		for _, other := range want {
			if other.job != w.job && strings.Contains(msg, other.job) && !strings.Contains(w.job, other.job) {
				t.Errorf("warning %d = %q mentions foreign job %q", i, msg, other.job)
			}
		}
	}
	if got := SharedWarnings(WorkspaceShared, nil); len(got) != 0 {
		t.Errorf("SharedWarnings(shared, nil) = %v, want none", got)
	}
	if got := SharedWarnings(WorkspaceShared, []JobIsolation{{Job: "a"}, {Job: "b"}}); len(got) != 0 {
		t.Errorf("SharedWarnings(shared, keyless jobs) = %v, want none", got)
	}
}

type snapshot map[string]string

func snap(t *testing.T, root string) snapshot {
	t.Helper()
	out := snapshot{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == ".git" {
			return fs.SkipDir
		}
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

const (
	uniName = "\u0444\u0430\u0439\u043b \u0441 \u043f\u0440\u043e\u0431\u0435\u043b\u043e\u043c.txt"
)

func dirtyRepo(t *testing.T) (repo, head string) {
	t.Helper()
	repo = filepath.Join(testfs.TempDir(t), "src")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "-c", "init.defaultBranch=main", "init", "-q")
	write(t, filepath.Join(repo, ".gitignore"), "*.log\nbuild-out/\n", 0o644)
	write(t, filepath.Join(repo, "unstaged.txt"), "base-unstaged\n", 0o644)
	write(t, filepath.Join(repo, "staged.txt"), "base-staged\n", 0o644)
	write(t, filepath.Join(repo, "deleted.txt"), "base-deleted\n", 0o644)
	write(t, filepath.Join(repo, "script.sh"), "#!/bin/sh\necho base\n", 0o755)
	git(t, repo, "add", "--chmod=+x", "script.sh")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "base")
	head = git(t, repo, "rev-parse", "HEAD")

	write(t, filepath.Join(repo, "unstaged.txt"), "dirty-unstaged\n", 0o644)
	write(t, filepath.Join(repo, "staged.txt"), "dirty-staged\n", 0o644)
	git(t, repo, "add", "staged.txt")
	write(t, filepath.Join(repo, "script.sh"), "#!/bin/sh\necho dirty\n", 0o755)
	if err := os.Remove(filepath.Join(repo, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "untracked.txt"), "untracked\n", 0o644)
	write(t, filepath.Join(repo, "deep", "er", "nested.txt"), "nested\n", 0o644)
	write(t, filepath.Join(repo, uniName), "unicode\n", 0o644)
	write(t, filepath.Join(repo, "debug.log"), "ignored\n", 0o644)
	write(t, filepath.Join(repo, "build-out", "x.bin"), "ignored\n", 0o644)
	return repo, head
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("read %s: %v", path, err)
	}
	return string(b)
}

func TestSharedReturnsRepoAndCreatesNothing(t *testing.T) {
	isolateGit(t)
	repo, _ := dirtyRepo(t)
	builds := filepath.Join(testfs.TempDir(t), "builds")
	before := snap(t, repo)
	status := git(t, repo, "status", "--porcelain=v1", "-uall")

	for _, s := range []GitStrategy{GitClone, GitFetch, GitNone, GitEmpty} {
		w := Workspace{Repo: repo, BuildsRoot: builds, Pipeline: 3, Job: "build", Strategy: s, Mode: WorkspaceShared}
		dir, err := w.Prepare(context.Background())
		if err != nil {
			t.Fatalf("strategy %q: Prepare error: %v", s, err)
		}
		if dir != repo || !filepath.IsAbs(dir) {
			t.Errorf("strategy %q: Prepare = %q, want absolute %q", s, dir, repo)
		}
		d, err := w.Dir()
		if err != nil || d != repo {
			t.Errorf("strategy %q: Dir() = %q, %v; want %q", s, d, err, repo)
		}
		if exists(builds) {
			t.Errorf("strategy %q: BuildsRoot %s created", s, builds)
		}
		if diff := cmp.Diff(before, snap(t, repo)); diff != "" {
			t.Errorf("strategy %q: working tree changed (-before +after):\n%s", s, diff)
		}
		if got := git(t, repo, "status", "--porcelain=v1", "-uall"); got != status {
			t.Errorf("strategy %q: git status changed:\n%s\nwant:\n%s", s, got, status)
		}
	}
}

func TestSharedGitEmptyKeepsEveryWorktreeFile(t *testing.T) {
	isolateGit(t)
	repo, _ := dirtyRepo(t)
	var want []string
	for p := range snap(t, repo) {
		if !strings.HasSuffix(p, "/") && p != "" {
			want = append(want, p)
		}
	}
	if len(want) < 8 {
		t.Fatalf("fixture too small: %v", want)
	}
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Job: "j", Strategy: GitEmpty, Mode: WorkspaceShared}
	if _, err := w.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, p := range want {
		if !exists(filepath.Join(repo, filepath.FromSlash(p))) {
			t.Errorf("GitEmpty + shared removed %s", p)
		}
	}
	if got := git(t, repo, "rev-parse", "--git-dir"); got != ".git" {
		t.Errorf("git dir = %q", got)
	}
}

func TestWorkspaceUnknownFieldValues(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 1)
	head := shas[0]
	for _, c := range []struct {
		name string
		w    Workspace
	}{
		{"mode", Workspace{Mode: "bind"}},
		{"mode case", Workspace{Mode: "Shared"}},
		{"source", Workspace{Source: "index"}},
		{"source case", Workspace{Source: "HEAD"}},
	} {
		w := c.w
		if w.Source == "" {
			w.Source = SourceHead
		}
		w.Repo, w.BuildsRoot, w.Pipeline, w.Job, w.Strategy, w.Revision = repo, filepath.Join(testfs.TempDir(t), "builds"), 1, "j", GitClone, head
		if _, err := w.Prepare(context.Background()); err == nil {
			t.Errorf("%s: Prepare accepted %+v", c.name, c.w)
		}
		if exists(w.BuildsRoot) {
			t.Errorf("%s: BuildsRoot created on rejected workspace", c.name)
		}
	}
}

func worktreeWS(repo, builds, head, job string) Workspace {
	return Workspace{Repo: repo, BuildsRoot: builds, Pipeline: 1, Job: job, Strategy: GitClone, Revision: head, Source: SourceWorktree}
}

func TestWorktreeSourceOverlay(t *testing.T) {
	isolateGit(t)
	repo, head := dirtyRepo(t)
	w := worktreeWS(repo, filepath.Join(testfs.TempDir(t), "builds"), head, "build")
	dir := prepare(t, w)

	present := map[string]string{
		"unstaged.txt":  "dirty-unstaged\n",
		"staged.txt":    "dirty-staged\n",
		"untracked.txt": "untracked\n",
		filepath.Join("deep", "er", "nested.txt"): "nested\n",
		uniName:      "unicode\n",
		".gitignore": "*.log\nbuild-out/\n",
		"script.sh":  "#!/bin/sh\necho dirty\n",
	}
	for name, want := range present {
		if got := readFile(t, filepath.Join(dir, name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"debug.log", "build-out", "deleted.txt"} {
		if exists(filepath.Join(dir, name)) {
			t.Errorf("%s present in job dir", name)
		}
	}
	if !exists(filepath.Join(dir, ".git")) {
		t.Fatalf("no .git in %s", dir)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD = %s, want %s", got, head)
	}
	if got := readFile(t, filepath.Join(repo, "unstaged.txt")); got != "dirty-unstaged\n" {
		t.Errorf("source repo mutated: unstaged.txt = %q", got)
	}
	if !exists(filepath.Join(repo, "debug.log")) {
		t.Errorf("source repo lost ignored file")
	}
}

func TestWorktreeSourcePreservesExecBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no POSIX execute bit on the filesystem")
	}
	isolateGit(t)
	repo, head := dirtyRepo(t)
	dir := prepare(t, worktreeWS(repo, filepath.Join(testfs.TempDir(t), "builds"), head, "build"))
	fi, err := os.Stat(filepath.Join(dir, "script.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("script.sh mode = %v, execute bit lost", fi.Mode())
	}
	if got := readFile(t, filepath.Join(dir, "script.sh")); got != "#!/bin/sh\necho dirty\n" {
		t.Errorf("script.sh = %q", got)
	}
}

func TestWorktreeSourceBuildsRootInsideRepo(t *testing.T) {
	isolateGit(t)
	repo, head := dirtyRepo(t)
	builds := filepath.Join(repo, ".glci", "builds")
	if strings.Contains(readFile(t, filepath.Join(repo, ".gitignore")), ".glci") {
		t.Fatal("fixture .gitignore must not list .glci")
	}

	first := prepare(t, worktreeWS(repo, builds, head, "first"))
	second := prepare(t, worktreeWS(repo, builds, head, "second"))
	for name, dir := range map[string]string{"first": first, "second": second} {
		if exists(filepath.Join(dir, ".glci", "builds")) {
			t.Errorf("%s job dir contains .glci/builds", name)
		}
		if got := readFile(t, filepath.Join(dir, "untracked.txt")); got != "untracked\n" {
			t.Errorf("%s: untracked.txt = %q", name, got)
		}
	}
	if !exists(first) {
		t.Errorf("first job dir vanished after second Prepare")
	}
}

func TestWorktreeSourceSymlinkKeptAsLink(t *testing.T) {
	isolateGit(t)
	repo, head := dirtyRepo(t)
	outside := filepath.Join(testfs.TempDir(t), "outside.txt")
	write(t, outside, "secret-outside\n", 0o644)
	const target = "../outside-target-marker"
	if err := os.Symlink(outside, filepath.Join(repo, "abs-link")); err != nil {
		t.Skipf("os.Symlink unavailable (Developer Mode off or no privilege): %v", err)
	}
	if err := os.Symlink(target, filepath.Join(repo, "rel-link")); err != nil {
		t.Skipf("os.Symlink unavailable: %v", err)
	}

	dir := prepare(t, worktreeWS(repo, filepath.Join(testfs.TempDir(t), "builds"), head, "build"))
	for _, name := range []string{"abs-link", "rel-link"} {
		want, err := os.Readlink(filepath.Join(repo, name))
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s copied as %v, want symlink", name, fi.Mode())
			continue
		}
		got, err := os.Readlink(p)
		if err != nil || got != want {
			t.Errorf("Readlink(%s) = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestWorktreeSourceRejectsForeignRevision(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 3)
	write(t, filepath.Join(repo, "dirty.txt"), "dirty\n", 0o644)
	builds := filepath.Join(testfs.TempDir(t), "builds")
	w := worktreeWS(repo, builds, shas[0], "build")
	if _, err := w.Prepare(context.Background()); err == nil {
		t.Fatal("worktree source with Revision != HEAD accepted")
	}
	if dir, _ := w.Dir(); exists(dir) {
		t.Errorf("job dir %s left after rejected Prepare", dir)
	}

	control := worktreeWS(repo, builds, shas[2], "build")
	dir := prepare(t, control)
	if got := readFile(t, filepath.Join(dir, "dirty.txt")); got != "dirty\n" {
		t.Errorf("control: dirty.txt = %q", got)
	}
}

func TestHeadSourceIgnoresDirt(t *testing.T) {
	isolateGit(t)
	for _, source := range []WorkspaceSource{SourceHead} {
		repo, head := dirtyRepo(t)
		w := worktreeWS(repo, filepath.Join(testfs.TempDir(t), "builds"), head, "build")
		w.Source = source
		dir := prepare(t, w)

		if got := git(t, dir, "rev-parse", "HEAD"); got != head {
			t.Errorf("source %q: HEAD = %s, want %s", source, got, head)
		}
		if got := git(t, dir, "status", "--porcelain=v1", "-uall"); got != "" {
			t.Errorf("source %q: job dir is dirty:\n%s", source, got)
		}
		want := map[string]string{
			"unstaged.txt": "base-unstaged\n",
			"staged.txt":   "base-staged\n",
			"deleted.txt":  "base-deleted\n",
			"script.sh":    "#!/bin/sh\necho base\n",
		}
		for name, content := range want {
			if got := readFile(t, filepath.Join(dir, name)); got != content {
				t.Errorf("source %q: %s = %q, want %q", source, name, got, content)
			}
		}
		for _, name := range []string{"untracked.txt", "deep", uniName, "debug.log", "build-out"} {
			if exists(filepath.Join(dir, name)) {
				t.Errorf("source %q: %s present", source, name)
			}
		}
	}
}

func TestWorktreeSourceEmptyStrategies(t *testing.T) {
	isolateGit(t)
	for _, s := range []GitStrategy{GitNone, GitEmpty} {
		repo, head := dirtyRepo(t)
		w := worktreeWS(repo, filepath.Join(testfs.TempDir(t), "builds"), head, "build")
		w.Strategy = s
		dir := prepare(t, w)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Errorf("strategy %q: job dir not empty: %v", s, names)
		}
	}
}

func TestWorktreeSourceFetchOverlaysFreshDirt(t *testing.T) {
	isolateGit(t)
	repo, head := dirtyRepo(t)
	w := worktreeWS(repo, filepath.Join(testfs.TempDir(t), "builds"), head, "build")
	w.Strategy = GitFetch
	dir := prepare(t, w)
	if got := readFile(t, filepath.Join(dir, "unstaged.txt")); got != "dirty-unstaged\n" {
		t.Fatalf("first Prepare: unstaged.txt = %q", got)
	}

	write(t, filepath.Join(repo, "unstaged.txt"), "dirtier-unstaged\n", 0o644)
	write(t, filepath.Join(repo, "second-run.txt"), "second\n", 0o644)

	again := prepare(t, w)
	if again != dir {
		t.Fatalf("fetch moved job dir: %q -> %q", dir, again)
	}
	if got := readFile(t, filepath.Join(dir, "unstaged.txt")); got != "dirtier-unstaged\n" {
		t.Errorf("unstaged.txt = %q, want fresh dirt", got)
	}
	if got := readFile(t, filepath.Join(dir, "second-run.txt")); got != "second\n" {
		t.Errorf("second-run.txt = %q", got)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD = %s, want %s", got, head)
	}
	if exists(filepath.Join(dir, "debug.log")) {
		t.Errorf("ignored file leaked on fetch")
	}
}

func TestZeroSourceInIsolatedIsError(t *testing.T) {
	isolateGit(t)
	repo, head := dirtyRepo(t)
	for _, mode := range []WorkspaceMode{"", WorkspaceIsolated} {
		builds := filepath.Join(testfs.TempDir(t), "builds")
		w := Workspace{Repo: repo, BuildsRoot: builds, Pipeline: 1, Job: "build", Strategy: GitClone, Revision: head, Mode: mode}
		_, err := w.Prepare(context.Background())
		if err == nil || !strings.Contains(err.Error(), "--workspace-source") {
			t.Errorf("mode %q: Prepare error = %v, want one naming --workspace-source", mode, err)
		}
		if exists(builds) {
			t.Errorf("mode %q: BuildsRoot created", mode)
		}
		w.Source = SourceHead
		prepare(t, w)
	}
}

func TestSharedIgnoresZeroSource(t *testing.T) {
	isolateGit(t)
	repo, _ := dirtyRepo(t)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Job: "build", Strategy: GitClone, Mode: WorkspaceShared}
	if dir := prepare(t, w); dir != repo {
		t.Errorf("Prepare = %q, want %q", dir, repo)
	}
}

func TestWorktreeSourceTakesExecBitFromIndex(t *testing.T) {
	isolateGit(t)
	repo := filepath.Join(testfs.TempDir(t), "src")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "-c", "init.defaultBranch=main", "init", "-q")
	write(t, filepath.Join(repo, "run.sh"), "#!/bin/sh\necho base\n", 0o644)
	write(t, filepath.Join(repo, "plain.txt"), "plain\n", 0o644)
	git(t, repo, "add", ".")
	git(t, repo, "update-index", "--chmod=+x", "run.sh")
	git(t, repo, "commit", "-q", "-m", "base")
	head := git(t, repo, "rev-parse", "HEAD")
	write(t, filepath.Join(repo, "run.sh"), "#!/bin/sh\necho edited\n", 0o644)
	write(t, filepath.Join(repo, "plain.txt"), "plain edited\n", 0o644)

	dir := prepare(t, worktreeWS(repo, filepath.Join(testfs.TempDir(t), "builds"), head, "build"))
	if got := readFile(t, filepath.Join(dir, "run.sh")); got != "#!/bin/sh\necho edited\n" {
		t.Errorf("run.sh = %q", got)
	}
	index := git(t, dir, "ls-files", "-s")
	for _, want := range []string{"100755 ", "100644 "} {
		if !strings.Contains(index, want) {
			t.Errorf("ls-files -s lacks %q:\n%s", want, index)
		}
	}
	for _, line := range strings.Split(index, "\n") {
		switch {
		case strings.HasSuffix(line, "	run.sh") && !strings.HasPrefix(line, "100755 "):
			t.Errorf("run.sh index mode: %s, want 100755", line)
		case strings.HasSuffix(line, "	plain.txt") && !strings.HasPrefix(line, "100644 "):
			t.Errorf("plain.txt index mode: %s, want 100644", line)
		}
	}
	if got := git(t, dir, "diff", "--summary"); strings.Contains(got, "mode change") {
		t.Errorf("mode changes in job dir:\n%s", got)
	}
}

func TestSharedBadRepo(t *testing.T) {
	isolateGit(t)
	base := testfs.TempDir(t)
	file := filepath.Join(base, "afile")
	write(t, file, "x", 0o644)
	for name, repo := range map[string]string{"missing": filepath.Join(base, "nope"), "file": file} {
		builds := filepath.Join(testfs.TempDir(t), "builds")
		w := Workspace{Repo: repo, BuildsRoot: builds, Pipeline: 1, Job: "build", Strategy: GitClone, Mode: WorkspaceShared}
		if _, err := w.Prepare(context.Background()); err == nil {
			t.Errorf("%s: Prepare accepted Repo %q", name, repo)
		}
		if _, err := w.Dir(); err == nil {
			t.Errorf("%s: Dir accepted Repo %q", name, repo)
		}
		if exists(builds) {
			t.Errorf("%s: BuildsRoot created", name)
		}
		if name == "missing" && exists(repo) {
			t.Errorf("missing Repo was created")
		}
	}
}
