package exec

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kiril/glci/internal/testfs"
)

func TestParseGitStrategy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in      string
		want    GitStrategy
		wantErr string
	}{
		{in: "", want: GitClone},
		{in: "clone", want: GitClone},
		{in: "fetch", want: GitFetch},
		{in: "none", want: GitNone},
		{in: "empty", want: GitEmpty},
		{in: "foo", want: GitClone, wantErr: `GIT_STRATEGY: expected either 'clone', 'fetch', 'none' or 'empty' got "foo", using default value 'clone'`},
		{in: " clone", want: GitClone, wantErr: `GIT_STRATEGY: expected either 'clone', 'fetch', 'none' or 'empty' got " clone", using default value 'clone'`},
		{in: "clone ", want: GitClone, wantErr: `GIT_STRATEGY: expected either 'clone', 'fetch', 'none' or 'empty' got "clone ", using default value 'clone'`},
		{in: "CLONE", want: GitClone, wantErr: `GIT_STRATEGY: expected either 'clone', 'fetch', 'none' or 'empty' got "CLONE", using default value 'clone'`},
		{in: "Fetch", want: GitClone, wantErr: `GIT_STRATEGY: expected either 'clone', 'fetch', 'none' or 'empty' got "Fetch", using default value 'clone'`},
		{in: "clone,fetch", want: GitClone, wantErr: `GIT_STRATEGY: expected either 'clone', 'fetch', 'none' or 'empty' got "clone,fetch", using default value 'clone'`},
	}
	for _, tc := range tests {
		got, err := ParseGitStrategy(tc.in)
		if got != tc.want {
			t.Errorf("ParseGitStrategy(%q) = %q, want %q", tc.in, got, tc.want)
		}
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("ParseGitStrategy(%q) error: %v", tc.in, err)
		case tc.wantErr != "" && err == nil:
			t.Errorf("ParseGitStrategy(%q) error = nil, want %q", tc.in, tc.wantErr)
		case tc.wantErr != "" && err.Error() != tc.wantErr:
			t.Errorf("ParseGitStrategy(%q) error = %q, want %q", tc.in, err, tc.wantErr)
		}
	}
}

func TestGitStrategyLabels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		got  GitStrategy
		want string
	}{
		{GitClone, "clone"},
		{GitFetch, "fetch"},
		{GitNone, "none"},
		{GitEmpty, "empty"},
	}
	for _, tc := range tests {
		if string(tc.got) != tc.want {
			t.Errorf("strategy constant = %q, want %q", tc.got, tc.want)
		}
	}
}

