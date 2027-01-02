package exec

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/fsguard"
)

type GitStrategy string

const (
	GitClone GitStrategy = "clone"
	GitFetch GitStrategy = "fetch"
	GitNone  GitStrategy = "none"
	GitEmpty GitStrategy = "empty"
)

// ParseGitStrategy always returns a usable strategy: on an unknown value the
// error is the runner's warning and the result is its fallback, GitClone.
func ParseGitStrategy(s string) (GitStrategy, error) {
	switch st := GitStrategy(s); st {
	case "":
		return GitClone, nil
	case GitClone, GitFetch, GitNone, GitEmpty:
		return st, nil
	}
	return GitClone, fmt.Errorf("GIT_STRATEGY: expected either 'clone', 'fetch', 'none' or 'empty' got %q, using default value 'clone'", s)
}

// ParseGitDepth reads the value the way Ruby's String#to_i does, then treats
// anything not positive as a full clone, as the runner does.
func ParseGitDepth(s string) int {
	s = strings.TrimLeft(s, " \t\n\v\f\r")
	negative := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		negative = s[0] == '-'
		s = s[1:]
	}
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' && i > 0 && i+1 < len(s) && isDigit(s[i-1]) && isDigit(s[i+1]) {
			continue
		}
		if !isDigit(c) {
			break
		}
		d := int(c - '0')
		if n > (math.MaxInt-d)/10 {
			n = math.MaxInt
			continue
		}
		n = n*10 + d
	}
	if negative {
		return 0
	}
	return n
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

const (
	jobSlugMax  = 40
	jobHashSize = 6
)

// cloneDoneMarker replaces a clone into a temporary directory and a rename:
// on Windows any handle under a fresh tree, held by an indexer or an
// antivirus, refuses the rename of its root for an unbounded time.
const cloneDoneMarker = "glci-clone-done"

func JobDirName(job string) string {
	return slugAndHash(job, job)
}

func JobContainerName(project, job string) string {
	return slugAndHash(job, project+"\x00"+job)
}

func slugAndHash(job, hashed string) string {
	sum := sha256.Sum256([]byte(hashed))
	return jobSlug(job) + "-" + hex.EncodeToString(sum[:jobHashSize])
}

func jobSlug(job string) string {
	var b strings.Builder
	dash := false
	for i := 0; i < len(job); i++ {
		c := job[i]
		switch {
		case 'a' <= c && c <= 'z', '0' <= c && c <= '9':
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		default:
			dash = b.Len() > 0
			continue
		}
		if dash {
			b.WriteByte('-')
			dash = false
		}
		b.WriteByte(c)
	}
	slug := b.String()
	if len(slug) > jobSlugMax {
		slug = strings.TrimRight(slug[:jobSlugMax], "-")
	}
	if slug == "" {
		return "job"
	}
	return slug
}

type Workspace struct {
	Repo       string
	BuildsRoot string
	Pipeline   int
	Job        string
	Strategy   GitStrategy
	Depth      int
	Revision   string
	Mode       WorkspaceMode
	Source     WorkspaceSource
	CleanFlags []string
	Submodules SubmoduleStrategy
	Offline    bool
	SetAside   func(to string, cause error)
	owned      func(fs.FileInfo) bool
}

func (w Workspace) Dir() (string, error) {
	switch w.Mode {
	case WorkspaceShared:
		return w.sharedDir()
	case "", WorkspaceIsolated:
	default:
		return "", w.unknownMode()
	}
	if err := w.checkLayout(); err != nil {
		return "", err
	}
	return w.inBuilds(w.jobRel())
}

func (w Workspace) Prepare(ctx context.Context) (string, error) {
	if err := w.check(); err != nil {
		return "", err
	}
	if w.Mode == WorkspaceShared {
		return w.sharedDir()
	}
	overlay := w.overlaysWorktree()
	if overlay {
		head, err := w.pinWorktreeHead(ctx)
		if err != nil {
			return "", fmt.Errorf("workspace of job %q, --workspace-source %s: %w", w.Job, w.Source, err)
		}
		w.Revision = head
	}
	dir, err := w.Dir()
	if err != nil {
		return "", err
	}
	builds, err := openRootCreating(w.BuildsRoot)
	if err != nil {
		return "", fmt.Errorf("workspace of job %q: %w", w.Job, err)
	}
	if err := restrictBuildsRoot(builds); err != nil {
		return "", errors.Join(fmt.Errorf("workspace of job %q, restrict %s: %w", w.Job, w.BuildsRoot, err), builds.Close())
	}
	if err := errors.Join(w.fill(ctx, builds, dir), builds.Close()); err != nil {
		return "", fmt.Errorf("workspace of job %q, GIT_STRATEGY %s: %w", w.Job, w.Strategy, err)
	}
	if w.Strategy == GitClone || w.Strategy == GitFetch {
		if err := w.clean(ctx, dir); err != nil {
			return "", fmt.Errorf("workspace of job %q, GIT_CLEAN_FLAGS: %w", w.Job, err)
		}
		if err := w.submodules(ctx, dir); err != nil {
			return "", fmt.Errorf("workspace of job %q, GIT_SUBMODULE_STRATEGY %s: %w", w.Job, w.Submodules, err)
		}
	}
	if overlay {
		if err := w.overlayWorktree(ctx, dir); err != nil {
			return "", fmt.Errorf("workspace of job %q, --workspace-source %s: %w", w.Job, w.Source, err)
		}
	}
	return dir, nil
}

