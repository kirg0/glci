package gitctx

import (
	"context"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
)

const (
	noGitReason   = "--no-git was given, so git was not asked"
	branchPrefix  = "refs/heads/"
	originPrefix  = "refs/remotes/origin/"
	shortSHALen   = 8
	commitFormat  = "%B%x00%s%x00%b%x00%cI%x00%an <%ae>%x00"
	commitFields  = 5
	noAnswer      = 1
	remoteMissing = 2
	nul           = "\x00"
)

type Reader struct {
	Root  string
	Git   Runner
	NoGit bool
	// DefaultBranch names the default branch once git has said where origin/HEAD
	// points; nil takes origin/HEAD as the name.
	DefaultBranch func(originHead Value) Value
}

func (r Reader) Read(ctx context.Context) (Context, errs.List) {
	var list errs.List
	if r.NoGit {
		return blank(r.Root, noGitReason), list
	}

	s := session{git: r.Git, root: r.Root, ctx: ctx}
	if s.git == nil {
		s.git = CLI{}
	}

	if _, err := s.ask("rev-parse", "--git-dir"); err != nil {
		reason := why(err)
		info := blank(r.Root, reason)
		info.Asked = true
		if _, ran := status(err); ran {
			info.Repo = FlagNo
		}
		list.Add(diag("the git context could not be read: %s", reason).
			WithHint("run glci from inside a git repository, or pass --no-git and set the CI_* variables by hand"))
		return info, list
	}

	info := blank(r.Root, "")
	info.Asked = true
	info.Repo = FlagYes
	s.readHead(&info, &list)
	s.readBranch(&info)
	s.readRemote(&info)
	s.readDefaultBranch(&info)
	info.DefaultName = info.DefaultBranch
	if r.DefaultBranch != nil {
		info.DefaultName = r.DefaultBranch(info.DefaultBranch)
	}
	s.readShallow(&info)
	return info, list
}

type session struct {
	git  Runner
	root string
	ctx  context.Context
}

func (s session) ask(args ...string) (string, error) {
	return s.git.Run(s.ctx, s.root, args...)
}

func (s session) boolean(args ...string) (Flag, string) {
	out, err := s.ask(args...)
	if err != nil {
		return FlagUnknown, why(err)
	}
	switch answer := firstLine(out); answer {
	case "true":
		return FlagYes, ""
	case "false":
		return FlagNo, ""
	default:
		return FlagUnknown, "git answered " + strconv.Quote(answer) + ", which is neither true nor false"
	}
}

func (s session) readHead(ctx *Context, list *errs.List) {
	out, err := s.ask("rev-parse", "--verify", "--quiet", "HEAD")
	switch code, ran := status(err); {
	case err == nil:
		sha := firstLine(out)
		ctx.HeadSHA = Present(sha)
		ctx.ShortSHA = shortOf(sha)
	case ran && code == noAnswer:
		const reason = "the repository has no commits yet"
		ctx.HeadSHA = Absent(reason)
		ctx.ShortSHA = Absent(reason)
		list.Add(diag("HEAD does not resolve: %s", reason).
			WithHint("commit something, or pass --no-git and set the CI_* variables by hand"))
	default:
		reason := why(err)
		ctx.HeadSHA = Unknown(reason)
		ctx.ShortSHA = Unknown(reason)
	}

	if !ctx.HeadSHA.OK() {
		ctx.BeforeSHA = derive(ctx.HeadSHA, "there is no commit whose parent could be read")
		ctx.Tag = derive(ctx.HeadSHA, "there is no commit for a tag to point at")
		s.noCommit(ctx, derive(ctx.HeadSHA, "there is no commit to read"))
		return
	}
	s.readBefore(ctx)
	s.readTag(ctx)
	s.readCommit(ctx)
}

func (s session) readBefore(ctx *Context) {
	out, err := s.ask("rev-parse", "--verify", "--quiet", "HEAD~1")
	switch code, ran := status(err); {
	case err == nil:
		ctx.BeforeSHA = Present(firstLine(out))
	case ran && code == noAnswer:
		ctx.BeforeSHA = Absent("HEAD has no parent here: it is the first commit, or the clone stops at it")
	default:
		ctx.BeforeSHA = Unknown(why(err))
	}
}

func (s session) readBranch(ctx *Context) {
	out, err := s.ask("symbolic-ref", "--quiet", "HEAD")
	switch code, ran := status(err); {
	case err == nil:
		ctx.Detached = FlagNo
		ctx.Branch = Present(strings.TrimPrefix(firstLine(out), branchPrefix))
	case ran && code == noAnswer:
		ctx.Detached = FlagYes
		ctx.Branch = Absent("HEAD is detached, so git has no branch name for it")
	default:
		reason := why(err)
		ctx.Detached = FlagUnknown
		ctx.Branch = Unknown(reason)
	}
}

func (s session) readTag(ctx *Context) {
	out, err := s.ask("tag", "--points-at", "HEAD")
	if err != nil {
		ctx.Tag = Unknown(why(err))
		return
	}
	if tag := firstLine(out); tag != "" {
		ctx.Tag = Present(tag)
		return
	}
	ctx.Tag = Absent("no tag points at HEAD")
}

