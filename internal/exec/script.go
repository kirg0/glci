package exec

import "strings"

const (
	ansiBoldGreen = "\x1b[32;1m"
	ansiReset     = "\x1b[0;m"

	shellLiteral    = ",-./0123456789@ABCDEFGHIJKLMNOPQRSTUVWXYZ_abcdefghijklmnopqrstuvwxyz"
	shellQuoted     = " !\"#$%&()*+:;<=>?[]^`{|}~"
	shellEscapeFrom = "\a\b\t\n\v\f\r'\\"
	shellEscapeTo   = "abtnvfr'\\"
	hexDigits       = "0123456789abcdef"

	dockerShell = "bash"
)

const BashDetectShellScript = `if [ -x /usr/local/bin/bash ]; then
	exec /usr/local/bin/bash $@
elif [ -x /usr/bin/bash ]; then
	exec /usr/bin/bash $@
elif [ -x /bin/bash ]; then
	exec /bin/bash $@
elif [ -x /usr/local/bin/sh ]; then
	exec /usr/local/bin/sh $@
elif [ -x /usr/bin/sh ]; then
	exec /usr/bin/sh $@
elif [ -x /bin/sh ]; then
	exec /bin/sh $@
elif [ -x /busybox/sh ]; then
	exec /busybox/sh $@
else
	echo shell not found
	exit 1
fi

`

type Shell string

const (
	ShellBash       Shell = "bash"
	ShellPowerShell Shell = "powershell"
)

func (s Shell) DockerCommand() []string {
	switch s {
	case ShellBash:
		return DockerShellCommand()
	case ShellPowerShell:
		return PowerShellDockerCommand()
	default:
		return nil
	}
}

func (s Shell) Script(phase Phase, projectDir string, files []FileVar, lines []string) string {
	switch s {
	case ShellBash:
		return ShellScript(phase, projectDir, files, lines)
	case ShellPowerShell:
		return PowerShellScript(phase, projectDir, files, lines)
	default:
		return ""
	}
}

func DockerShellCommand() []string {
	return []string{"sh", "-c", strings.ReplaceAll(BashDetectShellScript, "$@", "")}
}

func ShellScript(phase Phase, projectDir string, files []FileVar, lines []string) string {
	var inner strings.Builder
	inner.WriteString(bashFileVarLines(projectDir, files))
	if projectDir != "" {
		inner.WriteString("cd " + shellEscape(projectDir) + "\n")
	}
	if phase == PhaseAfter {
		inner.WriteString("echo " + shellEscape(ansiBoldGreen+"Running after script..."+ansiReset) + "\n")
	}
	for _, line := range lines {
		cmd := strings.TrimSpace(line)
		if cmd == "" {
			inner.WriteString("echo\n\n")
			continue
		}
		shown := cmd
		if first, _, multi := strings.Cut(cmd, "\n"); multi {
			shown = first + " # collapsed multi-line command"
		}
		inner.WriteString("echo " + shellEscape(ansiBoldGreen+"$ "+shown+ansiReset) + "\n")
		inner.WriteString(cmd + "\n")
	}

	var b strings.Builder
	b.WriteString("#!/usr/bin/env " + dockerShell + "\n\n")
	b.WriteString("trap 'exit 1' TERM\n")
	b.WriteString("\n")
	b.WriteString("case \"$(set -o)\" in *\"pipefail\"*) set -o pipefail;; esac; set -o errexit\n")
	b.WriteString("set +o noclobber\n")
	b.WriteString("(trap 'exit 1' TERM; eval " + shellEscape(inner.String()) + ") < /dev/null\n")
	b.WriteString("exit 0\n")

	return b.String()
}

func shellEscape(s string) string {
	if s == "" {
		return "''"
	}

	var body strings.Builder
	quote := false
	for i := range len(s) {
		c := s[i]
		if strings.IndexByte(shellLiteral, c) >= 0 {
			body.WriteByte(c)
			continue
		}
		quote = true
		esc := strings.IndexByte(shellEscapeFrom, c)
		switch {
		case strings.IndexByte(shellQuoted, c) >= 0:
			body.WriteByte(c)
		case esc >= 0:
			body.WriteByte('\\')
			body.WriteByte(shellEscapeTo[esc])
		default:
			body.WriteString(`\x`)
			body.WriteByte(hexDigits[c>>4])
			body.WriteByte(hexDigits[c&0x0f])
		}
	}

	if !quote {
		return body.String()
	}

	return "$'" + body.String() + "'"
}
