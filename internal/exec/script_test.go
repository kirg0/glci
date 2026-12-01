package exec

import (
	"bytes"
	"errors"
	osexec "os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

func TestShellEscape(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
		why  string
	}{
		{"empty", "", `''`, "an empty string must stay one empty word"},
		{"literal", "abc-1.2/x_Y@,", "abc-1.2/x_Y@,", "literal characters need no quoting"},
		{"space", "a b", "$'a b'", "a quote character forces the $'' wrapper, itself kept as is"},
		{"single quote", "a'b", `$'a\'b'`, "a single quote is backslash-escaped inside $''"},
		{"backslash", `a\b`, `$'a\\b'`, "a backslash is doubled"},
		{"newline", "a\nb", `$'a\nb'`, "a newline becomes \\n"},
		{"tab and cr", "\t\r", `$'\t\r'`, "control characters with a short form use it"},
		{"escape byte", "\x1b", `$'\x1b'`, "ESC is lowercase hex"},
		{"del", "\x7f", `$'\x7f'`, "DEL is hex"},
		{"nul", "\x00", `$'\x00'`, "NUL is hex"},
		{"utf8", "é", `$'\xc3\xa9'`, "non-ASCII is escaped per byte"},
		{"dollar", "$HOME", "$'$HOME'", "a dollar sign is wrapped, not expanded"},
		{"punctuation only", "a;b", "$'a;b'", "a semicolon is a quote character"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := shellEscape(tt.in); got != tt.want {
				t.Errorf("shellEscape(%q) = %q, want %q (%s)", tt.in, got, tt.want, tt.why)
			}
		})
	}
}

const (
	scriptHead = "#!/usr/bin/env bash\n\ntrap 'exit 1' TERM\n\ncase \"$(set -o)\" in *\"pipefail\"*) set -o pipefail;; esac; set -o errexit\nset +o noclobber\n(trap 'exit 1' TERM; eval "
	scriptTail = ") < /dev/null\nexit 0\n"
)

func TestShellScript(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		phase Phase
		dir   string
		lines []string
		inner string
		why   string
	}{
		{
			name: "single command", phase: PhaseScript, dir: "/builds/proj", lines: []string{"echo hi"},
			inner: `$'cd /builds/proj\necho $\'\\x1b[32;1m$ echo hi\\x1b[0;m\'\necho hi\n'`,
			why:   "cd, colored echo, then the command",
		},
		{
			name: "after script notice", phase: PhaseAfter, dir: "/p", lines: []string{"true"},
			inner: `$'cd /p\necho $\'\\x1b[32;1mRunning after script...\\x1b[0;m\'\necho $\'\\x1b[32;1m$ true\\x1b[0;m\'\ntrue\n'`,
			why:   "the notice comes between cd and the first command",
		},
		{
			name: "script has no notice", phase: PhaseScript, dir: "/p", lines: []string{"true"},
			inner: `$'cd /p\necho $\'\\x1b[32;1m$ true\\x1b[0;m\'\ntrue\n'`,
			why:   "only the after phase prints the notice",
		},
		{
			name: "empty line", phase: PhaseScript, dir: "/p", lines: []string{""},
			inner: `$'cd /p\necho\n\n'`,
			why:   "an empty line is a bare echo and a blank line",
		},
		{
			name: "whitespace line", phase: PhaseScript, dir: "/p", lines: []string{" \t "},
			inner: `$'cd /p\necho\n\n'`,
			why:   "a whitespace-only line is empty after trimming",
		},
		{
			name: "trimmed", phase: PhaseScript, dir: "/p", lines: []string{"  echo  x \t"},
			inner: `$'cd /p\necho $\'\\x1b[32;1m$ echo  x\\x1b[0;m\'\necho  x\n'`,
			why:   "outer whitespace is cut from both the echo and the command, inner is kept",
		},
		{
			name: "multi-line", phase: PhaseScript, dir: "/p", lines: []string{"if true; then\n  echo a\nfi"},
			inner: `$'cd /p\necho $\'\\x1b[32;1m$ if true; then # collapsed multi-line command\\x1b[0;m\'\nif true; then\n  echo a\nfi\n'`,
			why:   "echo shows the first line collapsed, the command is whole",
		},
		{
			name: "two commands keep order", phase: PhaseScript, dir: "/p", lines: []string{"a", "b"},
			inner: `$'cd /p\necho $\'\\x1b[32;1m$ a\\x1b[0;m\'\na\necho $\'\\x1b[32;1m$ b\\x1b[0;m\'\nb\n'`,
			why:   "lines are emitted in input order",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			want := scriptHead + tt.inner + scriptTail
			got := ShellScript(tt.phase, tt.dir, nil, tt.lines)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("ShellScript(%s, %q, nil, %q) mismatch (-want +got) (%s):\n%s", tt.phase, tt.dir, tt.lines, tt.why, diff)
			}
			if again := ShellScript(tt.phase, tt.dir, nil, tt.lines); again != got {
				t.Errorf("ShellScript is not deterministic: %q vs %q", got, again)
			}
		})
	}
}

