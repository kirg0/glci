package exec

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

func TestFileVarPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		shell Shell
		dir   string
		key   string
		want  string
		why   string
	}{
		{"bash plain", ShellBash, "/builds/g/app", "KUBECONFIG", "/builds/g/app.tmp/KUBECONFIG", "the directory sits beside the project dir, ADR-0311 D1"},
		{"bash trailing slash", ShellBash, "/builds/g/app/", "K", "/builds/g/app.tmp/K", "a trailing slash is trimmed so the file stays outside the project dir"},
		{"bash key is kept", ShellBash, "/b/p", "My_Key1", "/b/p.tmp/My_Key1", "the file name is the variable name"},
		{"powershell plain", ShellPowerShell, `C:\builds\g\app`, "KUBECONFIG", `C:\builds\g\app.tmp\KUBECONFIG`, "backslash separator"},
		{"powershell forward slashes", ShellPowerShell, "C:/builds/g/app", "K", `C:\builds\g\app.tmp\K`, "forward slashes become backslashes"},
		{"powershell trailing slash", ShellPowerShell, `C:\builds\g\app\`, "K", `C:\builds\g\app.tmp\K`, "a trailing separator is trimmed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := FileVarPath(tt.shell, tt.dir, tt.key); got != tt.want {
				t.Errorf("FileVarPath(%q, %q, %q) = %q, want %q (%s)", tt.shell, tt.dir, tt.key, got, tt.want, tt.why)
			}
		})
	}
}

const (
	bashKubeInner = `mkdir -p /builds/g/app.tmp` + "\n" +
		`printf '%s' $'a: $X\nb' > /builds/g/app.tmp/KUBECONFIG` + "\n" +
		`export KUBECONFIG=/builds/g/app.tmp/KUBECONFIG` + "\n"
	psKubeBody = "New-Item -ItemType directory -Force -Path \"C:\\builds\\g\\app.tmp\" | out-null\r\n" +
		"[System.IO.File]::WriteAllText(\"C:\\builds\\g\\app.tmp\\KUBECONFIG\", \"a: `$X`nb\")\r\n" +
		"${KUBECONFIG}=\"C:\\builds\\g\\app.tmp\\KUBECONFIG\"\r\n" +
		"${env:KUBECONFIG}=${KUBECONFIG}\r\n"

	bashEchoTrue  = `echo $'\x1b[32;1m$ true\x1b[0;m'` + "\n"
	bashEchoAfter = `echo $'\x1b[32;1mRunning after script...\x1b[0;m'` + "\n"
)

func bashEvalOf(body string) string {
	r := strings.NewReplacer(`\`, `\\`, "'", `\'`, "\n", `\n`)

	return "$'" + r.Replace(body) + "'"
}

func TestShellScriptFileVars(t *testing.T) {
	t.Parallel()

	kube := []FileVar{{Name: "KUBECONFIG", Value: "a: $X\nb"}}
	tests := []struct {
		name  string
		phase Phase
		files []FileVar
		lines []string
		body  string
		why   string
	}{
		{
			name: "script phase", phase: PhaseScript, files: kube, lines: []string{"true"},
			body: bashKubeInner + "cd /builds/g/app\n" + bashEchoTrue + "true\n",
			why:  "file lines come first, before cd, the value is written by printf",
		},
		{
			name: "after phase", phase: PhaseAfter, files: kube, lines: []string{"true"},
			body: bashKubeInner + "cd /builds/g/app\n" + bashEchoAfter + bashEchoTrue + "true\n",
			why:  "in after_script the file lines still precede the notice",
		},
		{
			name: "two variables keep order", phase: PhaseScript,
			files: []FileVar{{"B_KEY", "1"}, {"A_KEY", "2"}}, lines: nil,
			body: `mkdir -p /builds/g/app.tmp` + "\n" + `printf '%s' 1 > /builds/g/app.tmp/B_KEY` + "\n" + `export B_KEY=/builds/g/app.tmp/B_KEY` + "\n" +
				`mkdir -p /builds/g/app.tmp` + "\n" + `printf '%s' 2 > /builds/g/app.tmp/A_KEY` + "\n" + `export A_KEY=/builds/g/app.tmp/A_KEY` + "\n" +
				"cd /builds/g/app\n",
			why: "variables are emitted in the order given, not sorted, each with its own mkdir",
		},
		{
			name: "empty value", phase: PhaseScript, files: []FileVar{{"E", ""}}, lines: nil,
			body: `mkdir -p /builds/g/app.tmp` + "\n" + `printf '%s' '' > /builds/g/app.tmp/E` + "\n" + `export E=/builds/g/app.tmp/E` + "\n" + "cd /builds/g/app\n",
			why:  "an empty value is one empty word, the file is still created",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			want := scriptHead + bashEvalOf(tt.body) + scriptTail
			got := ShellScript(tt.phase, "/builds/g/app", tt.files, tt.lines)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("ShellScript(%s, files %v) mismatch (-want +got) (%s):\n%s", tt.phase, tt.files, tt.why, diff)
			}
			if again := ShellScript(tt.phase, "/builds/g/app", tt.files, tt.lines); again != got {
				t.Errorf("ShellScript is not deterministic: %q vs %q", got, again)
			}
			if viaShell := ShellBash.Script(tt.phase, "/builds/g/app", tt.files, tt.lines); viaShell != got {
				t.Errorf("Shell.Script differs from ShellScript: %q vs %q", viaShell, got)
			}
		})
	}
}

