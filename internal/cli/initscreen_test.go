package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui"
)

const (
	isMaster = "zzz-screen-master"
	isToken  = "zzz-screen-token"
	// Plain http keeps the limit requests from being sent anywhere
	isURL = "http://gitlab.invalid"

	isCI = "build:\n  script: [echo]\n"

	isNewPassword    = "new master password: "
	isRepeatPassword = "repeat the new master password: "
	isStorePassword  = "glci master password: "
	isURLPrompt      = "GitLab URL (empty to skip): "
	isTokenPrompt    = "GitLab token GITLAB_TOKEN for http://gitlab.invalid (empty to skip): "

	isWarning   = "glci: warning: the master password cannot be recovered: losing it loses every secret in secrets.enc, keep it in a password manager\n"
	isCanceling = "glci: canceling the run\n"
)

type isStdin struct {
	strings.Reader
	terminal bool
}

func (s *isStdin) IsTerminal() bool { return s.terminal }

type isAsked struct {
	Prompt string
	Secret bool
}

type isDriver struct {
	t       *testing.T
	replies []string
	// Index of the question the screen quits on; -1 answers them all
	quitAt int
	// Cancels the command before the last reply instead of leaving it unanswered
	cancelThenReply context.CancelFunc
	leaveAfterReply bool

	calls  int
	asked  []isAsked
	tape   []string
	log    []string
	sent   [][]byte
	closed bool
}

func isDrive(t *testing.T, replies ...string) *isDriver {
	t.Helper()

	return &isDriver{t: t, replies: replies, quitAt: -1}
}

func (d *isDriver) run(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
	d.calls++
	if opts.Init == nil {
		d.t.Error("the screen was opened without the Init channel")

		return nil
	}
	timeout := time.After(60 * time.Second)
	for {
		select {
		case step, ok := <-opts.Init:
			if !ok {
				d.closed = true

				return nil
			}
			if step.Question == nil {
				d.tape = append(d.tape, step.Line)
				d.log = append(d.log, "line "+step.Line)

				continue
			}
			i := len(d.asked)
			d.asked = append(d.asked, isAsked{step.Question.Prompt, step.Question.Secret})
			d.log = append(d.log, "ask "+step.Question.Prompt)
			if i == d.quitAt && d.cancelThenReply == nil {
				return nil
			}
			if i >= len(d.replies) {
				d.t.Errorf("question %d %q was not expected", i, step.Question.Prompt)

				return nil
			}
			answer := []byte(d.replies[i])
			d.sent = append(d.sent, answer)
			if i == d.quitAt {
				d.cancelThenReply()
				step.Question.Reply(answer)
				// A screen slower than the wizard: the cancel has to be announced even so
				time.Sleep(200 * time.Millisecond)

				return nil
			}
			step.Question.Reply(answer)
			if d.leaveAfterReply && i == len(d.replies)-1 {
				return nil
			}
		case <-timeout:
			d.t.Error("the Init channel was not closed in 60s")

			return nil
		}
	}
}

func (d *isDriver) wiped() {
	d.t.Helper()

	for i, b := range d.sent {
		if !bytes.Equal(b, make([]byte, len(b))) {
			d.t.Errorf("answer %d (%q) is still in memory after the command", i, d.asked[i].Prompt)
		}
	}
}

type isCase struct {
	ctx    context.Context
	stdin  bool
	stdout bool
	screen tuiFunc
	args   []string
}

func isExecute(t *testing.T, c isCase) cliRun {
	t.Helper()

	if c.ctx == nil {
		c.ctx = context.Background()
	}
	var out interface {
		io.Writer
		fmt.Stringer
	} = &strings.Builder{}
	if c.stdout {
		out = &terminalBuilder{}
	}
	var errOut strings.Builder
	root := newTree(t)
	root.SetArgs(c.args)
	root.SetIn(&isStdin{terminal: c.stdin})
	root.SetOut(out)
	root.SetErr(&errOut)
	root.SetContext(cli.WithTUIRunner(c.ctx, c.screen))

	done := make(chan int, 1)
	go func() { done <- cli.ExecuteRoot(root) }()
	select {
	case code := <-done:
		return cliRun{code: code, stdout: out.String(), stderr: errOut.String()}
	case <-time.After(90 * time.Second):
		t.Fatalf("glci %v did not return in 90s", c.args)

		return cliRun{}
	}
}

