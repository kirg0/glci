package check

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/vars"
)

const (
	gitContextKey ResourceKey = "git:context"
	gitStatusKey  ResourceKey = "git:status"
	gitIgnoreKey  ResourceKey = "git:check-ignore"
	gitTagsKey    ResourceKey = "git:tags"
)

const (
	buildsDirName    = "builds"
	artifactsDirName = "artifacts"
	logsDirName      = "logs"
)

const (
	windowsMaxPath = 260
	windowsGOOS    = "windows"
)

const shownEntries = 5

var errNoGitRunner = errors.New("no git runner is configured for checks")

const noGitDetail = "--no-git was given, so git is not asked"

func EnvChecks() []Check {
	checks := []Check{
		envCheck(EnvGit, nil, gitResources(gitContextKey), runEnvGit),
		envCheck(EnvGitHead, []ID{EnvGit}, gitResources(gitContextKey), runEnvGitHead),
		envCheck(EnvGitRemote, []ID{EnvGit}, gitResources(gitContextKey), runEnvGitRemote),
		envCheck(EnvGitDirty, []ID{EnvGit}, gitResources(gitStatusKey), runEnvGitDirty),
		envCheck(EnvGitShallow, []ID{EnvGit}, gitResources(gitContextKey), runEnvGitShallow),
		envCheck(EnvGitDetached, []ID{EnvGit, EnvGitHead}, gitResources(gitContextKey), runEnvGitDetached),
		envCheck(EnvCi, nil, nil, runEnvCi),
		envCheck(EnvGitignore, []ID{EnvGit}, gitResources(gitIgnoreKey), runEnvGitignore),
		envCheck(EnvPathlen, nil, nil, runEnvPathlen),
		envCheck(EnvDisk, nil, diskResources, runEnvDisk),
		envCheck(EnvNetwork, nil, networkResources, runEnvNetwork),
	}
	if runtimeInBuild {
		checks = append(checks,
			envCheck(EnvRuntimeMachine, nil, machineResources, runEnvRuntimeMachine),
			envCheck(EnvRuntime, []ID{EnvRuntimeMachine}, runtimeResources, runEnvRuntime),
			envCheck(EnvRuntimeVersion, []ID{EnvRuntime}, runtimeResources, runEnvRuntimeVersion),
			envCheck(EnvPrivileged, []ID{EnvRuntime}, privilegedResources, runEnvPrivileged),
		)
	}

	return checks
}

func envCheck(id ID, deps []ID, resources func(*Env) []ResourceKey, run func(context.Context, *Env) Result) Check {
	s, ok := Find(id)
	if !ok {
		s = Spec{ID: id}
	}

	return Check{Spec: s, DependsOn: deps, Resources: resources, Run: run}
}

func gitResources(keys ...ResourceKey) func(*Env) []ResourceKey {
	return func(e *Env) []ResourceKey {
		if e.opts.NoGit {
			return nil
		}

		return keys
	}
}

func (e *Env) gitReader() (gitctx.Reader, error) {
	if e.opts.Git == nil {
		return gitctx.Reader{}, errNoGitRunner
	}

	return gitctx.Reader{
		Root:          e.opts.Root,
		Git:           e.opts.Git,
		NoGit:         e.opts.NoGit,
		DefaultBranch: vars.DefaultBranchNamer(e.opts.Environ, e.opts.LocalDefaultBranch),
	}, nil
}

func (e *Env) gitContext(ctx context.Context) (gitctx.Context, error) {
	return fetch(ctx, e, gitContextKey, func(pctx context.Context) (gitctx.Context, error) {
		r, err := e.gitReader()
		if err != nil {
			return gitctx.Context{}, err
		}
		c, _ := r.Read(pctx)

		return c, nil
	})
}

func (e *Env) repoContext(ctx context.Context) (gitctx.Context, Result, bool) {
	if e.opts.NoGit {
		return gitctx.Context{}, notApplicable(noGitDetail), false
	}
	c, err := e.gitContext(ctx)
	if err != nil {
		return gitctx.Context{}, failed("git could not be asked: "+err.Error(), ""), false
	}
	if c.Repo != gitctx.FlagYes {
		return gitctx.Context{}, failed("git has no answer here: "+c.Reason, ""), false
	}

	return c, Result{}, true
}

func (e *Env) lookupEnv(name string) (string, bool) {
	if e.opts.Environ == nil {
		return "", false
	}

	return e.opts.Environ(name)
}

