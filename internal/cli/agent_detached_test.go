package cli_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type child struct {
	t       *testing.T
	self    string
	environ []string
	cwd     string
}

func newChild(t *testing.T) *child {
	t.Helper()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp("", "cd")
	if err != nil {
		t.Fatal(err)
	}
	// The variables of AgentDir on the three systems: none may lead to the agent of the developer
	environ := append(os.Environ(), childEnv+"=1", "XDG_RUNTIME_DIR="+base, "XDG_CACHE_HOME="+base, "HOME="+base, "LocalAppData="+base)
	c := &child{t: t, self: self, environ: environ, cwd: filepath.Join(base, "project")}
	if err := os.Mkdir(c.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		stop := exec.CommandContext(ctx, self, "agent", "stop")
		stop.Env = environ
		if out, err := stop.CombinedOutput(); err != nil {
			t.Errorf("glci agent stop: %v\n%s", err, out)
		}
		for deadline := time.Now().Add(5 * time.Second); os.RemoveAll(base) != nil && time.Now().Before(deadline); {
			time.Sleep(50 * time.Millisecond)
		}
	})

	return c
}

func (c *child) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.self, args...)
	cmd.Env, cmd.Dir = c.environ, c.cwd
	// Output returns only when every holder of the pipes is gone: an agent that keeps one ends in ErrWaitDelay
	cmd.WaitDelay = 3 * time.Second

	return cmd
}

func (c *child) run(args ...string) (code int, stdout, stderr string) {
	c.t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var out, errOut strings.Builder
	cmd := c.command(ctx, args...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if _, exited := err.(*exec.ExitError); err != nil && !exited {
		c.t.Fatalf("glci %s: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), err, out.String(), errOut.String())
	}

	return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
}

func TestAgentStartDetaches(t *testing.T) {
	t.Parallel()

	c := newChild(t)
	c.environ = append(c.environ, "GLCI_MASTER_PASSWORD=zzz-not-for-the-agent")

	code, out, errOut := c.run("agent", "start", "--ttl", "2m")
	m := regexp.MustCompile(`^glci agent started: pid (\d+), keys are kept until (\S+)\n$`).FindStringSubmatch(out)
	if code != 0 || m == nil || errOut != "" {
		t.Fatalf("agent start: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	pid, _ := strconv.Atoi(m[1])
	until, err := time.Parse(time.RFC3339, m[2])
	if err != nil {
		t.Fatal(err)
	}
	if left := time.Until(until); left < time.Minute || left > 2*time.Minute+time.Second {
		t.Errorf("why: --ttl 2m reaches the agent\n%v left", left)
	}

	code, out, errOut = c.run("agent", "status")
	want := "glci agent is running: pid " + m[1] + ", keys 0, until " + m[2] + "\n"
	if code != 0 || out != want {
		t.Errorf("agent status: code %d, stdout %q, stderr %q; want 0, %q", code, out, errOut, want)
	}
	code, out, _ = c.run("agent", "start")
	if want := "glci agent is already running: pid " + m[1] + ", keys 0, until " + m[2] + "\n"; code != 0 || out != want {
		t.Errorf("second start: code %d, stdout %q, want 0, %q", code, out, want)
	}
	if code, _, errOut := c.run("agent", "start", "--foreground"); code != 3 || errOut != "glci: glci agent is already running\n" {
		t.Errorf("why: ADR-0478 D11\n--foreground over a running agent: code %d, stderr %q", code, errOut)
	}

	if runtime.GOOS == "linux" {
		environ, err := os.ReadFile("/proc/" + m[1] + "/environ")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(environ), childEnv+"=1") {
			t.Fatalf("control: the environment of the agent does not read")
		}
		if strings.Contains(string(environ), "GLCI_MASTER_PASSWORD") {
			t.Error("why: ADR-0478 D1, the agent gets no GLCI_MASTER_PASSWORD")
		}
		stat, err := os.ReadFile("/proc/" + m[1] + "/stat")
		if err != nil {
			t.Fatal(err)
		}
		fields := strings.Fields(string(stat)[strings.LastIndexByte(string(stat), ')')+1:])
		if fields[3] != strconv.Itoa(pid) {
			t.Errorf("why: ADR-0478 D1, Setsid\nsession of the agent = %s, want %d", fields[3], pid)
		}
	}
	if err := os.RemoveAll(c.cwd); err != nil {
		t.Errorf("why: ADR-0478 D1, the agent does not hold the project directory\n%v", err)
	}
	c.cwd = filepath.Dir(c.cwd)

	if code, out, errOut := c.run("agent", "stop"); code != 0 || out != "glci agent stopped\n" {
		t.Errorf("agent stop: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, errOut := c.run("agent", "status"); code != 3 || errOut != "glci: "+agentIdle+"\n" {
		t.Errorf("status after stop: code %d, stderr %q", code, errOut)
	}
}

func TestForegroundAgentEndsOnASignalWithCodeZero(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("a child cannot be sent SIGINT or SIGTERM on Windows; the case is obligatory in the Linux job of CI")
	}
	for name, signal := range map[string]os.Signal{"interrupt": os.Interrupt, "term": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := newChild(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := c.command(ctx, "agent", "start", "--foreground")
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if _, err := out.Read(make([]byte, 64)); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Errorf("why: SPEC §6.7, the signal ends the agent with code 0\n%v", err)
			}
		})
	}
}