func isOnScreen(t *testing.T, dir string, d *isDriver) cliRun {
	t.Helper()

	return isExecute(t, isCase{stdin: true, stdout: true, screen: d.run, args: []string{"init", "-C", dir}})
}

func isProject(t *testing.T) string {
	t.Helper()

	dir := secretsScratch(t)
	writeTree(t, dir, map[string]string{".gitlab-ci.yml": isCI})

	return dir
}

func isFiles(t *testing.T, dir string) map[string]string {
	t.Helper()

	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		// Reading a store takes its lock, and the empty lock file stays
		if rel = filepath.ToSlash(rel); rel != ".glci/secrets.lock" {
			files[rel] = string(data)
		}

		return err
	})
	if err != nil {
		t.Fatalf("walking the project: %v", err)
	}

	return files
}

type isTTY struct {
	replies []string
}

func (f *isTTY) IsTerminal() bool { return true }

func (f *isTTY) ReadPassword(string) ([]byte, error) {
	if len(f.replies) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	next := f.replies[0]
	f.replies = f.replies[1:]

	return []byte(next), nil
}

// The plain wizard over a scripted terminal, with the question texts taken out of stderr
func isPlain(t *testing.T, dir, url string, secrets ...string) (stdout, stderr string) {
	t.Helper()

	var out, errOut strings.Builder
	err := app.Init{
		Store: app.SecretStore{
			Root:   dir,
			Term:   &isTTY{replies: secrets},
			In:     strings.NewReader(url + "\n"),
			Out:    &out,
			Prompt: &errOut,
			Now:    time.Now,
			Ctx:    context.Background(),
		},
		Lint: app.LintOptions{File: ".gitlab-ci.yml", Root: dir},
		Em:   events.NewEmitter(report.NewPretty(&out, &errOut, report.Symbols, report.NoColor), nil),
		Ctx:  context.Background(),
	}.Run()
	stderr = strings.Replace(errOut.String(), isURLPrompt, "", 1)
	if err != nil {
		stderr += "glci: " + err.Error() + "\n"
	}

	return out.String(), stderr
}

func isSortedLines(parts ...string) []string {
	var lines []string
	for _, p := range parts {
		for line := range strings.Lines(p) {
			lines = append(lines, strings.TrimSuffix(line, "\n"))
		}
	}
	slices.Sort(lines)

	return lines
}

func isNothingLeaked(t *testing.T, got cliRun, tape []string) {
	t.Helper()

	all := got.stdout + got.stderr + strings.Join(tape, "\n")
	for _, banned := range []string{isMaster, isToken, isNewPassword, isRepeatPassword, isStorePassword, isURLPrompt, isTokenPrompt} {
		if strings.Contains(all, banned) {
			t.Errorf("%q reached the tape or the output:\n%s", banned, all)
		}
	}
}