func TestParseGitDepth(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want int
	}{
		{in: "", want: 0},
		{in: "0", want: 0},
		{in: "1", want: 1},
		{in: "3", want: 3},
		{in: "50", want: 50},
		{in: "10abc", want: 10},
		{in: "abc", want: 0},
		{in: "-5", want: 0},
		{in: "-1", want: 0},
		{in: " 7", want: 7},
		{in: "+4", want: 4},
		{in: "1_0", want: 10},
		{in: "1.5", want: 1},
	}
	for _, tc := range tests {
		if got := ParseGitDepth(tc.in); got != tc.want {
			t.Errorf("ParseGitDepth(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	if got := ParseGitDepth("99999999999999999999999999"); got <= 0 {
		t.Errorf("ParseGitDepth(huge) = %d, want positive", got)
	}
}

var hostileJobNames = []string{
	"../../etc",
	"..",
	".",
	"a/b",
	`a\b`,
	"C:x",
	"CON",
	"con",
	"nul",
	"NUL",
	"COM1",
	"lpt9",
	"aux.txt",
	"",
	"   ",
	"a\x00b",
	"a\nb\r\tc\x1b[0m",
	"\u0441\u0431\u043e\u0440\u043a\u0430-\u043b\u0438\u043d\u0443\u043a\u0441",
	"build 🚀",
	"trailing.",
	"trailing ",
	"job: [linux, amd64]",
	"-rf",
	strings.Repeat("very-long-job-name-", 200),
	strings.Repeat("\u044f", 5000),
}

var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

var jobDirShape = regexp.MustCompile(`^[a-z0-9-]+-[0-9a-f]{12}$`)

func TestJobDirNameDeterministic(t *testing.T) {
	t.Parallel()
	for _, name := range hostileJobNames {
		if a, b := JobDirName(name), JobDirName(name); a != b {
			t.Errorf("JobDirName(%q) differs between calls: %q vs %q", name, a, b)
		}
	}
}

func TestJobDirNameInjective(t *testing.T) {
	t.Parallel()
	pairs := [][2]string{
		{"a b", "a-b"},
		{"Build", "build"},
		{"job: [linux, amd64]", "job: [linux, arm64]"},
		{"", " "},
		{"a/b", "a-b"},
		{"a/b", `a\b`},
		{"\u0441\u0431\u043e\u0440\u043a\u0430", "\u0441\u0431\u043e\u0440\u043a\u04302"},
		{strings.Repeat("x", 100) + "1", strings.Repeat("x", 100) + "2"},
	}
	for _, p := range pairs {
		if a, b := JobDirName(p[0]), JobDirName(p[1]); a == b {
			t.Errorf("JobDirName(%q) == JobDirName(%q) == %q", p[0], p[1], a)
		}
	}
	seen := map[string]string{}
	for _, name := range hostileJobNames {
		dir := JobDirName(name)
		if prev, ok := seen[dir]; ok && prev != name {
			t.Errorf("JobDirName collision: %q and %q -> %q", prev, name, dir)
		}
		seen[dir] = name
	}
}

func TestJobDirNameSafe(t *testing.T) {
	t.Parallel()
	for _, name := range hostileJobNames {
		got := JobDirName(name)
		if !jobDirShape.MatchString(got) {
			t.Errorf("JobDirName(%q) = %q, want shape %s", name, got, jobDirShape)
		}
		if strings.ContainsAny(got, `/\:`) || strings.Contains(got, "..") {
			t.Errorf("JobDirName(%q) = %q contains a separator, colon or dot-dot", name, got)
		}
		if windowsReserved[strings.ToUpper(got)] {
			t.Errorf("JobDirName(%q) = %q is a reserved Windows name", name, got)
		}
		if len(got) > 64 {
			t.Errorf("JobDirName(%q) length %d, want <= 64", name, len(got))
		}
		if filepath.Base(got) != got || filepath.IsAbs(got) || filepath.VolumeName(got) != "" {
			t.Errorf("JobDirName(%q) = %q is not a single path component", name, got)
		}
	}
}

func TestWorkspaceDirStaysUnderRoot(t *testing.T) {
	t.Parallel()
	root := filepath.Join(testfs.TempDir(t), "builds")
	for _, name := range hostileJobNames {
		w := Workspace{BuildsRoot: root, Pipeline: 42, Source: SourceHead, Job: name}
		got, err := w.Dir()
		if err != nil {
			t.Errorf("Dir() for job %q error: %v", name, err)
			continue
		}
		want := filepath.Join(root, "42", JobDirName(name))
		if got != want {
			t.Errorf("Dir() for job %q = %q, want %q", name, got, want)
		}
		rel, err := filepath.Rel(root, got)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			t.Errorf("Dir() for job %q = %q escapes root %q (rel %q, err %v)", name, got, root, rel, err)
		}
	}
}

func isolateGit(t *testing.T) {
	t.Helper()
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skipf("git not in PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "glci test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "glci test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := osexec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitFile(t *testing.T, repo, name string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", name)
	git(t, repo, "commit", "-q", "-m", "add "+name)
	return git(t, repo, "rev-parse", "HEAD")
}

func initRepo(t *testing.T, repo string, commits int, prefix string) []string {
	t.Helper()
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "-c", "init.defaultBranch=main", "init", "-q")
	var shas []string
	for i := 1; i <= commits; i++ {
		shas = append(shas, commitFile(t, repo, prefix+strconv.Itoa(i)+".txt"))
	}
	return shas
}