func (w Workspace) fill(ctx context.Context, builds *os.Root, dir string) error {
	switch w.Strategy {
	case GitNone:
		return builds.MkdirAll(w.jobRel(), 0o755)
	case GitEmpty:
		return w.recreateEmpty(ctx, builds)
	case GitClone:
		return w.clone(ctx, builds)
	case GitFetch:
		return w.fetch(ctx, builds, dir)
	}
	return fmt.Errorf("unknown git strategy %q", string(w.Strategy))
}

func (w Workspace) checkLayout() error {
	if !filepath.IsAbs(w.BuildsRoot) {
		return fmt.Errorf("builds root %q is not an absolute path", w.BuildsRoot)
	}
	if w.Pipeline <= 0 {
		return fmt.Errorf("pipeline id %d is not positive", w.Pipeline)
	}
	return nil
}

func (w Workspace) check() error {
	switch w.Mode {
	case WorkspaceShared:
		_, err := w.sharedDir()
		return err
	case "", WorkspaceIsolated:
	default:
		return w.unknownMode()
	}
	switch w.Source {
	case SourceHead, SourceWorktree:
	case "":
		return fmt.Errorf("--workspace-source of job %q is unset, expected %q or %q", w.Job, SourceHead, SourceWorktree)
	default:
		return fmt.Errorf("unknown workspace source %q of job %q", string(w.Source), w.Job)
	}
	switch w.Strategy {
	case GitClone, GitFetch, GitNone, GitEmpty:
	default:
		return fmt.Errorf("unknown git strategy %q of job %q", string(w.Strategy), w.Job)
	}
	if w.Depth < 0 {
		return fmt.Errorf("git depth %d of job %q is negative", w.Depth, w.Job)
	}
	if w.Revision != "" && !isFullSHA(w.Revision) {
		return fmt.Errorf("revision %q of job %q is not a full commit SHA", w.Revision, w.Job)
	}
	if w.Strategy == GitNone || w.Strategy == GitEmpty {
		return nil
	}
	if !filepath.IsAbs(w.Repo) {
		return fmt.Errorf("source repository %q is not an absolute path", w.Repo)
	}
	return w.checkSubmodules()
}

func isFullSHA(s string) bool {
	if len(s) != sha1.Size*2 && len(s) != sha256.Size*2 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) && (s[i] < 'a' || s[i] > 'f') {
			return false
		}
	}
	return true
}

func (w Workspace) pipelineRel() string { return strconv.Itoa(w.Pipeline) }

func (w Workspace) jobRel() string {
	return filepath.Join(w.pipelineRel(), JobDirName(w.Job))
}

func cloneDoneRel(jobRel string) string {
	return filepath.Join(jobRel, ".git", cloneDoneMarker)
}

func cloneDone(builds *os.Root, jobRel string) bool {
	if !isRealDir(builds, filepath.Join(jobRel, ".git")) {
		return false
	}
	info, err := builds.Lstat(cloneDoneRel(jobRel))
	return err == nil && info.Mode().IsRegular()
}

func (w Workspace) inBuilds(rel string) (string, error) {
	p, err := fsguard.ResolveInRepo(w.BuildsRoot, filepath.ToSlash(rel))
	if err != nil {
		return "", fmt.Errorf("workspace of job %q: %w", w.Job, err)
	}
	return p, nil
}

func (w Workspace) clone(ctx context.Context, builds *os.Root) error {
	dir, err := w.inBuilds(w.jobRel())
	if err != nil {
		return err
	}
	if err := builds.MkdirAll(w.pipelineRel(), 0o755); err != nil {
		return err
	}
	if err := w.clearJobDir(ctx, builds); err != nil {
		return err
	}
	args := []string{"clone", "--no-checkout", "-q"}
	if w.Depth > 0 {
		args = append(args, "--depth", strconv.Itoa(w.Depth))
	}
	args = append(args, "--template=", "--", w.source(), dir)
	err = w.populate(ctx, args, dir)
	if err == nil {
		err = builds.WriteFile(cloneDoneRel(w.jobRel()), nil, 0o644)
	}
	if err != nil {
		return errors.Join(err, builds.RemoveAll(w.jobRel()))
	}
	return nil
}