// Not parallel, here and below: init reads GLCI_MASTER_PASSWORD from the process environment
func TestInitScreenRepeatsTheTapeAsPlainPrintsIt(t *testing.T) {
	skipOnTerminal(t)
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	mine, ref := isProject(t), isProject(t)
	questions := []isAsked{{isNewPassword, true}, {isRepeatPassword, true}, {isURLPrompt, false}, {isTokenPrompt, true}}

	for _, round := range []struct {
		name    string
		replies []string
		asked   []isAsked
		plain   []string
		url     string
	}{
		{name: "a new project", replies: []string{isMaster, isMaster, isURL, isToken}, asked: questions, plain: []string{isMaster, isMaster, isToken}, url: isURL},
		{name: "again over the finished project", replies: []string{isMaster}, asked: []isAsked{{isStorePassword, true}}, plain: []string{isMaster}},
	} {
		d := isDrive(t, round.replies...)
		got := isOnScreen(t, mine, d)
		wantOut, wantErr := isPlain(t, ref, round.url, round.plain...)

		if got.code != 0 || d.calls != 1 || !d.closed {
			t.Fatalf("%s: code %d, screens %d, closed %v\nstderr: %s", round.name, got.code, d.calls, d.closed, got.stderr)
		}
		if diff := cmp.Diff(round.asked, d.asked); diff != "" {
			t.Errorf("%s: questions (-want +got):\n%s", round.name, diff)
		}
		if !strings.Contains(wantOut, "config: ") {
			t.Fatalf("%s: control: plain printed no steps: %q %q", round.name, wantOut, wantErr)
		}
		if diff := cmp.Diff(wantOut, got.stdout); diff != "" {
			t.Errorf("%s: stdout (-plain +screen):\n%s", round.name, diff)
		}
		if diff := cmp.Diff(wantErr, got.stderr); diff != "" {
			t.Errorf("%s: stderr (-plain +screen):\n%s", round.name, diff)
		}
		if diff := cmp.Diff(isSortedLines(wantOut, wantErr), isSortedLines(strings.Join(d.tape, "\n"))); diff != "" {
			t.Errorf("%s: tape (-plain +screen):\n%s", round.name, diff)
		}
		isNothingLeaked(t, got, d.tape)
		d.wiped()
		if round.url != "" {
			warning := slices.Index(d.log, "line "+strings.TrimSuffix(isWarning, "\n"))
			if ask := slices.Index(d.log, "ask "+isNewPassword); warning < 0 || warning > ask {
				t.Errorf("the warning does not stand above the password question:\n%s", strings.Join(d.log, "\n"))
			}
		}
	}
	for _, name := range []string{".glci/config.yml", ".glci/secrets.enc", ".gitignore"} {
		if _, ok := isFiles(t, mine)[name]; !ok {
			t.Errorf("%s was not written", name)
		}
	}
}

func TestInitScreenErrorIsTheLastLineAndPrintedOnce(t *testing.T) {
	skipOnTerminal(t)
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	const badURL = "glci: invalid GitLab URL: the scheme must be http or https, want an address such as https://gitlab.example.com"
	tests := []struct {
		name    string
		why     string
		store   bool
		replies []string
		url     string
		secrets []string
		code    int
		last    string
	}{
		{name: "passwords differ", why: "a wrong answer ends the wizard, it does not ask again", replies: []string{"one", "two"}, secrets: []string{"one", "two"}, code: 3, last: "glci: the passwords do not match"},
		{name: "empty password", why: "a wrong answer ends the wizard, it does not ask again", replies: []string{"", ""}, secrets: []string{"", ""}, code: 3, last: "glci: the new master password is empty"},
		{name: "bad URL", why: "a wrong answer ends the wizard, it does not ask again", replies: []string{isMaster, isMaster, "ftp://zzz"}, url: "ftp://zzz", secrets: []string{isMaster, isMaster}, code: 3, last: badURL},
		{name: "wrong password of a store", why: "the secret store failed", store: true, replies: []string{"zzz-wrong"}, secrets: []string{"zzz-wrong"}, code: 5, last: "glci: secrets: wrong master password"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mine, ref := isProject(t), isProject(t)
			if tc.store {
				writeSecretStore(t, mine, isMaster, nil)
				writeSecretStore(t, ref, isMaster, nil)
			}
			before := isFiles(t, mine)
			d := isDrive(t, tc.replies...)
			got := isOnScreen(t, mine, d)
			wantOut, wantErr := isPlain(t, ref, tc.url, tc.secrets...)

			if got.code != tc.code || !d.closed {
				t.Fatalf("why: %s\ncode %d, want %d, closed %v\nstderr: %s", tc.why, got.code, tc.code, d.closed, got.stderr)
			}
			if len(d.tape) == 0 || d.tape[len(d.tape)-1] != tc.last {
				t.Errorf("why: %s\nthe last line of the tape is not %q: %q", tc.why, tc.last, d.tape)
			}
			if n := strings.Count(got.stderr, tc.last+"\n"); n != 1 || !strings.HasSuffix(got.stderr, tc.last+"\n") {
				t.Errorf("why: %s\nthe error is printed %d times, want once and last:\n%s", tc.why, n, got.stderr)
			}
			if diff := cmp.Diff(wantOut, got.stdout); diff != "" {
				t.Errorf("stdout (-plain +screen):\n%s", diff)
			}
			if diff := cmp.Diff(wantErr, got.stderr); diff != "" {
				t.Errorf("stderr (-plain +screen):\n%s", diff)
			}
			if diff := cmp.Diff(before, isFiles(t, mine)); diff != "" {
				t.Errorf("why: nothing is on disk yet (-before +after):\n%s", diff)
			}
			d.wiped()
		})
	}
}

