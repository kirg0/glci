package exec

import (
	"path"
	"strings"
)

type FileVar struct {
	Name  string
	Value string
}

func FileVarPath(shell Shell, projectDir, name string) string {
	if shell == ShellPowerShell {
		return fileVarDir(shell, projectDir) + `\` + name
	}

	return path.Join(fileVarDir(shell, projectDir), name)
}

// Slashes under PowerShell too: the runner expands a reference from TmpProjectDir, ToSlash(BuildDir)+".tmp"
func FileVarRef(projectDir, name string) string {
	return FileVarPath(ShellBash, projectDir, name)
}

func TempProjectDir(projectDir string) string {
	return fileVarDir(ShellBash, projectDir)
}

func fileVarDir(shell Shell, projectDir string) string {
	if shell == ShellPowerShell {
		return strings.TrimRight(strings.ReplaceAll(projectDir, "/", `\`), `\`) + ".tmp"
	}

	return strings.TrimRight(projectDir, "/") + ".tmp"
}

func bashFileVarLines(projectDir string, files []FileVar) string {
	var b strings.Builder
	for _, f := range files {
		file := FileVarPath(ShellBash, projectDir, f.Name)
		b.WriteString("mkdir -p " + shellEscape(fileVarDir(ShellBash, projectDir)) + "\n")
		b.WriteString("printf '%s' " + shellEscape(f.Value) + " > " + shellEscape(file) + "\n")
		b.WriteString("export " + shellEscape(f.Name) + "=" + shellEscape(file) + "\n")
	}

	return b.String()
}

func psFileVarLines(projectDir string, files []FileVar) string {
	var b strings.Builder
	for _, f := range files {
		file := psDoubleQuote(FileVarPath(ShellPowerShell, projectDir, f.Name))
		b.WriteString("New-Item -ItemType directory -Force -Path " + psDoubleQuote(fileVarDir(ShellPowerShell, projectDir)) + " | out-null" + psEOL)
		b.WriteString("[System.IO.File]::WriteAllText(" + file + ", " + psQuoteVariable(f.Value) + ")" + psEOL)
		b.WriteString("${" + f.Name + "}=" + file + psEOL)
		b.WriteString("${env:" + f.Name + "}=${" + f.Name + "}" + psEOL)
	}

	return b.String()
}