type shellRun struct {
	stdout string
	stderr string
	code   int
}

func runInShell(t *testing.T, sh, script string) shellRun {
	t.Helper()

	cmd := osexec.Command(sh)
	cmd.Stdin = strings.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *osexec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run sh: %v", err)
		}
		code = ee.ExitCode()
	}

	return shellRun{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

func shellDir(t *testing.T) string {
	t.Helper()

	dir := testfs.TempDir(t)
	if runtime.GOOS != "windows" {
		return dir
	}
	out, err := osexec.Command("cygpath", "-u", dir).Output()
	if err != nil {
		t.Skipf("cygpath is not available to translate %q for the shell: %v", dir, err)
	}

	return strings.TrimSpace(string(out))
}

func TestShellScriptRunsInRealShell(t *testing.T) {
	t.Parallel()

	sh, err := osexec.LookPath("bash")
	if err != nil {
		t.Skipf("bash is not in PATH: %v", err)
	}
	if out, perr := osexec.Command(sh, "-c", "echo ok").Output(); perr != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Skipf("%s does not answer like bash: %q, %v", sh, out, perr)
	}
	const (
		on  = "\x1b[32;1m"
		off = "\x1b[0;m"
	)

	t.Run("echo precedes output", func(t *testing.T) {
		t.Parallel()

		got := runInShell(t, sh, ShellScript(PhaseScript, shellDir(t), nil, []string{"echo hi"}))
		want := on + "$ echo hi" + off + "\nhi\n"
		if got.code != 0 || got.stdout != want {
			t.Errorf("exit %d stdout %q stderr %q, want exit 0 stdout %q", got.code, got.stdout, got.stderr, want)
		}
	})

	t.Run("errexit stops at the first failure", func(t *testing.T) {
		t.Parallel()

		lines := []string{"echo before", "false", "echo not-reached"}
		control := runInShell(t, sh, ShellScript(PhaseScript, shellDir(t), nil, []string{"echo before", "true", "echo not-reached"}))
		if control.code != 0 || !strings.Contains(control.stdout, "not-reached") {
			t.Fatalf("control: exit %d stdout %q, want exit 0 with the marker", control.code, control.stdout)
		}
		got := runInShell(t, sh, ShellScript(PhaseScript, shellDir(t), nil, lines))
		if got.code == 0 {
			t.Errorf("exit = 0 after a failing command, want non-zero (stderr %q)", got.stderr)
		}
		if !strings.Contains(got.stdout, "before") {
			t.Errorf("stdout %q lost the output before the failure", got.stdout)
		}
		if strings.Contains(got.stdout, "not-reached") {
			t.Errorf("stdout %q shows a command that ran after the failure", got.stdout)
		}
	})

	t.Run("exit status passes through", func(t *testing.T) {
		t.Parallel()

		got := runInShell(t, sh, ShellScript(PhaseScript, shellDir(t), nil, []string{"exit 3"}))
		if got.code != 3 {
			t.Errorf("exit = %d, want 3 (stderr %q)", got.code, got.stderr)
		}
	})

	t.Run("stdin reader does not eat the script", func(t *testing.T) {
		t.Parallel()

		script := ShellScript(PhaseScript, shellDir(t), nil, []string{"cat", "echo after-cat"})
		if !strings.Contains(script, "exit 0") {
			t.Fatal("the script tail the reader could eat is not there")
		}
		got := runInShell(t, sh, script)
		if got.code != 0 {
			t.Errorf("exit = %d, want 0 (stderr %q)", got.code, got.stderr)
		}
		if !strings.Contains(got.stdout, "after-cat\n") {
			t.Errorf("stdout %q misses the command after cat", got.stdout)
		}
		if strings.Contains(got.stdout, "exit 0") {
			t.Errorf("stdout %q shows cat read the script from stdin", got.stdout)
		}
	})

	t.Run("cd into the project dir", func(t *testing.T) {
		t.Parallel()

		dir := shellDir(t)
		got := runInShell(t, sh, ShellScript(PhaseScript, dir, nil, []string{"pwd"}))
		want := on + "$ pwd" + off + "\n" + dir + "\n"
		if got.code != 0 || got.stdout != want {
			t.Errorf("exit %d stdout %q stderr %q, want exit 0 stdout %q", got.code, got.stdout, got.stderr, want)
		}
	})

	t.Run("quotes survive", func(t *testing.T) {
		t.Parallel()

		got := runInShell(t, sh, ShellScript(PhaseScript, shellDir(t), nil, []string{`echo "a'b"`, `echo 'x"y'`, `echo '$HOME'`}))
		for _, line := range []string{
			on + `$ echo "a'b"` + off,
			"a'b",
			on + `$ echo 'x"y'` + off,
			`x"y`,
			on + `$ echo '$HOME'` + off,
			"$HOME",
		} {
			if !strings.Contains("\n"+got.stdout, "\n"+line+"\n") {
				t.Errorf("stdout %q has no line %q", got.stdout, line)
			}
		}
		if got.code != 0 {
			t.Errorf("exit = %d, want 0 (stderr %q)", got.code, got.stderr)
		}
	})

	t.Run("after phase prints the notice", func(t *testing.T) {
		t.Parallel()

		got := runInShell(t, sh, ShellScript(PhaseAfter, shellDir(t), nil, []string{"echo z"}))
		want := on + "Running after script..." + off + "\n" + on + "$ echo z" + off + "\nz\n"
		if got.code != 0 || got.stdout != want {
			t.Errorf("exit %d stdout %q stderr %q, want exit 0 stdout %q", got.code, got.stdout, got.stderr, want)
		}
	})
}

