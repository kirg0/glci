package cli_test

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

const agentIdle = "glci agent is not running"

func agentCommandNamed(name string) bool { return name == "agent" || strings.HasPrefix(name, "agent ") }

// A socket path has 103 bytes; t.TempDir holds the name of the test
func agentDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "cg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return filepath.Join(dir, "d")
}

func runWith(ctx context.Context, t *testing.T, args []string) cliRun {
	t.Helper()

	var out, errOut strings.Builder
	root := newTree(t)
	root.SetArgs(pinVersion(args))
	root.SetOut(&out)
	root.SetErr(&errOut)
	code := cli.Report(&errOut, root.ExecuteContext(ctx))

	return ranCLI(code, out.String(), errOut.String())
}

func atAgent(t *testing.T, dir string, args ...string) cliRun {
	t.Helper()

	return runWith(cli.WithAgentDir(context.Background(), dir), t, args)
}

type foreground struct {
	dir    string
	cancel context.CancelFunc
	done   chan cliRun
	ended  chan struct{}
}

// startAgent is glci agent start --foreground in this process
func startAgent(t *testing.T, extra ...string) *foreground {
	t.Helper()

	f := &foreground{dir: agentDir(t), done: make(chan cliRun, 1), ended: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel

	var out, errOut strings.Builder
	root := newTree(t)
	root.SetArgs(append([]string{"agent", "start", "--foreground"}, extra...))
	root.SetOut(&out)
	root.SetErr(&errOut)
	go func() {
		defer close(f.ended)
		code := cli.Report(&errOut, root.ExecuteContext(cli.WithAgentDir(ctx, f.dir)))
		f.done <- ranCLI(code, out.String(), errOut.String())
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-f.ended:
		case <-time.After(15 * time.Second):
			t.Error("the agent did not end")
		}
	})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, running, err := app.AgentStatus(context.Background(), f.dir); err == nil && running {
			return f
		}
		select {
		case got := <-f.done:
			t.Fatalf("the agent ended at once: code %d, stderr %q", got.code, got.stderr)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent does not answer")
		}
	}
}

func (f *foreground) result(t *testing.T) cliRun {
	t.Helper()

	select {
	case got := <-f.done:
		return got
	case <-time.After(15 * time.Second):
		t.Fatal("the agent did not end")

		return cliRun{}
	}
}

func agentState(t *testing.T, dir string) app.AgentState {
	t.Helper()

	st, running, err := app.AgentStatus(context.Background(), dir)
	if err != nil || !running {
		t.Fatalf("AgentStatus: running %v, %v", running, err)
	}

	return st
}

func untilText(st app.AgentState) string { return st.Until.Local().Format(time.RFC3339) }

func wantRun(t *testing.T, why string, got cliRun, code int, stdout, stderr string) {
	t.Helper()

	if diff := cmp.Diff([]string{fmt.Sprint(code), stdout, stderr}, []string{fmt.Sprint(got.code), got.stdout, got.stderr}); diff != "" {
		t.Errorf("why: %s\ncode, stdout, stderr (-want +got):\n%s", why, diff)
	}
}

