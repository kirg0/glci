package exec

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const (
	psHead = "& {\r\n\r\n"
	psTail = "\r\n}\r\n\r\n"
	psChk  = "if(!$?) { Exit &{if($LASTEXITCODE) {$LASTEXITCODE} else {1}} }\r\n\r\n"
)

func TestPowerShellScript(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		phase Phase
		dir   string
		lines []string
		body  string
		why   string
	}{
		{
			name: "single command", phase: PhaseScript, dir: `C:\builds\proj`, lines: []string{"echo hi"},
			body: "cd \"C:\\builds\\proj\"\r\n" + psChk +
				"echo \"\x1b[32;1m`$ echo hi\x1b[0;m\"\r\n" + "echo hi\r\n" + psChk,
			why: "cd, colored echo, the command, each followed by the exit check",
		},
		{
			name: "after script notice", phase: PhaseAfter, dir: `C:\p`, lines: []string{"hostname"},
			body: "cd \"C:\\p\"\r\n" + psChk +
				"echo \"\x1b[32;1mRunning after script...\x1b[0;m\"\r\n" +
				"echo \"\x1b[32;1m`$ hostname\x1b[0;m\"\r\n" + "hostname\r\n" + psChk,
			why: "the notice comes between cd and the first command and has no check",
		},
		{
			name: "script has no notice", phase: PhaseScript, dir: `C:\p`, lines: []string{"hostname"},
			body: "cd \"C:\\p\"\r\n" + psChk +
				"echo \"\x1b[32;1m`$ hostname\x1b[0;m\"\r\n" + "hostname\r\n" + psChk,
			why: "only the after phase prints the notice",
		},
		{
			name: "empty line", phase: PhaseScript, dir: `C:\p`, lines: []string{""},
			body: "cd \"C:\\p\"\r\n" + psChk + "echo \"\"\r\n" + "\r\n" + psChk,
			why:  "an empty line is an empty echo followed by an empty command and a check",
		},
		{
			name: "whitespace line", phase: PhaseScript, dir: `C:\p`, lines: []string{" \t "},
			body: "cd \"C:\\p\"\r\n" + psChk + "echo \"\"\r\n" + "\r\n" + psChk,
			why:  "a whitespace-only line is empty after trimming",
		},
		{
			name: "trimmed", phase: PhaseScript, dir: `C:\p`, lines: []string{"  echo  x \t"},
			body: "cd \"C:\\p\"\r\n" + psChk +
				"echo \"\x1b[32;1m`$ echo  x\x1b[0;m\"\r\n" + "echo  x\r\n" + psChk,
			why: "outer whitespace is cut from both the echo and the command, inner is kept",
		},
		{
			name: "multi-line", phase: PhaseScript, dir: `C:\p`, lines: []string{"if ($true) {\n  echo a\n}"},
			body: "cd \"C:\\p\"\r\n" + psChk +
				"echo \"\x1b[32;1m`$ if (`$true) { `# collapsed multi-line command\x1b[0;m\"\r\n" +
				"if ($true) {\n  echo a\n}\r\n" + psChk,
			why: "echo shows the first line collapsed, the command keeps its inner newlines",
		},
		{
			name: "two commands keep order", phase: PhaseScript, dir: `C:\p`, lines: []string{"a", "b"},
			body: "cd \"C:\\p\"\r\n" + psChk +
				"echo \"\x1b[32;1m`$ a\x1b[0;m\"\r\n" + "a\r\n" + psChk +
				"echo \"\x1b[32;1m`$ b\x1b[0;m\"\r\n" + "b\r\n" + psChk,
			why: "lines are emitted in input order",
		},
		{
			name: "slashes in dir", phase: PhaseScript, dir: "C:/builds/proj", lines: nil,
			body: "cd \"C:\\builds\\proj\"\r\n" + psChk,
			why:  "forward slashes become backslashes and an empty list gives only the cd",
		},
		{
			name: "empty dir", phase: PhaseScript, dir: "", lines: []string{"a"},
			body: "echo \"\x1b[32;1m`$ a\x1b[0;m\"\r\n" + "a\r\n" + psChk,
			why:  "an empty project dir emits no cd, like the bash script",
		},
		{
			name: "space in dir", phase: PhaseScript, dir: `C:\my builds\p`, lines: nil,
			body: "cd \"C:\\my builds\\p\"\r\n" + psChk,
			why:  "a space needs no escaping inside the double quotes",
		},
		{
			name: "dir with specials", phase: PhaseScript, dir: "C:\\a'b#c\"d$e", lines: nil,
			body: "cd \"C:\\a`'b`#c`\"d$e\"\r\n" + psChk,
			why:  "the path is double-quoted: quote and hash are escaped, a dollar sign is not",
		},
		{
			name: "echo specials", phase: PhaseScript, dir: `C:\p`, lines: []string{"x `$#'\"“\t`e"},
			body: "cd \"C:\\p\"\r\n" + psChk +
				"echo \"\x1b[32;1m`$ x ```$`#`'`\"`“`t`e\x1b[0;m\"\r\n" +
				"x `$#'\"“\t`e\r\n" + psChk,
			why: "backtick doubles, dollar, hash, quotes, curly quote and tab are escaped in the echo; a user backtick-e stays backtick-e; the command is untouched",
		},
		{
			name: "echo control characters", phase: PhaseScript, dir: `C:\p`, lines: []string{"x\a\b\f\v\r\ny"},
			body: "cd \"C:\\p\"\r\n" + psChk +
				"echo \"\x1b[32;1m`$ x`a`b`f`v`r `# collapsed multi-line command\x1b[0;m\"\r\n" +
				"x\a\b\f\v\r\ny\r\n" + psChk,
			why: "control characters are escaped by letter; the first line ends before the newline",
		},
		{
			name: "all curly quotes", phase: PhaseScript, dir: `C:\p`, lines: []string{"“”„"},
			body: "cd \"C:\\p\"\r\n" + psChk +
				"echo \"\x1b[32;1m`$ `“`”`„\x1b[0;m\"\r\n" + "“”„\r\n" + psChk,
			why: "all three curly double quotes get a backtick",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			want := psHead + tt.body + psTail
			got := PowerShellScript(tt.phase, tt.dir, nil, tt.lines)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("PowerShellScript(%s, %q, nil, %q) mismatch (-want +got) (%s):\n%s", tt.phase, tt.dir, tt.lines, tt.why, diff)
			}
			if again := PowerShellScript(tt.phase, tt.dir, nil, tt.lines); again != got {
				t.Errorf("PowerShellScript is not deterministic: %q vs %q", got, again)
			}
		})
	}
}