func TestInitScreenCancelLeavesNothing(t *testing.T) {
	skipOnTerminal(t)

	const (
		absent = "config: .glci/config.yml is absent: it is written at the end\npipeline: .gitlab-ci.yml\n"
		named  = absent + "gitlab: " + isURL + "\n"
		open   = absent + "secrets: unlocked .glci/secrets.enc\n"
	)
	fresh := []string{isMaster, isMaster, isURL, isToken}
	old := []string{isMaster, isURL, isToken}
	tests := []struct {
		name    string
		store   bool
		env     string
		replies []string
		quitAt  int
		reply   bool
		stdout  string
		stderr  string
	}{
		{name: "on the new password", replies: fresh, quitAt: 0, stdout: absent, stderr: isCanceling + isWarning},
		{name: "on the repeated password", replies: fresh, quitAt: 1, stdout: absent, stderr: isCanceling + isWarning},
		{name: "on the URL", replies: fresh, quitAt: 2, stdout: absent, stderr: isCanceling + isWarning},
		{name: "on the token", replies: fresh, quitAt: 3, stdout: named, stderr: isCanceling + isWarning},
		{name: "on the password of a store", store: true, replies: old, quitAt: 0, stdout: absent, stderr: isCanceling},
		{name: "on the URL with a store", store: true, replies: old, quitAt: 1, stdout: open, stderr: isCanceling},
		{name: "on the URL, password from the environment", env: isMaster, replies: old[1:], quitAt: 0, stdout: absent, stderr: isCanceling + isWarning},
		{name: "on the token, password from the environment", env: isMaster, replies: old[1:], quitAt: 1, stdout: named, stderr: isCanceling + isWarning},
		{name: "on the URL with a store, password from the environment", store: true, env: isMaster, replies: old[1:], quitAt: 0, stdout: open, stderr: isCanceling},
		{name: "on the token with a store, password from the environment", store: true, env: isMaster, replies: old[1:], quitAt: 1, stdout: open + "gitlab: " + isURL + "\n", stderr: isCanceling},
		{name: "after the last answer", replies: fresh, quitAt: 3, reply: true, stdout: named, stderr: isCanceling + isWarning},
		{name: "after an empty last answer", replies: []string{isMaster, isMaster, isURL, ""}, quitAt: 3, reply: true, stdout: named, stderr: isCanceling + isWarning},
		{name: "after the URL answer", replies: fresh, quitAt: 2, reply: true, stdout: absent, stderr: isCanceling + isWarning},
	}
	for _, tc := range tests {
		for _, ignored := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, gitignore=%v", tc.name, ignored), func(t *testing.T) {
				t.Setenv("GLCI_MASTER_PASSWORD", tc.env)
				dir := isProject(t)
				if ignored {
					writeTree(t, dir, map[string]string{".gitignore": "zzz\n"})
				}
				if tc.store {
					writeSecretStore(t, dir, isMaster, nil)
				}
				before := isFiles(t, dir)

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				d := isDrive(t, tc.replies...)
				d.quitAt = tc.quitAt
				if tc.reply {
					d.cancelThenReply = cancel
				}
				got := isExecute(t, isCase{ctx: ctx, stdin: true, stdout: true, screen: d.run, args: []string{"init", "-C", dir}})

				if len(d.asked) != tc.quitAt+1 {
					t.Fatalf("control: %d questions were asked, want %d: %v", len(d.asked), tc.quitAt+1, d.asked)
				}
				if got.code != 3 {
					t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
				}
				if diff := cmp.Diff(tc.stdout, got.stdout); diff != "" {
					t.Errorf("stdout (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(tc.stderr, got.stderr); diff != "" {
					t.Errorf("stderr (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(before, isFiles(t, dir)); diff != "" {
					t.Errorf("why: a canceled wizard leaves nothing (-before +after):\n%s", diff)
				}
				d.wiped()
			})
		}
	}
}

