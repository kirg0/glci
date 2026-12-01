package gitctx_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitctx"
)

const (
	qGitDir  = "rev-parse --git-dir"
	qHead    = "rev-parse --verify --quiet HEAD"
	qBefore  = "rev-parse --verify --quiet HEAD~1"
	qTag     = "tag --points-at HEAD"
	qLog     = "log -1"
	qBranch  = "symbolic-ref --quiet HEAD"
	qRemote  = "remote get-url origin"
	qOrigin  = "symbolic-ref --quiet refs/remotes/origin/HEAD"
	qShallow = "rev-parse --is-shallow-repository"
	qBare    = "rev-parse --is-bare-repository"
	qMain    = "rev-parse --verify --quiet refs/remotes/origin/main^{commit}"
)

const commitFields = 5

const (
	headSHA   = "0123456789abcdef0123456789abcdef01234567"
	shortSHA  = "01234567"
	beforeSHA = "fedcba9876543210fedcba9876543210fedcba98"
	remoteURL = "git@example.invalid:group/project.git"
	zeroes    = "0000000000000000000000000000000000000000"
)

type answer struct {
	out string
	err error
}

func says(out string) answer {
	return answer{out: out}
}

func exits(code int, stderr string) answer {
	return answer{err: &gitctx.StatusError{Code: code, Stderr: stderr}}
}

func broken() answer {
	return answer{err: errors.New(`exec: "git": executable file not found in $PATH`)}
}

type fakeGit struct {
	t       *testing.T
	answers map[string]answer

	mu    sync.Mutex
	asked []string
}

func (g *fakeGit) Run(_ context.Context, _ string, args ...string) (string, error) {
	key := g.record(args)

	a, ok := g.answers[key]
	if !ok {
		g.t.Fatalf("the reader asked `git %s`, which no case states an answer for:\n"+
			"either the question is new and the script has to state it, or an old one changed shape", strings.Join(args, " "))
	}
	return a.out, a.err
}

func (g *fakeGit) record(args []string) string {
	key := strings.Join(args, " ")
	if len(args) >= 2 && args[0] == "log" {
		g.checkFormat(args)
		key = strings.Join(args[:2], " ")
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.asked = append(g.asked, key)
	return key
}

func (g *fakeGit) checkFormat(args []string) {
	g.t.Helper()

	if len(args) != 3 || !strings.HasPrefix(args[2], "--format=") {
		g.t.Fatalf("`git %s` is not the one-commit read this package does; the script answers `git log -1 --format=...`",
			strings.Join(args, " "))
	}
	if n := strings.Count(args[2], "%x00"); n != commitFields {
		g.t.Fatalf("the commit format %q asks for %d NUL-separated fields, and the reading takes %d",
			args[2], n, commitFields)
	}
}

func (g *fakeGit) calls() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	return len(g.asked)
}

func (g *fakeGit) questions() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return append([]string(nil), g.asked...)
}

func (g *fakeGit) askedAbout(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	for _, q := range g.asked {
		if q == key {
			return true
		}
	}
	return false
}

func fullRepo() map[string]answer {
	return map[string]answer{
		qGitDir: says(".git\n"),
		qHead:   says(headSHA + "\n"),
		qBefore: says(beforeSHA + "\n"),
		qTag:    says(""),
		qLog: says(commitLog("subject line\n\nbody line\n", "subject line", "body line\n",
			"2026-01-02T03:04:05+03:00", "A Dev <dev@example.invalid>")),
		qBranch:  says("refs/heads/main\n"),
		qRemote:  says(remoteURL + "\n"),
		qOrigin:  says("refs/remotes/origin/main\n"),
		qShallow: says("false\n"),
		qBare:    says("false\n"),
		qMain:    says(beforeSHA + "\n"),
	}
}

func commitLog(message, subject, body, date, author string) string {
	return strings.Join([]string{message, subject, body, date, author}, "\x00") + "\x00\n"
}

func script(t *testing.T, changes map[string]answer) *fakeGit {
	t.Helper()

	answers := fullRepo()
	maps.Copy(answers, changes)
	return &fakeGit{t: t, answers: answers}
}

func read(t *testing.T, changes map[string]answer) (gitctx.Context, errs.List, *fakeGit) {
	t.Helper()

	git := script(t, changes)
	ctx, list := gitctx.Reader{Root: "/stated/root", Git: git}.Read(context.Background())
	checkReasons(t, ctx)
	return ctx, list, git
}