func TestPowerShellDockerCommand(t *testing.T) {
	t.Parallel()

	want := []string{
		"powershell", "-NoProfile", "-NoLogo", "-InputFormat", "text", "-OutputFormat", "text",
		"-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", "-",
	}
	if diff := cmp.Diff(want, PowerShellDockerCommand()); diff != "" {
		t.Errorf("PowerShellDockerCommand() mismatch (-want +got):\n%s", diff)
	}
}

func TestPowerShellDockerCommandReturnsFreshSlice(t *testing.T) {
	t.Parallel()

	first := PowerShellDockerCommand()
	want := append([]string(nil), first...)
	for i := range first {
		first[i] = "x"
	}
	if diff := cmp.Diff(want, PowerShellDockerCommand()); diff != "" {
		t.Errorf("mutating a returned slice leaked into the next call (-want +got):\n%s", diff)
	}
}

func TestShellDispatch(t *testing.T) {
	t.Parallel()

	lines := []string{"echo a", "b"}
	tests := []struct {
		name        string
		shell       Shell
		wantCommand []string
		wantScript  string
		why         string
	}{
		{
			name: "bash", shell: ShellBash,
			wantCommand: DockerShellCommand(), wantScript: ShellScript(PhaseAfter, "/p", nil, lines),
			why: "bash dispatches to the sh -c detect script and ShellScript",
		},
		{
			name: "powershell", shell: ShellPowerShell,
			wantCommand: PowerShellDockerCommand(), wantScript: PowerShellScript(PhaseAfter, "/p", nil, lines),
			why: "powershell dispatches to the powershell command and PowerShellScript",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tt.wantCommand, tt.shell.DockerCommand()); diff != "" {
				t.Errorf("%q.DockerCommand() mismatch (-want +got) (%s):\n%s", tt.shell, tt.why, diff)
			}
			if diff := cmp.Diff(tt.wantScript, tt.shell.Script(PhaseAfter, "/p", nil, lines)); diff != "" {
				t.Errorf("%q.Script() mismatch (-want +got) (%s):\n%s", tt.shell, tt.why, diff)
			}
		})
	}
	if got := ShellBash; got != "bash" {
		t.Errorf("ShellBash = %q, want \"bash\"", got)
	}
	if got := ShellPowerShell; got != "powershell" {
		t.Errorf("ShellPowerShell = %q, want \"powershell\"", got)
	}
	if DockerShellCommand()[0] != "sh" || PowerShellDockerCommand()[0] != "powershell" {
		t.Errorf("dispatch fixtures are not distinct: %q vs %q", DockerShellCommand(), PowerShellDockerCommand())
	}
}

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