func TestAgentCommandTextsAndCodes(t *testing.T) {
	t.Parallel()

	t.Run("without an agent", func(t *testing.T) {
		t.Parallel()

		dir := agentDir(t)
		wantRun(t, "ADR-0478 D11", atAgent(t, dir, "agent", "status"), 3, "", "glci: "+agentIdle+"\n")
		wantRun(t, "ADR-0478 D11", atAgent(t, dir, "agent", "stop"), 0, agentIdle+"\n", "")
		if got := atAgent(t, dir, "agent"); got.code != 3 || got.stdout != "" {
			t.Errorf("why: SPEC §6.7, no subcommand is code 3\ncode %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("why: SPEC §24.2, only start makes the directory\nLstat = %v", err)
		}
	})

	t.Run("start, status, second start, stop", func(t *testing.T) {
		t.Parallel()

		before := time.Now()
		f := startAgent(t, "--ttl", "2h")
		st := agentState(t, f.dir)
		if d := st.Until.Sub(before); d < 2*time.Hour-2*time.Second || d > 2*time.Hour+15*time.Second {
			t.Errorf("why: --ttl 2h\nuntil is %v after the start", d)
		}
		line := fmt.Sprintf("pid %d, keys 0, until %s", os.Getpid(), untilText(st))
		wantRun(t, "ADR-0478 D11", atAgent(t, f.dir, "agent", "status"), 0, "glci agent is running: "+line+"\n", "")
		wantRun(t, "ADR-0478 D11", atAgent(t, f.dir, "agent", "start"), 0, "glci agent is already running: "+line+"\n", "")
		wantRun(t, "ADR-0478 D11", atAgent(t, f.dir, "agent", "start", "--ttl", "3h"), 0, "glci agent is already running: "+line+"; --ttl is not applied\n", "")
		wantRun(t, "ADR-0478 D11", atAgent(t, f.dir, "agent", "start", "--foreground"), 3, "", "glci: glci agent is already running\n")
		if after := agentState(t, f.dir); !after.Until.Equal(st.Until) {
			t.Errorf("why: SPEC §6.7, the earlier lifetime stays\nuntil moved from %v to %v", st.Until, after.Until)
		}
		wantRun(t, "ADR-0478 D11", atAgent(t, f.dir, "agent", "stop"), 0, "glci agent stopped\n", "")
		wantRun(t, "stop ends the foreground start with 0", f.result(t), 0,
			fmt.Sprintf("glci agent started: pid %d, keys are kept until %s\n", os.Getpid(), untilText(st)), "")
		wantRun(t, "stopped", atAgent(t, f.dir, "agent", "status"), 3, "", "glci: "+agentIdle+"\n")
	})

	t.Run("canceled", func(t *testing.T) {
		t.Parallel()

		f := startAgent(t)
		st := agentState(t, f.dir)
		if d := time.Until(st.Until); d < 8*time.Hour-time.Minute || d > 8*time.Hour+time.Second {
			t.Errorf("why: SPEC §6.7, 8h by default\n%v left", d)
		}
		f.cancel()
		if got := f.result(t); got.code != 0 {
			t.Errorf("why: SPEC §4.3, Ctrl-C ends the foreground agent with 0\ncode %d, stderr %q", got.code, got.stderr)
		}
	})

	for _, ttl := range []string{"1m", "24h"} {
		t.Run("ttl "+ttl, func(t *testing.T) {
			t.Parallel()

			startAgent(t, "--ttl", ttl)
		})
	}

	for _, ttl := range []string{"", "zzz", "59s", "30s", "24h1s", "25h", "-1h", "8"} {
		t.Run("bad ttl "+ttl, func(t *testing.T) {
			t.Parallel()

			dir := agentDir(t)
			for _, extra := range [][]string{nil, {"--foreground"}} {
				got := atAgent(t, dir, append([]string{"agent", "start", "--ttl", ttl}, extra...)...)
				wantRun(t, "ADR-0478 D11", got, 3, "", "glci: invalid value "+strconv.Quote(ttl)+" for --ttl: a duration from 1m to 24h, for example 8h\n")
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Errorf("a refused start made the directory: %v", err)
			}
		})
	}

	t.Run("a directory that cannot be used", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(testfs.TempDir(t), "f")
		writeFile(t, path, "zzz")
		got := atAgent(t, path, "agent", "start", "--foreground")
		if got.code != 3 || got.stderr == "" || got.stdout != "" {
			t.Errorf("why: SPEC §6.7, code 3\ncode %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
		}
	})
}

func TestAgentCommandsRefuseTheFlagsOfAProject(t *testing.T) {
	t.Parallel()

	f := startAgent(t)
	out := testfs.TempDir(t)
	stream, report := filepath.Join(out, "s.json"), filepath.Join(out, "r.xml")
	writeFile(t, stream, "zzz-previous")
	writeFile(t, report, "zzz-previous")
	refused := [][]string{
		{"--json", stream}, {"--junit", report}, {"--output", "json"}, {"--output", "json-brief"},
		{"--cwd", out}, {"--file", "ci.yml"}, {"--profile", "zzz"}, {"--password-command", "echo zzz"},
	}
	for _, command := range []string{"start", "status", "stop"} {
		for _, flags := range refused {
			got := atAgent(t, f.dir, append([]string{"agent", command}, flags...)...)
			if got.code != 3 || got.stdout != "" || !strings.Contains(got.stderr, flags[0]) && !strings.Contains(got.stderr, strings.TrimLeft(flags[0], "-")) {
				t.Errorf("why: SPEC §6.7, code 3\nagent %s %v: code %d, stdout %q, stderr %q", command, flags, got.code, got.stdout, got.stderr)
			}
		}
	}
	agentState(t, f.dir)
	for _, path := range []string{stream, report} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "zzz-previous" {
			t.Errorf("why: a usage error keeps the report of the previous run\n%s = %q, %v", path, data, err)
		}
	}
	if got := atAgent(t, f.dir, "agent", "status", "--json", stream); !strings.Contains(got.stderr, "one agent serves every project of the user") {
		t.Errorf("stderr = %q, want the reason", got.stderr)
	}
	for _, flags := range [][]string{{"--non-interactive"}, {"--no-color"}, {"--output", "plain"}} {
		if got := atAgent(t, f.dir, append([]string{"agent", "status"}, flags...)...); got.code != 0 {
			t.Errorf("why: SPEC §6.7, an honoured flag\nagent status %v: code %d, stderr %q", flags, got.code, got.stderr)
		}
	}
}