const runnerCf5c518DetectShell = "if [ -x /usr/local/bin/bash ]; then\n" +
	"\texec /usr/local/bin/bash $@\n" +
	"elif [ -x /usr/bin/bash ]; then\n" +
	"\texec /usr/bin/bash $@\n" +
	"elif [ -x /bin/bash ]; then\n" +
	"\texec /bin/bash $@\n" +
	"elif [ -x /usr/local/bin/sh ]; then\n" +
	"\texec /usr/local/bin/sh $@\n" +
	"elif [ -x /usr/bin/sh ]; then\n" +
	"\texec /usr/bin/sh $@\n" +
	"elif [ -x /bin/sh ]; then\n" +
	"\texec /bin/sh $@\n" +
	"elif [ -x /busybox/sh ]; then\n" +
	"\texec /busybox/sh $@\n" +
	"else\n" +
	"\techo shell not found\n" +
	"\texit 1\n" +
	"fi\n\n"

func TestBashDetectShellScriptMatchesRunnerCf5c518(t *testing.T) {
	t.Parallel()

	if diff := cmp.Diff(runnerCf5c518DetectShell, BashDetectShellScript); diff != "" {
		t.Errorf("BashDetectShellScript differs from gitlab-runner cf5c518b7c61 shells/bash.go (-want +got):\n%s", diff)
	}
}

func TestShellScriptStartsWithBashShebang(t *testing.T) {
	t.Parallel()

	for _, phase := range []Phase{PhaseScript, PhaseAfter} {
		got := ShellScript(phase, "/p", nil, []string{"true"})
		if !strings.HasPrefix(got, "#!/usr/bin/env bash\n\ntrap 'exit 1' TERM\n") {
			t.Errorf("ShellScript(%s) = %q, want the bash shebang, a blank line, then the trap", phase, got)
		}
	}
}

func TestDockerShellCommand(t *testing.T) {
	t.Parallel()

	got := DockerShellCommand()
	if len(got) != 3 || got[0] != "sh" || got[1] != "-c" {
		t.Fatalf("DockerShellCommand() = %q, want [sh -c <script>]", got)
	}
	script := got[2]
	if strings.Contains(script, "$@") {
		t.Errorf("script %q still has $@", script)
	}
	if want := strings.ReplaceAll(runnerCf5c518DetectShell, "$@", ""); script != want {
		t.Errorf("script mismatch (-want +got):\n%s", cmp.Diff(want, script))
	}

	wantOrder := []string{
		"exec /usr/local/bin/bash ", "exec /usr/bin/bash ", "exec /bin/bash ",
		"exec /usr/local/bin/sh ", "exec /usr/bin/sh ", "exec /bin/sh ", "exec /busybox/sh ",
	}
	prev := -1
	for _, frag := range wantOrder {
		i := strings.Index(script, frag+"\n")
		if i < 0 {
			t.Errorf("script %q has no line ending in %q plus newline", script, frag)

			continue
		}
		if i <= prev {
			t.Errorf("%q is out of order in %q", frag, script)
		}
		prev = i
	}
}

func TestDockerShellCommandReturnsFreshSlice(t *testing.T) {
	t.Parallel()

	first := DockerShellCommand()
	want := append([]string(nil), first...)
	first[0], first[1], first[2] = "x", "y", "z"
	if diff := cmp.Diff(want, DockerShellCommand()); diff != "" {
		t.Errorf("mutating a returned slice leaked into the next call (-want +got):\n%s", diff)
	}
}
