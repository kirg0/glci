package exec

import "strings"

const psEOL = "\r\n"

func PowerShellDockerCommand() []string {
	return []string{
		"powershell", "-NoProfile", "-NoLogo",
		"-InputFormat", "text", "-OutputFormat", "text",
		"-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-Command", "-",
	}
}

func PowerShellScript(phase Phase, projectDir string, files []FileVar, lines []string) string {
	var body strings.Builder
	line := func(text string) {
		body.WriteString(text + psEOL)
	}
	checkErrorLevel := func() {
		line("if(!$?) { Exit &{if($LASTEXITCODE) {$LASTEXITCODE} else {1}} }")
		line("")
	}
	notice := func(text string) {
		line("echo " + psQuoteVariable(ansiBoldGreen+text+ansiReset))
	}

	body.WriteString(psFileVarLines(projectDir, files))
	if projectDir != "" {
		line("cd " + psDoubleQuote(strings.ReplaceAll(projectDir, "/", `\`)))
		checkErrorLevel()
	}
	if phase == PhaseAfter {
		notice("Running after script...")
	}
	for _, raw := range lines {
		cmd := strings.TrimSpace(raw)
		switch first, _, multi := strings.Cut(cmd, "\n"); {
		case cmd == "":
			line(`echo ""`)
		case multi:
			notice("$ " + first + " # collapsed multi-line command")
		default:
			notice("$ " + cmd)
		}
		line(cmd)
		checkErrorLevel()
	}

	return "& {" + psEOL + psEOL + body.String() + psEOL + "}" + psEOL + psEOL
}

func psReplaceSpecialChars(text string) string {
	text = strings.ReplaceAll(text, "`", "``")
	text = strings.ReplaceAll(text, "\a", "`a")
	text = strings.ReplaceAll(text, "\b", "`b")
	text = strings.ReplaceAll(text, "\f", "`f")
	text = strings.ReplaceAll(text, "\r", "`r")
	text = strings.ReplaceAll(text, "\n", "`n")
	text = strings.ReplaceAll(text, "\t", "`t")
	text = strings.ReplaceAll(text, "\v", "`v")
	text = strings.ReplaceAll(text, "#", "`#")
	text = strings.ReplaceAll(text, "'", "`'")
	text = strings.ReplaceAll(text, "\"", "`\"")

	return text
}

func psDoubleQuote(text string) string {
	text = psReplaceSpecialChars(text)
	text = strings.ReplaceAll(text, "“", "`“")
	text = strings.ReplaceAll(text, "”", "`”")
	text = strings.ReplaceAll(text, "„", "`„")

	return `"` + text + `"`
}

func psQuoteVariable(text string) string {
	text = psDoubleQuote(text)
	text = strings.ReplaceAll(text, "$", "`$")
	text = strings.ReplaceAll(text, "``e", "`e")

	return text
}