// Not parallel: GITLAB_CI is read from the process environment
func TestAgentStartIsRefusedInsideGitLabCI(t *testing.T) {
	f := startAgent(t)
	t.Setenv("GITLAB_CI", "true")
	dir := agentDir(t)
	const want = "glci: glci agent start is refused under GITLAB_CI=true: set GLCI_MASTER_PASSWORD instead\n"
	for _, args := range [][]string{{"agent", "start"}, {"agent", "start", "--foreground"}} {
		wantRun(t, "ADR-0478 D11", atAgent(t, dir, args...), 3, "", want)
	}
	wantRun(t, "refused even over a running agent", atAgent(t, f.dir, "agent", "start"), 3, "", want)
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("a refused start made the directory: %v", err)
	}
}

// fakeSocket answers every request with reply; nil never answers
func fakeSocket(t *testing.T, reply []byte) (dir string) {
	t.Helper()

	dir = agentDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "agent.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := l.AcceptUnix()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
				_, _ = io.ReadFull(conn, make([]byte, 72))
				if reply != nil {
					_, _ = conn.Write(reply)

					return
				}
				_, _ = io.Copy(io.Discard, conn)
			})
		}
	})
	t.Cleanup(func() {
		_ = l.Close()
		wg.Wait()
	})

	return dir
}

func otherProtocol() []byte {
	reply := make([]byte, 56)
	copy(reply, "GLCA\x02\x02")

	return reply
}

func TestAgentCommandsAgainstAnAgentTheyCannotUse(t *testing.T) {
	t.Parallel()

	const protocol = "glci: cannot use the glci agent: it speaks another protocol: run glci agent stop, then glci agent start\n"
	t.Run("another protocol", func(t *testing.T) {
		t.Parallel()

		dir := fakeSocket(t, otherProtocol())
		for _, command := range []string{"status", "start"} {
			wantRun(t, "ADR-0478 D9", atAgent(t, dir, "agent", command), 3, "", protocol)
		}
	})
	t.Run("silent", func(t *testing.T) {
		t.Parallel()

		dir := fakeSocket(t, nil)
		for _, command := range []string{"status", "stop"} {
			wantRun(t, "ADR-0478 D11", atAgent(t, dir, "agent", command), 3, "", "glci: cannot use the glci agent: it did not answer\n")
		}
	})
}

func TestAgentCommandsRunInsideTheirRowOfSpec46(t *testing.T) {
	t.Parallel()

	rows := specCheckGroups(t)
	groups, ok := rows["agent"]
	if !ok {
		t.Fatal("no row of the matrix of SPEC §4.6 names agent")
	}
	if len(groups) != 0 {
		t.Errorf("the row of agent runs the groups %v, want none", groups)
	}

	running := startAgent(t).dir
	stopped := startAgent(t).dir
	idle := agentDir(t)
	runs := map[string][]struct {
		dir  string
		args []string
		code int
	}{
		"agent start":  {{running, nil, 0}, {idle, []string{"--ttl", "zzz"}, 3}},
		"agent status": {{running, nil, 0}, {idle, nil, 3}},
		"agent stop":   {{stopped, nil, 0}, {idle, []string{"--profile", "zzz"}, 3}},
	}
	walked := 0
	for _, spec := range cli.Commands() {
		if !spec.Implemented || !agentCommandNamed(spec.Name) {
			continue
		}
		walked++
		var seen []int
		for _, run := range runs[spec.Name] {
			got := atAgent(t, run.dir, append(strings.Fields(spec.Name), run.args...)...)
			if got.code != run.code {
				t.Errorf("%s %v: code %d, want %d (stderr %q)", spec.Name, run.args, got.code, run.code, got.stderr)
			}
			seen = append(seen, got.code)
		}
		slices.Sort(seen)
		if diff := cmp.Diff(spec.Codes, seen); diff != "" {
			t.Errorf("%s: codes of the row against the codes reached (-row +got):\n%s", spec.Name, diff)
		}
	}
	if walked != len(runs) {
		t.Fatalf("walked %d agent commands, the fixtures name %d", walked, len(runs))
	}
}