type psRun struct {
	stdout string
	stderr string
	code   int
}

func runPowerShell(t *testing.T, ps, script string) psRun {
	t.Helper()

	cmd := osexec.Command(ps, PowerShellDockerCommand()[1:]...)
	cmd.Stdin = strings.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start powershell: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("powershell did not finish in 60s")
	}
	code := 0
	if err != nil {
		var ee *osexec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run powershell: %v", err)
		}
		code = ee.ExitCode()
	}

	return psRun{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

func TestPowerShellScriptRunsInRealPowerShell(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("real powershell run needs a Windows host")
	}
	ps, err := osexec.LookPath("powershell.exe")
	if err != nil {
		t.Skipf("powershell.exe is not in PATH: %v", err)
	}

	spaced := filepath.Join(testfs.TempDir(t), "a b")
	if err := os.Mkdir(spaced, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Get-Location prints the long form of a TEMP given with 8.3 names (C:\Users\RUNNER~1).
	spaced, err = filepath.EvalSymlinks(spaced)
	if err != nil {
		t.Fatalf("resolving %s: %v", spaced, err)
	}
	missing := fmt.Sprintf(`C:\nope-%d`, time.Now().UnixNano())

	tests := []struct {
		name       string
		dir        string
		lines      []string
		wantCode   int
		wantOut    []string
		wantNotOut []string
		why        string
	}{
		{
			name: "success", dir: testfs.TempDir(t),
			lines:    []string{"Write-Output 'marker-one'", "cmd /c echo marker-two"},
			wantCode: 0,
			wantOut:  []string{"$ Write-Output 'marker-one'\n", "marker-one\n", "$ cmd /c echo marker-two\n", "marker-two\n"},
			why:      "echo of each command precedes its output and the process exits 0",
		},
		{
			name: "native non-zero exit", dir: testfs.TempDir(t),
			lines:      []string{"Write-Output 'before-marker'", "cmd /c exit 3", "Write-Output 'after-marker'"},
			wantCode:   3,
			wantOut:    []string{"before-marker\n", "$ cmd /c exit 3\n"},
			wantNotOut: []string{"after-marker"},
			why:        "LASTEXITCODE becomes the process exit code and later commands do not run",
		},
		{
			name: "cmdlet failure", dir: testfs.TempDir(t),
			lines:      []string{"Get-Item " + missing, "Write-Output 'after-marker'"},
			wantCode:   1,
			wantNotOut: []string{"after-marker"},
			why:        "a failed cmdlet leaves no LASTEXITCODE, so the exit code is 1",
		},
		{
			name: "dir with space", dir: spaced,
			lines:    []string{"(Get-Location).Path"},
			wantCode: 0,
			wantOut:  []string{spaced + "\n"},
			why:      "cd into a directory with a space works",
		},
		{
			name: "ascii echo specials", dir: testfs.TempDir(t),
			lines:    []string{"# q 'a' \"b\" `c $d #e\tf"},
			wantCode: 0,
			wantOut:  []string{"$ # q 'a' \"b\" `c $d #e\tf\n"},
			why:      "the echo shows the command literally; the command itself is a comment",
		},
		{
			name: "curly quote echo", dir: testfs.TempDir(t),
			lines:    []string{"# x“y”z„w"},
			wantCode: 0,
			wantOut:  []string{"$ # x“y”z„w\n"},
			why:      "curly quotes survive the echo; the pipe encoding may break this",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runPowerShell(t, ps, PowerShellScript(PhaseScript, tt.dir, nil, tt.lines))
			out := strings.ReplaceAll(ansiRe.ReplaceAllString(got.stdout, ""), "\r\n", "\n")
			if got.code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (%s)\nstdout %q\nstderr %q", got.code, tt.wantCode, tt.why, got.stdout, got.stderr)
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(out, want) {
					t.Errorf("stdout lacks %q (%s)\nstdout %q\nstderr %q", want, tt.why, got.stdout, got.stderr)
				}
			}
			for _, not := range tt.wantNotOut {
				if strings.Contains(out, not) {
					t.Errorf("stdout has %q, want none (%s)\nstdout %q", not, tt.why, got.stdout)
				}
			}
		})
	}
}