func newSource(t *testing.T, dirName string, commits int) (string, []string) {
	t.Helper()
	repo := filepath.Join(testfs.TempDir(t), dirName)
	return repo, initRepo(t, repo, commits, "f")
}

func prepare(t *testing.T, w Workspace) string {
	t.Helper()
	dir, err := w.Prepare(context.Background())
	if err != nil {
		t.Fatalf("Prepare(%+v) error: %v", w, err)
	}
	want, err := w.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if dir != want {
		t.Errorf("Prepare returned %q, Dir() is %q", dir, want)
	}
	return dir
}

func writeMarker(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("marker"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestPrepareClone(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 3)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone}

	dir := prepare(t, w)
	if !exists(filepath.Join(dir, ".git")) {
		t.Fatalf("no .git in %s", dir)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != shas[2] {
		t.Errorf("HEAD = %s, want %s", got, shas[2])
	}
	if got := git(t, dir, "rev-parse", "--is-shallow-repository"); got != "false" {
		t.Errorf("is-shallow = %s, want false", got)
	}
	if got := git(t, dir, "rev-list", "--count", "HEAD"); got != "3" {
		t.Errorf("history length = %s, want 3", got)
	}
	if !exists(filepath.Join(dir, "f3.txt")) {
		t.Errorf("tracked file missing from checkout")
	}
}

func TestPrepareCloneReplacesExistingDir(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 2)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone}
	dir, err := w.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeMarker(t, dir, "stale.txt")

	prepare(t, w)
	if exists(filepath.Join(dir, "stale.txt")) {
		t.Errorf("stale file survived clone")
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != shas[1] {
		t.Errorf("HEAD = %s, want %s", got, shas[1])
	}
}

func TestPrepareCloneRevision(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 3)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Revision: shas[0]}

	dir := prepare(t, w)
	if got := git(t, dir, "rev-parse", "HEAD"); got != shas[0] {
		t.Errorf("HEAD = %s, want %s", got, shas[0])
	}
	if exists(filepath.Join(dir, "f2.txt")) {
		t.Errorf("file of a later commit present in checkout of the first commit")
	}
	if !exists(filepath.Join(dir, "f1.txt")) {
		t.Errorf("file of the first commit missing")
	}
}

func TestPrepareCloneDepth(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 4)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Depth: 2}

	dir := prepare(t, w)
	if got := git(t, dir, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Errorf("is-shallow = %s, want true", got)
	}
	if got := git(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Errorf("history length = %s, want 2", got)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != shas[3] {
		t.Errorf("HEAD = %s, want %s", got, shas[3])
	}
}

func TestPrepareCloneSpaceInRepoPath(t *testing.T) {
	isolateGit(t)
	for _, depth := range []int{0, 1} {
		repo, shas := newSource(t, "my source repo", 2)
		w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds dir"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Depth: depth}

		dir := prepare(t, w)
		if got := git(t, dir, "rev-parse", "HEAD"); got != shas[1] {
			t.Errorf("depth %d: HEAD = %s, want %s", depth, got, shas[1])
		}
		wantShallow := strconv.FormatBool(depth > 0)
		if got := git(t, dir, "rev-parse", "--is-shallow-repository"); got != wantShallow {
			t.Errorf("depth %d: is-shallow = %s, want %s", depth, got, wantShallow)
		}
	}
}

func TestPrepareCloneFailureLeavesNoDir(t *testing.T) {
	isolateGit(t)
	missing := filepath.Join(testfs.TempDir(t), "no-such-repo")
	w := Workspace{Repo: missing, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone}
	if dir, err := w.Prepare(context.Background()); err == nil {
		t.Fatalf("Prepare of a missing repo = %q, want error", dir)
	}
	dir, err := w.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if exists(dir) {
		t.Errorf("half-made clone left at %s", dir)
	}
}

func TestPrepareCloneBadRevisionLeavesNoDir(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 1)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Revision: strings.Repeat("0", 40)}
	if dir, err := w.Prepare(context.Background()); err == nil {
		t.Fatalf("Prepare with an unknown revision = %q, want error", dir)
	}
	dir, err := w.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if exists(dir) {
		t.Errorf("half-made clone left at %s", dir)
	}
}

