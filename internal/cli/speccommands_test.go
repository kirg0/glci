package cli_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	commandsSection = "4.1"
	minSpecCommands = 17
)

var (
	errSpecNoTable          = errors.New("section holds no table")
	errSpecBadRow           = errors.New("table row has a shape the parser does not read")
	errSpecDuplicateCommand = errors.New("command listed twice")
)

var (
	specCommandRowRe = regexp.MustCompile("^\\|\\s*`glci ([a-z]+)(?: ([^`]+))?`\\s*\\|(.*)\\|\\s*$")
	specTableRuleRe  = regexp.MustCompile(`^\|(?:\s*:?-+:?\s*\|)+\s*$`)
	specSubcommandRe = regexp.MustCompile("`([a-z]+)`")
)

type specCommand struct {
	Name        string
	Args        string
	Subcommands []string
	Line        int
}

func specCommands(t *testing.T) []specCommand {
	t.Helper()

	path := filepath.Join(repoRoot(t), specFileName)
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	commands, err := parseSpecCommands(src)
	if err != nil {
		t.Fatalf("%s: %v", specFileName, err)
	}
	if len(commands) < minSpecCommands {
		t.Fatalf("%s gave %d commands (§%s), want at least %d; a parser that reads too little turns the command gate green on nothing",
			specFileName, len(commands), commandsSection, minSpecCommands)
	}
	t.Logf("expectation from %s: %d commands (§%s)", specFileName, len(commands), commandsSection)

	return commands
}

func parseSpecCommands(src []byte) ([]specCommand, error) {
	body, err := sectionBody(splitSpecLines(src), commandsSection)
	if err != nil {
		return nil, err
	}

	var rows []specLine
	for _, l := range body[1:] {
		if strings.HasPrefix(l.Text, "|") {
			rows = append(rows, l)

			continue
		}
		if len(rows) > 0 {
			break
		}
	}
	if len(rows) < 2 || !specTableRuleRe.MatchString(rows[1].Text) {
		return nil, fmt.Errorf("§%s starting at line %d: %w", commandsSection, body[0].Number, errSpecNoTable)
	}

	var out []specCommand
	index := map[string]int{}
	for _, l := range rows[2:] {
		m := specCommandRowRe.FindStringSubmatch(l.Text)
		if m == nil {
			return nil, fmt.Errorf("line %d %q: %w", l.Number, l.Text, errSpecBadRow)
		}
		if i, seen := index[m[1]]; seen {
			return nil, fmt.Errorf("%s at lines %d and %d: %w", m[1], out[i].Line, l.Number, errSpecDuplicateCommand)
		}

		var subs []string
		for _, s := range specSubcommandRe.FindAllStringSubmatch(m[3], -1) {
			subs = append(subs, s[1])
		}
		index[m[1]] = len(out)
		out = append(out, specCommand{Name: m[1], Args: m[2], Subcommands: subs, Line: l.Number})
	}

	return out, nil
}