// scriptedTerminal gives its replies once; a prompt past them fails the test
type scriptedTerminal struct {
	t       *testing.T
	mu      sync.Mutex
	replies []string
	prompts []string
}

func (*scriptedTerminal) IsTerminal() bool { return true }

func (s *scriptedTerminal) ReadPassword(prompt string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.prompts = append(s.prompts, prompt)
	if len(s.replies) == 0 {
		return nil, fmt.Errorf("zzz: prompted past the script: %q", prompt)
	}
	reply := s.replies[0]
	s.replies = s.replies[1:]

	return []byte(reply), nil
}

func (s *scriptedTerminal) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.prompts)
}

type agentProject struct {
	t       *testing.T
	dir     string
	server  *gitlabAPI
	ctx     context.Context
	term    *scriptedTerminal
	outputs strings.Builder
}

const includedManual = "zzz_included:\n  stage: build\n  script: [echo zzz]\n  when: manual\n"

// A private include whose token is in the store: lint prompts for nothing, so only the agent can give it the token
func newAgentProject(t *testing.T, agentAt string, replies ...string) *agentProject {
	t.Helper()
	skipWithoutGit(t)

	api := serveGitLabAPI(t, http.StatusOK, includedManual)
	dir := secretsScratch(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":    projectInclude + manualConfig,
		".glci/config.yml":  "gitlab:\n  url: " + api.URL + "\n  token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
		".glci/local.yml":   allowLoopback,
		".glci/secrets.enc": string(checkStoreBytes(t, 1, map[string]string{"ZZZ_TOKEN": projectToken})),
		"value.txt":         "zzz-value",
	})
	gitInit(t, dir)
	gitRun(t, dir, "add", "--", ".gitlab-ci.yml")

	term := &scriptedTerminal{t: t, replies: replies}
	ctx := cli.WithTerminal(context.Background(), term)
	if agentAt != "" {
		ctx = cli.WithAgentDir(ctx, agentAt)
	}

	return &agentProject{t: t, dir: dir, server: api, ctx: ctx, term: term}
}

func (p *agentProject) run(command string, extra ...string) cliRun {
	p.t.Helper()

	profile := []string{"--source", "push", "--ref", "main", "--skip-checks", egressUnrelatedFailures}
	var args []string
	switch command {
	case "check", "run":
		args = append([]string{command, "-C", p.dir}, profile...)
	case "lint":
		args = []string{"lint", "-C", p.dir}
	case "set":
		args = []string{"secrets", "set", "ZZZ_OTHER", "--from-file", filepath.Join(p.dir, "value.txt"), "-C", p.dir}
	default:
		args = []string{"secrets", command, "-C", p.dir}
	}
	stream := filepath.Join(testfs.TempDir(p.t), "s.json")
	if command == "check" || command == "run" || command == "lint" {
		args = append(args, "--json", stream, "--refresh-includes")
	}
	got := runWith(p.ctx, p.t, append(args, extra...))
	data, _ := os.ReadFile(stream)
	p.outputs.WriteString(got.stdout + got.stderr + string(data))

	return got
}

func (p *agentProject) tokenRequests() int {
	n := 0
	for _, h := range p.server.hits("/api/v4/") {
		if h.Token == projectToken {
			n++
		}
	}

	return n
}

func keyInAgent(t *testing.T, agentAt, root string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, ".glci", "secrets.enc"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := secrets.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	key, err := app.AgentAt(agentAt).Key(context.Background(), f.KeyID(fsguard.RealRoot(root)))
	if err != nil {
		t.Fatal(err)
	}
	if key != nil && !f.Fits(key) {
		t.Fatalf("the agent holds a key that does not fit the file")
	}

	return key
}