func TestPrepareFetchReusesTarget(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitFetch}

	dir := prepare(t, w)
	writeMarker(t, dir, "untracked.marker")
	newSha := commitFile(t, repo, "f3.txt")

	if got := prepare(t, w); got != dir {
		t.Errorf("second Prepare = %q, want %q", got, dir)
	}
	if !exists(filepath.Join(dir, "untracked.marker")) {
		t.Errorf("marker lost: directory was recloned instead of reused")
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != newSha {
		t.Errorf("HEAD = %s, want new commit %s", got, newSha)
	}
	if !exists(filepath.Join(dir, "f3.txt")) {
		t.Errorf("new commit's file missing from workspace")
	}
}

func TestPrepareFetchTakesOverNewestEarlierPipeline(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	root := filepath.Join(testfs.TempDir(t), "builds")
	base := Workspace{Repo: repo, BuildsRoot: root, Source: SourceHead, Job: "build", Strategy: GitClone}

	dirs := map[int]string{}
	for _, p := range []int{9, 10} {
		w := base
		w.Pipeline = p
		dirs[p] = prepare(t, w)
		writeMarker(t, dirs[p], "from-"+strconv.Itoa(p))
	}
	otherJob := base
	otherJob.Pipeline = 10
	otherJob.Job = "other"
	otherDir := prepare(t, otherJob)

	jobDir := JobDirName("build")
	latest := filepath.Join(root, "latest", jobDir)
	future := filepath.Join(root, "12", jobDir)
	for _, d := range []string{latest, future} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		writeMarker(t, d, "decoy")
	}

	newSha := commitFile(t, repo, "f3.txt")
	w := base
	w.Pipeline = 11
	w.Strategy = GitFetch
	dir := prepare(t, w)

	if !exists(filepath.Join(dir, "from-10")) {
		t.Errorf("marker of pipeline 10 missing in %s", dir)
	}
	if exists(filepath.Join(dir, "from-9")) || exists(filepath.Join(dir, "decoy")) {
		t.Errorf("workspace taken from a wrong pipeline")
	}
	if exists(dirs[10]) {
		t.Errorf("pipeline 10 directory still exists after being moved")
	}
	if !exists(filepath.Join(dirs[9], "from-9")) {
		t.Errorf("pipeline 9 directory was touched")
	}
	if !exists(filepath.Join(otherDir, ".git")) {
		t.Errorf("another job's directory was touched")
	}
	if !exists(filepath.Join(latest, "decoy")) || !exists(filepath.Join(future, "decoy")) {
		t.Errorf("non-numeric or later pipeline directory was touched")
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != newSha {
		t.Errorf("HEAD = %s, want new commit %s", got, newSha)
	}
}

func TestPrepareFetchUnshallowsReusedWorkspace(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 4)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitFetch, Depth: 2}

	dir := prepare(t, w)
	if got := git(t, dir, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Fatalf("first run is-shallow = %s, want true", got)
	}
	writeMarker(t, dir, "untracked.marker")

	w.Depth = 0
	prepare(t, w)
	if !exists(filepath.Join(dir, "untracked.marker")) {
		t.Errorf("marker lost: directory was recloned instead of reused")
	}
	if got := git(t, dir, "rev-parse", "--is-shallow-repository"); got != "false" {
		t.Errorf("is-shallow = %s, want false", got)
	}
	if got := git(t, dir, "rev-list", "--count", "HEAD"); got != "4" {
		t.Errorf("history length = %s, want 4", got)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != shas[3] {
		t.Errorf("HEAD = %s, want %s", got, shas[3])
	}
}