func values(ctx gitctx.Context) map[string]gitctx.Value {
	return map[string]gitctx.Value{
		"HeadSHA":       ctx.HeadSHA,
		"ShortSHA":      ctx.ShortSHA,
		"BeforeSHA":     ctx.BeforeSHA,
		"Branch":        ctx.Branch,
		"Tag":           ctx.Tag,
		"RemoteURL":     ctx.RemoteURL,
		"DefaultBranch": ctx.DefaultBranch,
		"DefaultName":   ctx.DefaultName,
		"Message":       ctx.Message,
		"Title":         ctx.Title,
		"Description":   ctx.Description,
		"Timestamp":     ctx.Timestamp,
		"Author":        ctx.Author,
	}
}

func shape(ctx gitctx.Context) map[string]string {
	out := map[string]string{
		"Asked":              fmt.Sprintf("%v", ctx.Asked),
		"Repo":               ctx.Repo.String(),
		"Detached":           ctx.Detached.String(),
		"Shallow.Incomplete": ctx.Shallow.Incomplete.String(),
		"Shallow.Signs":      renderSigns(ctx.Shallow.Signs),
		"Shallow.Reason":     renderReason(ctx.Shallow.Reason),
	}
	for name, v := range values(ctx) {
		out[name] = renderValue(v)
	}
	return out
}

func renderReason(reason string) string {
	if reason == "" {
		return "empty"
	}
	return "given"
}

func renderValue(v gitctx.Value) string {
	if v.State == gitctx.ValuePresent {
		return fmt.Sprintf("present(%q)", v.Text)
	}
	return v.State.String()
}

func renderSigns(signs []gitctx.ShallowSign) string {
	names := make([]string, 0, len(signs))
	for _, s := range signs {
		names = append(names, s.String())
	}
	return "[" + strings.Join(names, " ") + "]"
}

func fullShape() map[string]string {
	return map[string]string{
		"Asked":              "true",
		"Repo":               "yes",
		"Detached":           "no",
		"Shallow.Incomplete": "no",
		"Shallow.Signs":      "[]",
		"Shallow.Reason":     "empty",
		"HeadSHA":            fmt.Sprintf("present(%q)", headSHA),
		"ShortSHA":           fmt.Sprintf("present(%q)", shortSHA),
		"BeforeSHA":          fmt.Sprintf("present(%q)", beforeSHA),
		"Branch":             `present("main")`,
		"Tag":                "absent",
		"RemoteURL":          fmt.Sprintf("present(%q)", remoteURL),
		"DefaultBranch":      `present("main")`,
		"DefaultName":        `present("main")`,
		"Message":            `present("subject line\n\nbody line\n")`,
		"Title":              `present("subject line")`,
		"Description":        `present("body line\n")`,
		"Timestamp":          `present("2026-01-02T03:04:05+03:00")`,
		"Author":             `present("A Dev <dev@example.invalid>")`,
	}
}

func blankShape() map[string]string {
	out := map[string]string{
		"Asked":              "false",
		"Repo":               "unknown",
		"Detached":           "unknown",
		"Shallow.Incomplete": "unknown",
		"Shallow.Signs":      "[]",
		"Shallow.Reason":     "empty",
	}
	for name := range values(gitctx.Context{}) {
		out[name] = "unknown"
	}
	return out
}

func want(base, changes map[string]string) map[string]string {
	maps.Copy(base, changes)
	return base
}

func checkReasons(t *testing.T, ctx gitctx.Context) {
	t.Helper()

	for name, v := range values(ctx) {
		if v.State == gitctx.ValuePresent {
			if v.Reason != "" {
				t.Errorf("%s is present and still carries the reason %q", name, v.Reason)
			}
			continue
		}
		if strings.TrimSpace(v.Reason) == "" {
			t.Errorf("%s is %s with no reason: whoever prints the missing value has nothing to print beside it", name, v.State)
		}
		if v.Text != "" {
			t.Errorf("%s is %s and still carries the text %q: a field that is not there must not read like one that is",
				name, v.State, v.Text)
		}
	}
}

func findDiag(t *testing.T, list errs.List, substr string) errs.Error {
	t.Helper()

	for _, e := range list.Errs {
		if strings.Contains(e.Msg, substr) {
			return e
		}
	}
	t.Fatalf("no diagnostic mentions %q; the list holds:\n%s", substr, list.Error())
	return errs.Error{}
}