func TestInitScreenLeftBeforeItReadsAnything(t *testing.T) {
	skipOnTerminal(t)
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	dir := isProject(t)
	before := isFiles(t, dir)
	got := isExecute(t, isCase{stdin: true, stdout: true, args: []string{"init", "-C", dir},
		screen: func(context.Context, io.Reader, io.Writer, tui.Options) error { return nil }})

	if got.code != 3 || strings.Count(got.stderr, isCanceling) != 1 || strings.Contains(got.stderr, "context canceled") {
		t.Errorf("code %d, want 3 and one line on the cancel\nstderr: %s", got.code, got.stderr)
	}
	if diff := cmp.Diff(before, isFiles(t, dir)); diff != "" {
		t.Errorf("files (-before +after):\n%s", diff)
	}
}

func TestInitScreenLeftRightAfterTheLastAnswerClearsIt(t *testing.T) {
	skipOnTerminal(t)
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	d := isDrive(t, isMaster, isMaster, isURL, isToken)
	d.leaveAfterReply = true
	got := isOnScreen(t, isProject(t), d)
	if len(d.sent) != 4 || (got.code != 0 && got.code != 3) {
		t.Fatalf("control: code %d, %d answers\nstderr: %s", got.code, len(d.sent), got.stderr)
	}
	d.wiped()
}

func TestInitScreenScreenPanicReachesExecute(t *testing.T) {
	skipOnTerminal(t)
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	dir := isProject(t)
	var tape []string
	got := isExecute(t, isCase{stdin: true, stdout: true, args: []string{"init", "-C", dir},
		screen: func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
			for step := range opts.Init {
				if step.Question != nil {
					break
				}
				tape = append(tape, step.Line)
			}
			panic("zzz screen broke")
		}})

	if len(tape) != 3 {
		t.Fatalf("control: tape before the question: %q", tape)
	}
	if got.code != 5 {
		t.Errorf("exit code = %d, want 5", got.code)
	}
	if want := isWarning + "glci: internal error: zzz screen broke\n"; got.stderr != want {
		t.Errorf("why: the tape is repeated, then the panic; no cancel line\nstderr = %q, want %q", got.stderr, want)
	}
	if want := "config: .glci/config.yml is absent: it is written at the end\npipeline: .gitlab-ci.yml\n"; got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
}