func TestPrepareFetchWithoutPredecessorClones(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 2)
	root := filepath.Join(testfs.TempDir(t), "builds")
	if err := os.MkdirAll(filepath.Join(root, "latest"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := Workspace{Repo: repo, BuildsRoot: root, Pipeline: 5, Source: SourceHead, Job: "build", Strategy: GitFetch}

	dir := prepare(t, w)
	if got := git(t, dir, "rev-parse", "HEAD"); got != shas[1] {
		t.Errorf("HEAD = %s, want %s", got, shas[1])
	}
	if got := git(t, dir, "rev-parse", "--is-shallow-repository"); got != "false" {
		t.Errorf("is-shallow = %s, want false", got)
	}
}

func TestPrepareWritesCloneDoneMarker(t *testing.T) {
	isolateGit(t)
	for _, s := range []GitStrategy{GitClone, GitFetch} {
		t.Run(string(s), func(t *testing.T) {
			repo, _ := newSource(t, "src", 1)
			w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: s}

			dir := prepare(t, w)
			info, err := os.Lstat(filepath.Join(dir, ".git", cloneDoneMarker))
			if err != nil || !info.Mode().IsRegular() {
				t.Fatalf("clone-done marker: %v, %v, want a regular file", info, err)
			}
			if got := git(t, dir, "status", "--porcelain"); got != "" {
				t.Errorf("git status sees the marker: %q", got)
			}
			entries, err := os.ReadDir(filepath.Dir(dir))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Errorf("pipeline directory holds %v, want the job directory only", entries)
			}
		})
	}
}

func TestPrepareFetchSkipsUnfinishedClone(t *testing.T) {
	isolateGit(t)
	dropMarker := func(t *testing.T, gitDir string) {
		t.Helper()
		if err := os.Remove(filepath.Join(gitDir, cloneDoneMarker)); err != nil {
			t.Fatal(err)
		}
	}
	markerAsDir := func(t *testing.T, gitDir string) {
		t.Helper()
		dropMarker(t, gitDir)
		if err := os.Mkdir(filepath.Join(gitDir, cloneDoneMarker), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name       string
		finished   []int
		unfinished []int
		spoil      func(*testing.T, string)
		pipeline   int
		wantFrom   string
	}{
		{name: "same pipeline", unfinished: []int{3}, spoil: dropMarker, pipeline: 3},
		{name: "earlier pipeline", unfinished: []int{2}, spoil: dropMarker, pipeline: 3},
		{name: "older finished pipeline behind an unfinished one", finished: []int{1}, unfinished: []int{2}, spoil: dropMarker, pipeline: 3, wantFrom: "from-1"},
		{name: "marker is a directory", unfinished: []int{2}, spoil: markerAsDir, pipeline: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, _ := newSource(t, "src", 2)
			root := filepath.Join(testfs.TempDir(t), "builds")
			base := Workspace{Repo: repo, BuildsRoot: root, Source: SourceHead, Job: "build", Strategy: GitClone}
			made := map[int]string{}
			for _, p := range append(slices.Clone(tc.finished), tc.unfinished...) {
				w := base
				w.Pipeline = p
				made[p] = prepare(t, w)
				writeMarker(t, made[p], "from-"+strconv.Itoa(p))
			}
			for _, p := range tc.unfinished {
				tc.spoil(t, filepath.Join(made[p], ".git"))
			}

			newSha := commitFile(t, repo, "f3.txt")
			w := base
			w.Pipeline = tc.pipeline
			w.Strategy = GitFetch
			dir := prepare(t, w)

			for p := range made {
				from := "from-" + strconv.Itoa(p)
				if got := exists(filepath.Join(dir, from)); got != (from == tc.wantFrom) {
					t.Errorf("workspace holds %s = %v, want %v", from, got, from == tc.wantFrom)
				}
			}
			for _, p := range tc.unfinished {
				if p != tc.pipeline && !exists(filepath.Join(made[p], "from-"+strconv.Itoa(p))) {
					t.Errorf("unfinished clone of pipeline %d was touched", p)
				}
			}
			if !exists(filepath.Join(dir, ".git", cloneDoneMarker)) {
				t.Errorf("fetched workspace has no clone-done marker")
			}
			if got := git(t, dir, "rev-parse", "HEAD"); got != newSha {
				t.Errorf("HEAD = %s, want new commit %s", got, newSha)
			}
		})
	}
}