func (p *agentProject) noLeak(keys [][]byte, passwords ...string) {
	p.t.Helper()

	all := p.outputs.String()
	if !strings.Contains(all, "sec.store") {
		p.t.Fatal("the collected output holds no sec.store, so the search below proves nothing")
	}
	forms := passwords
	for _, key := range keys {
		if len(key) != 32 {
			p.t.Fatalf("key of %d bytes, so the search proves nothing", len(key))
		}
		escaped, err := json.Marshal(string(key))
		if err != nil {
			p.t.Fatal(err)
		}
		forms = append(forms, string(key), hex.EncodeToString(key), base64.StdEncoding.EncodeToString(key),
			base64.RawURLEncoding.EncodeToString(key), fmt.Sprint(any(key)), strings.Trim(string(escaped), `"`))
	}
	for _, form := range forms {
		if strings.Contains(all, form) {
			p.t.Errorf("why: SPEC §24.8, no key and no password in any output\nfound %q", form)
		}
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestOnePasswordServesTheCommandsOfADay(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")
	const second = "zzz-second-master"

	orders := map[string][]string{
		"check first": {"check", "run", "set", "rotate", "lint", "check"},
		"run first":   {"run", "check", "lint", "rotate", "set", "run"},
	}
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			f := startAgent(t)
			p := newAgentProject(t, f.dir, checkStoreMaster)
			for i, command := range order {
				before := p.tokenRequests()
				got := p.run(command)
				if got.code != 0 {
					t.Fatalf("%d %s: code %d\nstdout: %s\nstderr: %s", i, command, got.code, got.stdout, got.stderr)
				}
				if (command == "lint" || command == "check" || command == "run") && p.tokenRequests() == before {
					t.Errorf("why: SPEC §6.7\n%s did not fetch the private include with the token of the store", command)
				}
				if n := len(p.term.asked()); n != 1 {
					t.Fatalf("why: SPEC §6.7, the password is typed once\nafter %s: prompts %q", command, p.term.asked())
				}
			}
			if st := agentState(t, f.dir); st.Keys != 1 {
				t.Errorf("keys = %d, want 1: rotate keeps the key", st.Keys)
			}
			key := keyInAgent(t, f.dir, p.dir)

			p.term.replies = []string{second, second}
			if got := p.run("passwd"); got.code != 0 {
				t.Fatalf("passwd: code %d, stderr %s", got.code, got.stderr)
			}
			if got := p.run("check"); got.code != 0 {
				t.Errorf("check after passwd: code %d, stderr %s", got.code, got.stderr)
			}
			if n := len(p.term.asked()); n != 3 {
				t.Errorf("why: SPEC §6.7, the new key is kept after passwd\nprompts = %q", p.term.asked())
			}
			p.noLeak([][]byte{key, keyInAgent(t, f.dir, p.dir)}, checkStoreMaster, second, projectToken)
		})
	}

	t.Run("control without an agent", func(t *testing.T) {
		p := newAgentProject(t, "", checkStoreMaster, checkStoreMaster, checkStoreMaster, checkStoreMaster)
		for i, command := range []string{"check", "run", "set", "rotate"} {
			if got := p.run(command); got.code != 0 {
				t.Fatalf("%s: code %d\nstderr: %s", command, got.code, got.stderr)
			}
			if n := len(p.term.asked()); n != i+1 {
				t.Fatalf("control: after %s prompts %q, want %d: without it the single prompt above proves nothing", command, p.term.asked(), i+1)
			}
		}
		before := p.tokenRequests()
		p.run("lint")
		if p.tokenRequests() != before || len(p.term.asked()) != 4 {
			t.Errorf("control: lint without an agent got the token, so lint with one proves nothing")
		}
	})
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestOnlyATypedPasswordReachesTheAgent(t *testing.T) {
	tests := []struct {
		name    string
		why     string
		env     string
		command bool
		typed   []string
		code    int
		keys    int
	}{
		{name: "typed", why: "control: ADR-0478 D3", typed: []string{checkStoreMaster}, keys: 1},
		{name: "environment", why: "SPEC §6.7", env: checkStoreMaster},
		{name: "--password-command", why: "SPEC §6.7", command: true},
		{name: "a wrong password", why: "never a wrong one", typed: []string{"zzz-wrong"}, code: 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", tc.env)
			f := startAgent(t)
			p := newAgentProject(t, f.dir, tc.typed...)
			var extra []string
			if tc.command {
				extra = []string{"--password-command", "echo " + checkStoreMaster}
			}
			got := p.run("run", extra...)
			if got.code != tc.code {
				t.Fatalf("why: %s\ncode %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if st := agentState(t, f.dir); st.Keys != tc.keys {
				t.Errorf("why: %s\nthe agent holds %d keys, want %d", tc.why, st.Keys, tc.keys)
			}
			var keys [][]byte
			if tc.keys > 0 {
				keys = append(keys, keyInAgent(t, f.dir, p.dir))
			}
			p.noLeak(keys, checkStoreMaster, "zzz-wrong", projectToken)
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestRotateUnderAWrongPasswordChangesNothing(t *testing.T) {
	for _, source := range []string{"typed", "environment"} {
		t.Run(source, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", "")
			var typed []string
			if source == "typed" {
				typed = []string{"zzz-wrong"}
			} else {
				t.Setenv("GLCI_MASTER_PASSWORD", "zzz-wrong")
			}
			f := startAgent(t)
			p := newAgentProject(t, f.dir, typed...)
			path := filepath.Join(p.dir, ".glci", "secrets.enc")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got := p.run("rotate")
			if got.code != 5 || !strings.Contains(got.stderr, "wrong master password") {
				t.Errorf("why: SPEC §4.3\ncode %d, stderr %q", got.code, got.stderr)
			}
			if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
				t.Errorf("secrets.enc changed under a wrong password: %v", err)
			}
			if st := agentState(t, f.dir); st.Keys != 0 {
				t.Errorf("the agent holds %d keys", st.Keys)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestAnAgentThatCannotBeUsedWarnsAndKeepsTheExitCode(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")
	const notice = "the glci agent is not used: it speaks another protocol: run glci agent stop, then glci agent start"

	tests := []struct {
		name     string
		command  string
		extra    []string
		warnings int
	}{
		{name: "check", command: "check", warnings: 1},
		{name: "check --fail-on warn", command: "check", extra: []string{"--fail-on", "warn", "--skip-checks", "sec.perms,sec.weak,job.manual"}, warnings: 1},
		{name: "run", command: "run", warnings: 1},
		{name: "secrets rotate", command: "rotate", warnings: 1},
		{name: "secrets set", command: "set", warnings: 1},
		{name: "lint", command: "lint"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			control := newAgentProject(t, "", checkStoreMaster)
			want := control.run(tc.command, tc.extra...)
			if strings.Contains(control.outputs.String(), "agent") && strings.Contains(control.outputs.String(), "is not used") {
				t.Fatalf("control without an agent warns:\n%s", control.outputs.String())
			}

			p := newAgentProject(t, fakeSocket(t, otherProtocol()), checkStoreMaster)
			got := p.run(tc.command, tc.extra...)
			if got.code != want.code {
				t.Errorf("why: SPEC §6.7, the exit code does not change\ncode %d, without an agent %d\nstderr: %s", got.code, want.code, got.stderr)
			}
			if len(tc.extra) > 0 && want.code != 0 {
				t.Fatalf("control: code %d, want 0: a warning could not change a code that is already 4\nstdout: %s\nstderr: %s", want.code, want.stdout, want.stderr)
			}
			if n := strings.Count(got.stdout+got.stderr, notice); n != tc.warnings {
				t.Errorf("why: SPEC §6.7, one warning per command\nthe terminal shows it %d times, want %d\nstdout: %s\nstderr: %s", n, tc.warnings, got.stdout, got.stderr)
			}
			if stream := strings.TrimPrefix(p.outputs.String(), got.stdout+got.stderr); tc.command == "check" || tc.command == "run" || tc.command == "lint" {
				if n := strings.Count(stream, notice); n != tc.warnings {
					t.Errorf("why: SPEC §6.7\nthe --json file holds the warning %d times, want %d\n%s", n, tc.warnings, stream)
				}
				if tc.warnings == 1 && !strings.Contains(stream, `"sec.store"`) {
					t.Errorf("the --json file names no sec.store:\n%s", stream)
				}
			}
			if strings.Contains(p.outputs.String(), checkStoreMaster) {
				t.Errorf("the output holds the password")
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCommandsWithoutAnAgentLeaveNoDirectory(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	for _, command := range []string{"check", "run", "lint", "set", "rotate"} {
		t.Run(command, func(t *testing.T) {
			dir := agentDir(t)
			p := newAgentProject(t, dir, checkStoreMaster)
			if got := p.run(command); got.code != 0 {
				t.Fatalf("code %d\nstderr: %s", got.code, got.stderr)
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Errorf("why: SPEC §24.2, only glci agent start starts the agent\n%s made the directory: %v", command, err)
			}
			if strings.Contains(p.outputs.String(), "agent") && strings.Contains(p.outputs.String(), "is not used") {
				t.Errorf("why: SPEC §6.7, no agent is no message\n%s", p.outputs.String())
			}
		})
	}
}