func TestFileVarsEmptyListChangesNothing(t *testing.T) {
	t.Parallel()

	lines := []string{"echo a", "b"}
	for _, phase := range []Phase{PhaseScript, PhaseAfter} {
		t.Run(phase.String(), func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(ShellScript(phase, "/p", nil, lines), ShellScript(phase, "/p", []FileVar{}, lines)); diff != "" {
				t.Errorf("bash: empty list differs from nil (-nil +empty):\n%s", diff)
			}
			if diff := cmp.Diff(PowerShellScript(phase, `C:\p`, nil, lines), PowerShellScript(phase, `C:\p`, []FileVar{}, lines)); diff != "" {
				t.Errorf("powershell: empty list differs from nil (-nil +empty):\n%s", diff)
			}
			if ShellScript(phase, "/p", []FileVar{{"K", "v"}}, lines) == ShellScript(phase, "/p", nil, lines) {
				t.Errorf("control: one file variable left the bash script unchanged")
			}
			if PowerShellScript(phase, `C:\p`, []FileVar{{"K", "v"}}, lines) == PowerShellScript(phase, `C:\p`, nil, lines) {
				t.Errorf("control: one file variable left the powershell script unchanged")
			}
		})
	}
}

func TestPowerShellScriptFileVars(t *testing.T) {
	t.Parallel()

	const (
		cd    = "cd \"C:\\builds\\g\\app\"\r\n" + psChk
		echoT = "echo \"\x1b[32;1m`$ true\x1b[0;m\"\r\n" + "true\r\n" + psChk
	)
	kube := []FileVar{{Name: "KUBECONFIG", Value: "a: $X\nb"}}
	tests := []struct {
		name  string
		phase Phase
		files []FileVar
		lines []string
		body  string
		why   string
	}{
		{
			name: "script phase", phase: PhaseScript, files: kube, lines: []string{"true"},
			body: psKubeBody + cd + echoT,
			why:  "four lines per variable, first, before cd, no exit check after them",
		},
		{
			name: "after phase", phase: PhaseAfter, files: kube, lines: []string{"true"},
			body: psKubeBody + cd + "echo \"\x1b[32;1mRunning after script...\x1b[0;m\"\r\n" + echoT,
			why:  "in after_script the file lines still precede the notice",
		},
		{
			name: "two variables keep order", phase: PhaseScript,
			files: []FileVar{{"B_KEY", "1"}, {"A_KEY", "2"}},
			body: "New-Item -ItemType directory -Force -Path \"C:\\builds\\g\\app.tmp\" | out-null\r\n" +
				"[System.IO.File]::WriteAllText(\"C:\\builds\\g\\app.tmp\\B_KEY\", \"1\")\r\n" +
				"${B_KEY}=\"C:\\builds\\g\\app.tmp\\B_KEY\"\r\n" + "${env:B_KEY}=${B_KEY}\r\n" +
				"New-Item -ItemType directory -Force -Path \"C:\\builds\\g\\app.tmp\" | out-null\r\n" +
				"[System.IO.File]::WriteAllText(\"C:\\builds\\g\\app.tmp\\A_KEY\", \"2\")\r\n" +
				"${A_KEY}=\"C:\\builds\\g\\app.tmp\\A_KEY\"\r\n" + "${env:A_KEY}=${A_KEY}\r\n" + cd,
			why: "variables are emitted in the order given",
		},
		{
			name: "special characters", phase: PhaseScript,
			files: []FileVar{{"S", "it's \\ $(cmd) é \"q\" #h"}},
			body: "New-Item -ItemType directory -Force -Path \"C:\\builds\\g\\app.tmp\" | out-null\r\n" +
				"[System.IO.File]::WriteAllText(\"C:\\builds\\g\\app.tmp\\S\", \"it`'s \\ `$(cmd) é `\"q`\" `#h\")\r\n" +
				"${S}=\"C:\\builds\\g\\app.tmp\\S\"\r\n" + "${env:S}=${S}\r\n" + cd,
			why: "the value is double-quoted: quote, dollar and hash are backtick-escaped, backslash and unicode are not",
		},
		{
			name: "empty value", phase: PhaseScript, files: []FileVar{{"E", ""}},
			body: "New-Item -ItemType directory -Force -Path \"C:\\builds\\g\\app.tmp\" | out-null\r\n" +
				"[System.IO.File]::WriteAllText(\"C:\\builds\\g\\app.tmp\\E\", \"\")\r\n" +
				"${E}=\"C:\\builds\\g\\app.tmp\\E\"\r\n" + "${env:E}=${E}\r\n" + cd,
			why: "an empty value is an empty string literal",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			want := psHead + tt.body + psTail
			got := PowerShellScript(tt.phase, `C:\builds\g\app`, tt.files, tt.lines)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("PowerShellScript(%s, files %v) mismatch (-want +got) (%s):\n%s", tt.phase, tt.files, tt.why, diff)
			}
			if again := PowerShellScript(tt.phase, `C:\builds\g\app`, tt.files, tt.lines); again != got {
				t.Errorf("PowerShellScript is not deterministic: %q vs %q", got, again)
			}
			if viaShell := ShellPowerShell.Script(tt.phase, `C:\builds\g\app`, tt.files, tt.lines); viaShell != got {
				t.Errorf("Shell.Script differs from PowerShellScript: %q vs %q", viaShell, got)
			}
		})
	}
}