func TestExecGitDescendantHoldingPipes(t *testing.T) {
	isolateGit(t)
	const linger = 10 * time.Second
	descendant := "!sleep " + strconv.Itoa(int(linger.Seconds())) + " &"
	cases := []struct {
		name     string
		tail     string
		stdout   io.Writer
		wantErr  bool
		wantWait bool
	}{
		{name: "run accepts a zero exit"},
		{name: "run keeps a nonzero exit", tail: " exit 3", wantErr: true},
		{name: "output refuses a zero exit with stdout cut", stdout: &bytes.Buffer{}, wantErr: true, wantWait: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			err := execGit(t.Context(), tc.stdout, 200*time.Millisecond, []string{"-c", "alias.linger=" + descendant + tc.tail, "linger"})
			if elapsed := time.Since(start); elapsed >= linger/2 {
				t.Errorf("execGit waited %v for the descendant, want the wait delay to bound it", elapsed)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("execGit = %v, want error %v", err, tc.wantErr)
			}
			if got := errors.Is(err, osexec.ErrWaitDelay); got != tc.wantWait {
				t.Errorf("errors.Is(%v, ErrWaitDelay) = %v, want %v", err, got, tc.wantWait)
			}
		})
	}
}

func TestPrepareNone(t *testing.T) {
	t.Parallel()
	root := filepath.Join(testfs.TempDir(t), "builds")
	w := Workspace{Repo: filepath.Join(testfs.TempDir(t), "unused"), BuildsRoot: root, Pipeline: 3, Source: SourceHead, Job: "build", Strategy: GitNone}

	dir := prepare(t, w)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("workspace dir not created: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("fresh none workspace has %d entries, want 0", len(entries))
	}

	writeMarker(t, dir, "keep.me")
	prepare(t, w)
	if !exists(filepath.Join(dir, "keep.me")) {
		t.Errorf("none strategy removed existing content")
	}
}

func TestPrepareEmpty(t *testing.T) {
	t.Parallel()
	root := filepath.Join(testfs.TempDir(t), "builds")
	w := Workspace{Repo: filepath.Join(testfs.TempDir(t), "unused"), BuildsRoot: root, Pipeline: 3, Source: SourceHead, Job: "build", Strategy: GitEmpty}

	dir := prepare(t, w)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("workspace dir not created: %v", err)
	}

	writeMarker(t, dir, "stale.txt")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	prepare(t, w)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("empty strategy left %d entries", len(entries))
	}
}

func TestPrepareUnknownStrategyCreatesNothing(t *testing.T) {
	t.Parallel()
	for _, s := range []GitStrategy{"bogus", "", "CLONE"} {
		root := filepath.Join(testfs.TempDir(t), "builds")
		w := Workspace{Repo: testfs.TempDir(t), BuildsRoot: root, Pipeline: 1, Source: SourceHead, Job: "build", Strategy: s}
		if dir, err := w.Prepare(context.Background()); err == nil {
			t.Errorf("Prepare with strategy %q = %q, want error", s, dir)
		}
		if exists(root) {
			t.Errorf("strategy %q: BuildsRoot created on failure", s)
		}
	}
}

func TestPrepareHostileJobStaysUnderRoot(t *testing.T) {
	t.Parallel()
	root := filepath.Join(testfs.TempDir(t), "builds")
	for _, name := range []string{"../../escape", `..\..\escape`, "C:x"} {
		w := Workspace{Repo: testfs.TempDir(t), BuildsRoot: root, Pipeline: 1, Source: SourceHead, Job: name, Strategy: GitNone}
		dir := prepare(t, w)
		rel, err := filepath.Rel(root, dir)
		if err != nil || strings.HasPrefix(rel, "..") {
			t.Errorf("job %q: workspace %q outside %q", name, dir, root)
		}
	}
	if exists(filepath.Join(filepath.Dir(root), "escape")) {
		t.Errorf("hostile job name created a directory beside BuildsRoot")
	}
}