func TestInitOpensItsScreenOnlyWhenItCanAsk(t *testing.T) {
	skipOnTerminal(t)
	t.Setenv("GLCI_MASTER_PASSWORD", isMaster)

	tests := []struct {
		name    string
		why     string
		args    []string
		stdin   bool
		stdout  bool
		screens int
		code    int
	}{
		{name: "both terminals", why: "the default on a terminal is the screen", stdin: true, stdout: true, screens: 1},
		{name: "both terminals, --output tui", why: "the screen opens only when it can ask", args: []string{"--output", "tui"}, stdin: true, stdout: true, screens: 1},
		{name: "stdin is not a terminal", why: "the password must not come from a pipe", stdout: true},
		{name: "stdin is not a terminal, --output tui", why: "plain without a word", args: []string{"--output", "tui"}, stdout: true},
		{name: "--non-interactive", why: "the screen opens only when it can ask", args: []string{"--non-interactive"}, stdin: true, stdout: true},
		{name: "--non-interactive, --output tui", why: "the screen opens only when it can ask", args: []string{"--non-interactive", "--output", "tui"}, stdin: true, stdout: true},
		{name: "stdout is not a terminal", why: "the screen opens only when it can ask", stdin: true},
		{name: "stdout is not a terminal, --output tui", why: "the screen opens only when it can ask", args: []string{"--output", "tui"}, stdin: true},
		{name: "--output plain", why: "the screen opens only when it can ask", args: []string{"--output", "plain"}, stdin: true, stdout: true},
		{name: "--output json", why: "init has no event stream", args: []string{"--output", "json"}, stdin: true, stdout: true, code: 3},
		{name: "--output json off a terminal", why: "init has no event stream", args: []string{"--output", "json"}, code: 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := isProject(t)
			d := isDrive(t, "")
			got := isExecute(t, isCase{stdin: tc.stdin, stdout: tc.stdout, screen: d.run, args: append([]string{"init", "-C", dir}, tc.args...)})

			if d.calls != tc.screens || got.code != tc.code {
				t.Errorf("why: %s\nscreens %d, code %d; want %d and %d\nstderr: %s", tc.why, d.calls, got.code, tc.screens, tc.code, got.stderr)
			}
			_, wrote := isFiles(t, dir)[".glci/config.yml"]
			if wrote != (tc.code == 0) {
				t.Errorf("why: %s\nconfig.yml written = %v", tc.why, wrote)
			}
			if said := strings.Contains(got.stdout, "config: wrote .glci/config.yml\n"); said != (tc.code == 0) {
				t.Errorf("why: %s\nstdout = %q", tc.why, got.stdout)
			}
		})
	}
}

func TestEveryScreenCommandTakesOutputTUI(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", isMaster)
	skipOnTerminal(t)

	extra := map[string][]string{
		"init":     nil,
		"check":    nil,
		"run":      {"--non-interactive"},
		"tree":     nil,
		"matrix":   nil,
		"show":     {"build"},
		"diff":     {"alpha", "zeta"},
		"profiles": nil,
	}

	walked := 0
	for _, spec := range cli.Commands() {
		if !spec.Screen {
			continue
		}
		walked++
		for _, terminal := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, terminal=%v", spec.Name, terminal), func(t *testing.T) {
				args, known := extra[spec.Name]
				if !known {
					t.Fatalf("command %q has a screen and no row here: name the arguments it needs", spec.Name)
				}
				dir := profileScreenDir(t)
				if spec.Name == "run" {
					writeTree(t, dir, map[string]string{".gitlab-ci.yml": "compile:\n  script: [x]\n  when: manual\n  allow_failure: true\n"})
				}
				argv := pinVersion(append(append(strings.Fields(spec.Name), args...), "-C", dir, "--output", "tui"))

				screen := func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
					timeout := time.After(60 * time.Second)
					for evs, steps := opts.Events, opts.Init; ; {
						select {
						case _, ok := <-evs:
							if !ok {
								return nil
							}
						case _, ok := <-steps:
							if !ok {
								return nil
							}
						case <-timeout:
							t.Error("the screen saw no end in 60s")

							return nil
						}
					}
				}
				got := isExecute(t, isCase{stdin: terminal, stdout: terminal, screen: screen, args: argv})

				if spec.Name != "run" && got.code == 3 {
					t.Errorf("glci %v: exit code 3, the command line was refused\nstderr: %s", argv, got.stderr)
				}
				if strings.Contains(got.stderr, "not implemented") {
					t.Errorf("glci %v: stderr: %s", argv, got.stderr)
				}
			})
		}
	}
	if walked == 0 {
		t.Fatal("no command of the registry has a screen; the gate walked nothing")
	}
}