func (w Workspace) populate(ctx context.Context, cloneArgs []string, dir string) error {
	if err := runJobGit(ctx, cloneArgs...); err != nil {
		return err
	}
	target := "HEAD"
	if w.Revision != "" {
		if err := w.ensureRevision(ctx, dir); err != nil {
			return err
		}
		target = w.Revision
	}
	return w.checkout(ctx, dir, target)
}

func (w Workspace) ensureRevision(ctx context.Context, dir string) error {
	if runJobGit(ctx, "-C", dir, "cat-file", "-e", w.Revision+"^{commit}") == nil {
		return nil
	}
	args := []string{"-C", dir, "fetch", "-q", "--no-tags"}
	if w.Depth > 0 {
		args = append(args, "--depth", strconv.Itoa(w.Depth))
	}
	return runJobGit(ctx, append(args, "--", "origin", w.Revision)...)
}

func (w Workspace) fetch(ctx context.Context, builds *os.Root, dir string) error {
	reused, err := w.reuse(ctx, builds)
	if err != nil {
		return err
	}
	if !reused {
		return w.clone(ctx, builds)
	}
	ref := w.Revision
	if ref == "" {
		ref = "HEAD"
	}
	args := []string{"-C", dir, "fetch", "-q", "--no-tags"}
	switch {
	case w.Depth > 0:
		args = append(args, "--depth", strconv.Itoa(w.Depth))
	case present(builds, filepath.Join(w.jobRel(), ".git", "shallow")):
		args = append(args, "--unshallow")
	}
	args = append(args, "--", w.source(), ref)
	if err := runJobGit(ctx, args...); err != nil {
		return err
	}
	target := w.Revision
	if target == "" {
		target = "FETCH_HEAD"
	}
	return w.checkout(ctx, dir, target)
}

func (w Workspace) reuse(ctx context.Context, builds *os.Root) (bool, error) {
	if w.reusable(builds, w.jobRel()) {
		return true, nil
	}
	prev, ok, err := w.previousRun(builds)
	if err != nil || !ok {
		return false, err
	}
	if err := builds.MkdirAll(w.pipelineRel(), 0o755); err != nil {
		return false, err
	}
	if err := w.clearJobDir(ctx, builds); err != nil {
		return false, err
	}
	if err := renameWithin(ctx, builds, prev, w.jobRel(), renameRetryWindow); err != nil {
		return false, err
	}
	return true, nil
}