func runEnvGit(ctx context.Context, e *Env) Result {
	if e.opts.NoGit {
		return notApplicable(noGitDetail)
	}
	c, err := e.gitContext(ctx)
	if err != nil {
		return failed("git could not be asked: "+err.Error(), "")
	}

	const hint = "Run glci from inside a git repository, or pass --no-git and set the CI_* variables by hand."
	switch c.Repo {
	case gitctx.FlagYes:
		return passed("the working directory is a git repository")
	case gitctx.FlagNo:
		return failed("not a git repository: "+c.Reason, hint)
	default:
		return failed("git could not be run: "+c.Reason,
			"Install git and put it on PATH. "+hint)
	}
}

func runEnvGitHead(ctx context.Context, e *Env) Result {
	c, r, ok := e.repoContext(ctx)
	if !ok {
		return r
	}

	switch c.HeadSHA.State {
	case gitctx.ValuePresent:
		return passed("HEAD is at " + c.ShortSHA.String())
	case gitctx.ValueAbsent:
		return failed("HEAD does not resolve: "+c.HeadSHA.Reason,
			"CI_COMMIT_SHA and the other commit variables come from HEAD. Commit something, or pass --no-git and set the CI_* variables by hand.")
	default:
		return failed("git did not say what HEAD is: "+c.HeadSHA.Reason, "")
	}
}

func runEnvGitRemote(ctx context.Context, e *Env) Result {
	c, r, ok := e.repoContext(ctx)
	if !ok {
		return r
	}

	const hint = "CI_PROJECT_PATH, CI_PROJECT_NAMESPACE and CI_PROJECT_NAME are derived from the URL of origin. Add the remote, or set CI_PROJECT_PATH by hand."
	switch c.RemoteURL.State {
	case gitctx.ValuePresent:
		if path := vars.RemoteProjectPath(c.RemoteURL.Text); path != "" {
			return passed("origin names the project " + path)
		}

		return failed("the URL of origin names no project, so CI_PROJECT_PATH cannot be derived from it", hint)
	case gitctx.ValueAbsent:
		return failed(c.RemoteURL.Reason, hint)
	default:
		return failed("git did not say whether origin exists: "+c.RemoteURL.Reason, hint)
	}
}

func runEnvGitDirty(ctx context.Context, e *Env) Result {
	if e.opts.NoGit {
		return notApplicable(noGitDetail)
	}
	changes, err := fetch(ctx, e, gitStatusKey, func(pctx context.Context) ([]string, error) {
		r, err := e.gitReader()
		if err != nil {
			return nil, err
		}

		return r.Changes(pctx)
	})
	if err != nil {
		return failed("git did not say whether the working tree is clean: "+err.Error(), "")
	}
	if len(changes) == 0 {
		return passed("the working tree is clean")
	}

	shown := make([]string, 0, len(changes))
	for _, c := range changes {
		shown = append(shown, strings.TrimSpace(c))
	}

	return failed(
		fmt.Sprintf("%s, so CI_COMMIT_SHA does not match the bind mount: %s", count(len(changes), "uncommitted change"), shortList(shown)),
		"Jobs see the working tree as it is, while CI_COMMIT_SHA names the last commit. The changes, as git status --porcelain lists them:\n"+strings.Join(changes, "\n"))
}

func runEnvGitShallow(ctx context.Context, e *Env) Result {
	c, r, ok := e.repoContext(ctx)
	if !ok {
		return r
	}

	hint := shallowHint(c)
	switch c.Shallow.Incomplete {
	case gitctx.FlagNo:
		return passed("the clone is complete and holds the default branch origin/" + c.DefaultName.Text)
	case gitctx.FlagYes:
		signs := make([]string, 0, len(c.Shallow.Signs))
		for _, s := range c.Shallow.Signs {
			signs = append(signs, s.String())
		}

		return failed("the clone is incomplete ("+strings.Join(signs, ", ")+"), so a merge base cannot be computed", hint)
	default:
		return failed("git did not say whether the clone is complete: "+c.Shallow.Reason, hint)
	}
}

func shallowHint(c gitctx.Context) string {
	parts := []string{"rules:changes needs a merge base with the default branch, so the branch and its history must be in the clone."}
	if c.Shallow.Has(gitctx.ShallowDepth) {
		parts = append(parts, "The history stops short: run git fetch --unshallow.")
	}
	if c.Shallow.Has(gitctx.ShallowNoDefaultBranch) {
		if name := c.DefaultName; name.OK() {
			parts = append(parts, "origin/"+name.Text+" is not in the clone: run git fetch origin "+name.Text+
				"; inside GitLab CI set GIT_DEPTH: 0, since at a depth above zero the runner fetches only the branch of the pipeline.")
		} else {
			parts = append(parts, "No source names the default branch: run git remote set-head origin --auto, or set default_branch in .glci/local.yml.")
		}
	}

	return strings.Join(append(parts, "Either way, --base-ref names the base to compare with instead."), " ")
}