func TestPrepareRejectsMalformedRevision(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 2)
	revisions := []string{"main", "HEAD", "-x", "--upload-pack=x", shas[0][:7], strings.ToUpper(shas[0]), shas[0] + "0", shas[0] + " "}
	for _, strategy := range []GitStrategy{GitClone, GitFetch} {
		for _, rev := range revisions {
			root := filepath.Join(testfs.TempDir(t), "builds")
			w := Workspace{Repo: repo, BuildsRoot: root, Pipeline: 1, Source: SourceHead, Job: "build", Strategy: strategy, Revision: rev}
			if dir, err := w.Prepare(context.Background()); err == nil {
				t.Errorf("strategy %s revision %q: Prepare = %q, want error", strategy, rev, dir)
			}
			if exists(root) {
				t.Errorf("strategy %s revision %q: BuildsRoot created on failure", strategy, rev)
			}
		}
	}

	root := filepath.Join(testfs.TempDir(t), "builds")
	w := Workspace{Repo: repo, BuildsRoot: root, Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Revision: shas[0]}
	dir := prepare(t, w)
	if got := git(t, dir, "rev-parse", "HEAD"); got != shas[0] {
		t.Errorf("control: HEAD = %s, want %s", got, shas[0])
	}
}

func TestPrepareCloneSourcePathWithURLMetacharacters(t *testing.T) {
	isolateGit(t)
	parent := testfs.TempDir(t)
	real := filepath.Join(parent, "a %41 #b")
	trap := filepath.Join(parent, "a A #b")
	shas := initRepo(t, real, 2, "real")
	trapShas := initRepo(t, trap, 3, "trap")

	for _, depth := range []int{0, 1} {
		w := Workspace{Repo: real, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Depth: depth}
		dir := prepare(t, w)
		if got := git(t, dir, "rev-parse", "HEAD"); got != shas[1] {
			t.Errorf("depth %d: HEAD = %s, want %s (trap HEAD %s)", depth, got, shas[1], trapShas[2])
		}
		if exists(filepath.Join(dir, "trap3.txt")) || !exists(filepath.Join(dir, "real2.txt")) {
			t.Errorf("depth %d: workspace holds the wrong repository", depth)
		}
	}
}

func TestPrepareDoesNotRunHooks(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)

	work := testfs.TempDir(t)
	hooks := filepath.Join(work, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(work, "hook-ran")
	script := "#!/bin/sh\necho ran > \"" + filepath.ToSlash(marker) + "\"\n"
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(work, "gitconfig")
	if err := os.WriteFile(cfg, []byte("[core]\n\thooksPath = "+filepath.ToSlash(hooks)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)

	git(t, work, "clone", "-q", repo, "control")
	if !exists(marker) {
		t.Skip("post-checkout hook does not run even in a plain git clone on this machine")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(work, "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitFetch}
	prepare(t, w)
	if exists(marker) {
		t.Fatalf("post-checkout hook ran during clone")
	}
	commitFile(t, repo, "f3.txt")
	prepare(t, w)
	if exists(marker) {
		t.Errorf("post-checkout hook ran during fetch")
	}
}

func TestPrepareSeesGlobalGitConfig(t *testing.T) {
	isolateGit(t)
	repo, shas := newSource(t, "src", 2)

	work := testfs.TempDir(t)
	aliasDir := filepath.Join(work, "alias-repo")
	alias := filepath.ToSlash(aliasDir)
	if !strings.HasPrefix(alias, "/") {
		alias = "/" + alias
	}
	alias = "file://" + alias
	cfg := filepath.Join(work, "gitconfig")
	body := "[url \"" + filepath.ToSlash(repo) + "\"]\n\tinsteadOf = " + alias + "\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)

	git(t, work, "clone", "-q", alias, "control")

	w := Workspace{Repo: aliasDir, BuildsRoot: filepath.Join(work, "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Depth: 1}
	dir := prepare(t, w)
	if got := git(t, dir, "rev-parse", "HEAD"); got != shas[1] {
		t.Errorf("HEAD = %s, want %s", got, shas[1])
	}
}