func TestFileVarValueIsNeverEchoed(t *testing.T) {
	t.Parallel()

	const marker = "zzz-secret-marker-7c1"
	files := []FileVar{{"K1", marker + "-one"}, {"K2", marker + "-two"}}
	lines := []string{"true"}

	for _, phase := range []Phase{PhaseScript, PhaseAfter} {
		t.Run("bash "+phase.String(), func(t *testing.T) {
			t.Parallel()

			got := ShellScript(phase, "/builds/g/app", files, lines)
			if n := strings.Count(got, marker); n != 2 {
				t.Fatalf("marker occurs %d times in %q, want 2 (once per printf)", n, got)
			}
			first := strings.Index(got, "echo")
			if first < 0 {
				t.Fatalf("no echo in %q", got)
			}
			if strings.Contains(got[first:], marker) {
				t.Errorf("marker follows the first echo in %q", got)
			}
			if strings.LastIndex(got, marker) > strings.Index(got, "cd /builds/g/app") {
				t.Errorf("a file value comes after cd in %q", got)
			}
		})
		t.Run("powershell "+phase.String(), func(t *testing.T) {
			t.Parallel()

			got := PowerShellScript(phase, `C:\builds\g\app`, files, lines)
			if n := strings.Count(got, marker); n != 2 {
				t.Fatalf("marker occurs %d times in %q, want 2", n, got)
			}
			for _, l := range strings.Split(got, "\r\n") {
				if strings.Contains(l, marker) && !strings.HasPrefix(l, "[System.IO.File]::WriteAllText(") {
					t.Errorf("value appears outside WriteAllText: %q", l)
				}
			}
		})
	}
}

func hostPath(t *testing.T, p string) string {
	t.Helper()

	if runtime.GOOS != "windows" {
		return p
	}
	out, err := osexec.Command("cygpath", "-u", p).Output()
	if err != nil {
		t.Skipf("cygpath is not available to translate %q for the shell: %v", p, err)
	}

	return strings.TrimSpace(string(out))
}