func runEnvGitDetached(ctx context.Context, e *Env) Result {
	c, r, ok := e.repoContext(ctx)
	if !ok {
		return r
	}

	const hint = "CI_COMMIT_BRANCH and CI_COMMIT_REF_NAME then come from the profile; pass --ref to name the branch."
	switch c.Detached {
	case gitctx.FlagNo:
		return passed("HEAD is on the branch " + c.Branch.String())
	case gitctx.FlagYes:
		return failed("HEAD is detached, so the branch name comes from the profile or --ref, not from git", hint)
	default:
		return failed("git did not say whether HEAD is detached: "+c.Branch.Reason, hint)
	}
}

func runEnvCi(_ context.Context, e *Env) Result {
	if !vars.InsideCI(e.opts.Environ) {
		return passed("GITLAB_CI is not true, so glci runs outside CI")
	}

	return failed("GITLAB_CI is true, so glci runs inside a CI job and part of CI_* comes from the environment",
		"Under GITLAB_CI=true the predefined variables the job environment carries are taken from it instead of being derived from git.")
}

func runEnvGitignore(ctx context.Context, e *Env) Result {
	if e.opts.NoGit {
		return notApplicable(noGitDetail)
	}
	paths := e.localPaths()
	ignored, err := fetch(ctx, e, gitIgnoreKey, func(pctx context.Context) ([]string, error) {
		r, err := e.gitReader()
		if err != nil {
			return nil, err
		}

		return r.Ignored(pctx, paths...)
	})
	if err != nil {
		return failed("git did not say what it ignores: "+err.Error(), "")
	}

	var missing []string
	for _, p := range paths {
		if !slices.Contains(ignored, p) {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return passed("the local files of glci are ignored by git")
	}

	return failed("not ignored by git: "+shortList(missing),
		"These files hold secrets, machine-local settings or local state and must not be committed. Add them to .gitignore; the lines .glci/* and !.glci/config.yml ignore everything but the committed configuration. Not ignored:\n"+strings.Join(missing, "\n"))
}

func (e *Env) localPaths() []string {
	in := func(name string) string { return config.DefaultDir + "/" + name }

	paths := []string{in(config.SecretsFileName), in(config.SecretsSerialFileName), in(config.LocalFileName)}
	if dir, _ := e.lookupEnv(config.CacheDirEnv); dir == "" {
		paths = append(paths, in(config.StateFileName), in(config.StateLockName), in(config.IncludesDirName+"/"))
	}

	return append(paths,
		in(buildsDirName+"/"),
		in(artifactsDirName+"/"),
		in(config.JobCacheDirName+"/"),
		in(logsDirName+"/"),
	)
}

func (e *Env) goos() string {
	if e.opts.GOOS == "" {
		return runtime.GOOS
	}

	return e.opts.GOOS
}

func runEnvPathlen(_ context.Context, e *Env) Result {
	if e.goos() != windowsGOOS {
		return notApplicable("the 260-character path limit applies on Windows only")
	}
	p := e.opts.Pipeline
	if p == nil {
		return notApplicable("there is no resolved configuration to take artifact paths from")
	}

	var total int
	var long []string
	for _, name := range p.Order {
		job := p.Jobs[name]
		if job == nil || strings.HasPrefix(name, ".") || job.Artifacts == nil {
			continue
		}
		for _, path := range job.Artifacts.Paths {
			total++
			full := filepath.Join(e.opts.Root, path)
			if n := utf16Len(full); n >= windowsMaxPath {
				long = append(long, fmt.Sprintf("%s: %s (%d)", name, full, n))
			}
		}
	}

	switch {
	case total == 0:
		return notApplicable("no job declares artifact paths")
	case len(long) == 0:
		return passed(count(total, "artifact path") + " under 260 characters")
	default:
		return failed(
			fmt.Sprintf("%s of 260 characters or more: %s", count(len(long), "artifact path"), shortList(long)),
			"Windows refuses paths of 260 characters or more unless long paths are enabled. Move the project closer to the root of the drive, or shorten the paths. Job, path and length:\n"+strings.Join(long, "\n"))
	}
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += max(utf16.RuneLen(r), 1)
	}

	return n
}

func shortList(entries []string) string {
	if len(entries) <= shownEntries {
		return strings.Join(entries, ", ")
	}

	return fmt.Sprintf("%s and %d more", strings.Join(entries[:shownEntries], ", "), len(entries)-shownEntries)
}

func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}

	return fmt.Sprintf("%d %ss", n, thing)
}

func passed(detail string) Result {
	return Result{Status: StatusPass, Detail: detail}
}

func failed(detail, long string) Result {
	return Result{Status: StatusFail, Detail: detail, Long: long}
}

func notApplicable(detail string) Result {
	return Result{Status: StatusSkip, Reason: SkipReasonNotApplicable, Detail: detail}
}