func (w Workspace) previousRun(builds *os.Root) (string, bool, error) {
	f, err := builds.Open(".")
	if err != nil {
		return "", false, err
	}
	entries, err := f.ReadDir(-1)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", false, err
	}
	var ids []int
	for _, e := range entries {
		id, err := strconv.Atoi(e.Name())
		if err != nil || id <= 0 || id >= w.Pipeline || strconv.Itoa(id) != e.Name() || !e.IsDir() {
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	name := JobDirName(w.Job)
	for _, id := range slices.Backward(ids) {
		rel := filepath.Join(strconv.Itoa(id), name)
		if w.reusable(builds, rel) {
			return rel, true, nil
		}
	}
	return "", false, nil
}

func (w Workspace) reusable(builds *os.Root, rel string) bool {
	if !cloneDone(builds, rel) {
		return false
	}
	info, err := builds.Lstat(rel)
	if err != nil {
		return false
	}
	owned := w.owned
	if owned == nil {
		owned = ownedByEuid
	}
	return owned(info)
}

func (w Workspace) source() string {
	return fileURL(w.Repo)
}

// A drive path stays file://C:/...: Git for Windows hands file:///C:/... to upload-pack through sh,
// which leaves /C:/ unconverted when the path holds '[', ']' or an apostrophe
func fileURL(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func present(root *os.Root, rel string) bool {
	_, err := root.Lstat(rel)
	return err == nil
}

func isRealDir(root *os.Root, rel string) bool {
	info, err := root.Lstat(rel)
	return err == nil && info.IsDir()
}

func (w Workspace) recreateEmpty(ctx context.Context, builds *os.Root) error {
	if err := w.clearJobDir(ctx, builds); err != nil {
		return err
	}
	return builds.MkdirAll(w.jobRel(), 0o755)
}

func (w Workspace) clearJobDir(ctx context.Context, builds *os.Root) error {
	rel := w.jobRel()
	err := builds.RemoveAll(rel)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	aside := rel + ".aside-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if rerr := renameWithin(ctx, builds, rel, aside, renameRetryWindow); rerr != nil {
		return errors.Join(err, rerr)
	}
	if w.SetAside != nil {
		w.SetAside(filepath.Join(w.BuildsRoot, aside), err)
	}
	return nil
}

func openRootCreating(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if !errors.Is(err, fs.ErrNotExist) {
		return root, err
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return nil, err
	}
	up, err := openRootCreating(parent)
	if err != nil {
		return nil, err
	}
	err = up.Mkdir(filepath.Base(dir), 0o755)
	if cerr := up.Close(); err == nil || errors.Is(err, fs.ErrExist) {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	return os.OpenRoot(dir)
}

func (w Workspace) checkout(ctx context.Context, dir, target string) error {
	return w.writeTree(ctx, "-C", dir, "checkout", "-f", "-q", "--detach", target)
}

// A git lfs smudge filter fetches what the local store lacks, so under --offline it is skipped
func (w Workspace) writeTree(ctx context.Context, args ...string) error {
	var env []string
	if w.Offline {
		env = []string{"GIT_LFS_SKIP_SMUDGE=1"}
	}
	return execGitEnv(ctx, nil, gitWaitDelay, withJobConfig(args), env)
}

// Read from the attributes of the checkout alone; a submodule is not looked into
func (w Workspace) LFSPointersLeft(ctx context.Context, dir string) bool {
	if !w.Offline || (w.Strategy != GitClone && w.Strategy != GitFetch) {
		return false
	}
	out, err := jobGitOutput(ctx, "-C", dir, "ls-files", "-z", "--", ":(attr:filter=lfs)")
	return err == nil && len(out) > 0
}

const (
	gitStderrMax = 512
	gitWaitDelay = 10 * time.Second
)

func runGit(ctx context.Context, args ...string) error {
	return execGit(ctx, nil, gitWaitDelay, args)
}

func gitOutput(ctx context.Context, args ...string) ([]byte, error) {
	var stdout bytes.Buffer
	if err := execGit(ctx, &stdout, gitWaitDelay, args); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

// execGit with a nil stdout accepts osexec.ErrWaitDelay as success: it comes
// only after git exited zero, and then the stderr it cut is not read.
func execGit(ctx context.Context, stdout io.Writer, waitDelay time.Duration, args []string) error {
	return execGitEnv(ctx, stdout, waitDelay, args, nil)
}

func withJobConfig(args []string) []string {
	return append([]string{
		"-c", "core.autocrlf=false",
		"-c", "core.eol=lf",
		"-c", "submodule.recurse=false",
		"-c", "fetch.recurseSubmodules=false",
		"-c", "gc.autoDetach=false",
		"-c", "clean.requireForce=true",
	}, args...)
}

func runJobGit(ctx context.Context, args ...string) error {
	return runGit(ctx, withJobConfig(args)...)
}

func jobGitOutput(ctx context.Context, args ...string) ([]byte, error) {
	return gitOutput(ctx, withJobConfig(args)...)
}

func execGitEnv(ctx context.Context, stdout io.Writer, waitDelay time.Duration, args, env []string) error {
	cmd := osexec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Env = append(gitEnv(os.Environ()), env...)
	cmd.WaitDelay = waitDelay
	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil || stdout == nil && errors.Is(err, osexec.ErrWaitDelay) {
		return nil
	}
	i := 0
	for i+2 < len(args) && (args[i] == "-C" || args[i] == "-c") {
		i += 2
	}
	sub := args[i]
	if msg := gitStderr(stderr.Bytes()); msg != "" {
		return fmt.Errorf("git %s: %w: %s", sub, err, msg)
	}
	return fmt.Errorf("git %s: %w", sub, err)
}

func gitStderr(b []byte) string {
	msg := strings.Join(strings.Fields(string(b)), " ")
	if len(msg) > gitStderrMax {
		msg = strings.ToValidUTF8(msg[:gitStderrMax], "") + "..."
	}
	return msg
}

func gitEnv(environ []string) []string {
	local := gitLocalEnvVars()
	env := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(local, strings.ToUpper(name)) {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0")
}

// The output of `git rev-parse --local-env-vars` (git 2.56) plus GIT_NAMESPACE,
// which would point a fetch from the source at namespaced refs.
func gitLocalEnvVars() []string {
	return []string{
		"GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_CONFIG",
		"GIT_CONFIG_PARAMETERS",
		"GIT_CONFIG_COUNT",
		"GIT_OBJECT_DIRECTORY",
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_IMPLICIT_WORK_TREE",
		"GIT_GRAFT_FILE",
		"GIT_INDEX_FILE",
		"GIT_NO_REPLACE_OBJECTS",
		"GIT_REPLACE_REF_BASE",
		"GIT_PREFIX",
		"GIT_SHALLOW_FILE",
		"GIT_COMMON_DIR",
		"GIT_NAMESPACE",
	}
}