func TestShellScriptFileVarsRunInRealShell(t *testing.T) {
	t.Parallel()

	sh, err := osexec.LookPath("bash")
	if err != nil {
		t.Skipf("bash is not in PATH: %v", err)
	}
	if out, perr := osexec.Command(sh, "-c", "echo ok").Output(); perr != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Skipf("%s does not answer like bash: %q, %v", sh, out, perr)
	}

	values := []struct {
		name  string
		value string
	}{
		{"dollar", "a: $X\nb"},
		{"single quote", "it's"},
		{"backslash", `a\b\n\x41`},
		{"command substitution", "$(echo pwned)`echo pwned`"},
		{"newline inside", "a\nb"},
		{"trailing newline", "x\n"},
		{"no trailing newline", "zzz-x"},
		{"only newlines", "\n\n"},
		{"unicode", "é日本\U0001f600"},
		{"empty", ""},
		{"double quote and glob", `"*" ?`},
	}
	for _, tt := range values {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			host := testfs.TempDir(t)
			proj := hostPath(t, host)
			files := []FileVar{{Name: "KUBECONFIG", Value: tt.value}}
			lines := []string{`printf '%s' "$KUBECONFIG" > "` + proj + `/path.txt"`}
			got := runInShell(t, sh, ShellScript(PhaseScript, proj, files, lines))
			if got.code != 0 {
				t.Fatalf("exit %d stdout %q stderr %q", got.code, got.stdout, got.stderr)
			}
			if tt.value != "" && strings.Contains(got.stdout, tt.value) {
				t.Errorf("stdout %q contains the value", got.stdout)
			}
			b, err := os.ReadFile(host + ".tmp/KUBECONFIG")
			if err != nil {
				t.Fatalf("read the file variable: %v", err)
			}
			if diff := cmp.Diff([]byte(tt.value), b); diff != "" {
				t.Errorf("file content mismatch (-want +got):\n%s", diff)
			}
			p, err := os.ReadFile(filepath.Join(host, "path.txt"))
			if err != nil {
				t.Fatalf("read path.txt: %v", err)
			}
			if want := proj + ".tmp/KUBECONFIG"; string(p) != want {
				t.Errorf("$KUBECONFIG = %q, want %q", p, want)
			}
			if _, err := os.Stat(filepath.Join(host, "KUBECONFIG")); err == nil {
				t.Errorf("the file variable leaked into the project dir")
			}
		})
	}

	t.Run("each phase rewrites the file", func(t *testing.T) {
		t.Parallel()

		host := testfs.TempDir(t)
		proj := hostPath(t, host)
		files := []FileVar{{Name: "K", Value: "original\n"}}
		spoil := runInShell(t, sh, ShellScript(PhaseScript, proj, files, []string{`echo spoiled > "$K"`}))
		if spoil.code != 0 {
			t.Fatalf("script phase: exit %d stderr %q", spoil.code, spoil.stderr)
		}
		spoiled, err := os.ReadFile(host + ".tmp/K")
		if err != nil || string(spoiled) != "spoiled\n" {
			t.Fatalf("control: file = %q, %v, want the spoiled content", spoiled, err)
		}
		after := runInShell(t, sh, ShellScript(PhaseAfter, proj, files, []string{`cp "$K" "` + proj + `/seen.txt"`}))
		if after.code != 0 {
			t.Fatalf("after phase: exit %d stderr %q", after.code, after.stderr)
		}
		seen, err := os.ReadFile(filepath.Join(host, "seen.txt"))
		if err != nil {
			t.Fatalf("read seen.txt: %v", err)
		}
		if string(seen) != "original\n" {
			t.Errorf("after_script saw %q, want the rewritten %q", seen, "original\n")
		}
	})
}

func TestPowerShellScriptFileVarsRunInRealPowerShell(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("real powershell run needs a Windows host")
	}
	ps, err := osexec.LookPath("powershell.exe")
	if err != nil {
		t.Skipf("powershell.exe is not in PATH: %v", err)
	}

	values := []struct {
		name  string
		value string
	}{
		{"dollar", "a: $X"},
		{"single quote", "it's"},
		{"backslash", `a\b`},
		{"subexpression", "$(Write-Output pwned)"},
		{"newline", "a\nb"},
		{"empty", ""},
		{"double quote", `"q" #h`},
	}
	for _, tt := range values {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			proj := testfs.TempDir(t)
			files := []FileVar{{Name: "KUBECONFIG", Value: tt.value}}
			got := runPowerShell(t, ps, PowerShellScript(PhaseScript, proj, files, []string{"Write-Output $env:KUBECONFIG"}))
			if got.code != 0 {
				t.Fatalf("exit %d stdout %q stderr %q", got.code, got.stdout, got.stderr)
			}
			wantPath := proj + ".tmp" + `\KUBECONFIG`
			out := strings.ReplaceAll(ansiRe.ReplaceAllString(got.stdout, ""), "\r\n", "\n")
			if !strings.Contains(out, "\n"+wantPath+"\n") {
				t.Errorf("stdout %q lacks the path %q", got.stdout, wantPath)
			}
			if tt.value != "" && strings.Contains(out, tt.value) {
				t.Errorf("stdout %q contains the value", got.stdout)
			}
			b, err := os.ReadFile(wantPath)
			if err != nil {
				t.Fatalf("read the file variable: %v", err)
			}
			if diff := cmp.Diff([]byte(tt.value), b); diff != "" {
				t.Errorf("file content mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