func (s session) readRemote(ctx *Context) {
	out, err := s.ask("remote", "get-url", "origin")
	switch code, ran := status(err); {
	case err == nil:
		if url := firstLine(out); url != "" {
			ctx.RemoteURL = Present(url)
			return
		}
		ctx.RemoteURL = Absent("origin has no URL")
	case ran && code == remoteMissing:
		ctx.RemoteURL = Absent("the repository has no remote named origin")
	default:
		ctx.RemoteURL = Unknown(why(err))
	}
}

func (s session) readDefaultBranch(ctx *Context) {
	out, err := s.ask("symbolic-ref", "--quiet", originPrefix+"HEAD")
	switch code, ran := status(err); {
	case err == nil:
		ctx.DefaultBranch = Present(strings.TrimPrefix(firstLine(out), originPrefix))
	case ran && code == noAnswer:
		ctx.DefaultBranch = Absent("refs/remotes/origin/HEAD is not set; a runner's clone never sets it, and inside GitLab CI the name comes from CI_DEFAULT_BRANCH")
	default:
		ctx.DefaultBranch = Unknown(why(err))
	}
}

func (s session) readShallow(ctx *Context) {
	depth, depthWhy := s.boolean("rev-parse", "--is-shallow-repository")
	bare, bareWhy := s.boolean("rev-parse", "--is-bare-repository")
	noDefault, noDefaultWhy, noDefaultQuestion := s.defaultBranchMissing(ctx.DefaultName)

	probes := []struct {
		answer   Flag
		reason   string
		question string
		sign     ShallowSign
	}{
		{depth, depthWhy, "whether the clone is shallow", ShallowDepth},
		{bare, bareWhy, "whether the clone is bare", ShallowBare},
		{noDefault, noDefaultWhy, noDefaultQuestion, ShallowNoDefaultBranch},
	}

	var signs []ShallowSign
	var unanswered []string
	for _, p := range probes {
		switch p.answer {
		case FlagYes:
			signs = append(signs, p.sign)
		case FlagUnknown:
			unanswered = append(unanswered, unansweredBy(p.question, p.reason))
		case FlagNo:
		}
	}

	shallow := Shallow{Signs: signs, Reason: strings.Join(unanswered, "; ")}
	switch {
	case len(signs) > 0:
		shallow.Incomplete = FlagYes
	case len(unanswered) == 0:
		shallow.Incomplete = FlagNo
	default:
		shallow.Incomplete = FlagUnknown
	}
	ctx.Shallow = shallow
}

func (s session) defaultBranchMissing(name Value) (Flag, string, string) {
	if !name.OK() {
		return missing(name), name.Reason, "which branch is the default"
	}
	ref := originPrefix + name.Text
	question := "whether " + ref + " is in the clone"
	_, err := s.ask("rev-parse", "--verify", "--quiet", ref+"^{commit}")
	switch code, ran := status(err); {
	case err == nil:
		return FlagNo, "", question
	case ran && code == noAnswer:
		return FlagYes, "", question
	default:
		return FlagUnknown, why(err), question
	}
}

func unansweredBy(question, reason string) string {
	if reason == "" {
		return "git did not say " + question
	}
	return "git did not say " + question + ": " + reason
}

func (s session) readCommit(ctx *Context) {
	out, err := s.ask("log", "-1", "--format="+commitFormat)
	fields := strings.Split(out, nul)
	switch {
	case err != nil:
		s.noCommit(ctx, Unknown(why(err)))
	case len(fields) < commitFields:
		s.noCommit(ctx, Unknown("git log printed an answer this release cannot read"))
	default:
		ctx.Message = text(fields[0], "the commit has an empty message")
		ctx.Title = text(fields[1], "the commit message has no subject line")
		ctx.Description = text(fields[2], "the commit message is a subject line and nothing else")
		ctx.Timestamp = text(fields[3], "git gave no committer date for the commit")
		ctx.Author = text(fields[4], "git gave no author for the commit")
	}
}

func (s session) noCommit(ctx *Context, v Value) {
	ctx.Message = v
	ctx.Title = v
	ctx.Description = v
	ctx.Timestamp = v
	ctx.Author = v
}

func shortOf(sha string) Value {
	if len(sha) < shortSHALen {
		return Present(sha)
	}
	return Present(sha[:shortSHALen])
}

func missing(v Value) Flag {
	switch v.State {
	case ValueAbsent:
		return FlagYes
	case ValuePresent:
		return FlagNo
	default:
		return FlagUnknown
	}
}

func derive(on Value, absent string) Value {
	if on.State == ValueAbsent {
		return Absent(absent)
	}
	return Unknown(on.Reason)
}

func text(s, absent string) Value {
	if s == "" {
		return Absent(absent)
	}
	return Present(s)
}

func diag(format string, args ...any) errs.Error {
	return errs.Newf("", errs.Position{}, format, args...)
}
