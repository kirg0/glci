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
	specFileName           = "SPEC.md"
	globalFlagsSection     = "4.2"
	subcommandFlagsSection = "4.2.1"
	minSpecGlobalFlags     = 40
	minSpecSubcommandFlags = 9
)

var (
	errSpecNoSection     = errors.New("section not found")
	errSpecSectionTwice  = errors.New("section heading appears twice")
	errSpecNoFence       = errors.New("section holds no fenced block")
	errSpecBadLine       = errors.New("line has a shape the parser does not read")
	errSpecDuplicateFlag = errors.New("flag listed twice with different shapes")
	errSpecOrphanLine    = errors.New("continuation line with no glci line above it")
)

var (
	specNumberedHeadingRe = regexp.MustCompile(`^(#{1,6})\s+([0-9]+(?:\.[0-9]+)*)(?:\s|$)`)
	specAnyHeadingRe      = regexp.MustCompile(`^(#{1,6})\s`)
	specGlobalFlagRe      = regexp.MustCompile(`^(?:-([A-Za-z]), )?--([a-z][a-z0-9-]*)(?:\s|$)`)
	specFlagTokenRe       = regexp.MustCompile(`^--([a-z][a-z0-9-]*)$`)
)

type specFlag struct {
	Name      string
	Shorthand string
	Line      int
}

type specFlagSet struct {
	Global     []specFlag
	Subcommand map[string][]specFlag
}

type specLine struct {
	Number int
	Text   string
}

func repoRoot(t *testing.T) string {
	t.Helper()

	start, err := os.Getwd()
	if err != nil {
		t.Fatalf("cannot determine the working directory: %v", err)
	}

	for dir := start; ; {
		if regularFile(filepath.Join(dir, specFileName)) && regularFile(filepath.Join(dir, "go.mod")) {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	t.Skipf("%s next to go.mod was not found in %s or in any parent directory; the command and flag gates read SPEC §4.1, §4.2 and §4.2.1", specFileName, start)

	return ""
}

func regularFile(path string) bool {
	info, err := os.Stat(path)

	return err == nil && !info.IsDir()
}

func specFlags(t *testing.T) specFlagSet {
	t.Helper()

	path := filepath.Join(repoRoot(t), specFileName)
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	set, err := parseSpecFlags(src)
	if err != nil {
		t.Fatalf("%s: %v", specFileName, err)
	}

	subcommands := 0
	for _, flags := range set.Subcommand {
		subcommands += len(flags)
	}
	if len(set.Global) < minSpecGlobalFlags || subcommands < minSpecSubcommandFlags {
		t.Fatalf("%s gave %d global flags (§%s) and %d subcommand flags (§%s), want at least %d and %d; a parser that reads too little turns the flag gate green on nothing",
			specFileName, len(set.Global), globalFlagsSection, subcommands, subcommandFlagsSection, minSpecGlobalFlags, minSpecSubcommandFlags)
	}
	t.Logf("expectation from %s: %d global flags (§%s), %d subcommand flags on %d commands (§%s)",
		specFileName, len(set.Global), globalFlagsSection, subcommands, len(set.Subcommand), subcommandFlagsSection)

	return set
}

func parseSpecFlags(src []byte) (specFlagSet, error) {
	lines := splitSpecLines(src)

	globalBlock, err := sectionFence(lines, globalFlagsSection)
	if err != nil {
		return specFlagSet{}, err
	}
	global, err := parseGlobalFlagBlock(globalBlock)
	if err != nil {
		return specFlagSet{}, err
	}

	subBlock, err := sectionFence(lines, subcommandFlagsSection)
	if err != nil {
		return specFlagSet{}, err
	}
	sub, err := parseSubcommandFlagBlock(subBlock)
	if err != nil {
		return specFlagSet{}, err
	}

	return specFlagSet{Global: global, Subcommand: sub}, nil
}

func splitSpecLines(src []byte) []specLine {
	raw := strings.Split(string(src), "\n")
	out := make([]specLine, 0, len(raw))
	for i, text := range raw {
		out = append(out, specLine{Number: i + 1, Text: strings.TrimRight(text, "\r")})
	}

	return out
}

func isFence(text string) bool {
	return strings.HasPrefix(strings.TrimLeft(text, " "), "```")
}

func sectionFence(lines []specLine, number string) ([]specLine, error) {
	body, err := sectionBody(lines, number)
	if err != nil {
		return nil, err
	}

	var block []specLine
	opened := false
	for _, l := range body[1:] {
		if isFence(l.Text) {
			if opened {
				return block, nil
			}
			opened = true

			continue
		}
		if opened {
			block = append(block, l)
		}
	}

	return nil, fmt.Errorf("§%s starting at line %d: %w", number, body[0].Number, errSpecNoFence)
}

func sectionBody(lines []specLine, number string) ([]specLine, error) {
	start, level := -1, 0
	inFence := false
	for i, l := range lines {
		if isFence(l.Text) {
			inFence = !inFence

			continue
		}
		if inFence {
			continue
		}
		if m := specNumberedHeadingRe.FindStringSubmatch(l.Text); m != nil && m[2] == number {
			if start >= 0 {
				return nil, fmt.Errorf("§%s at lines %d and %d: %w", number, lines[start-1].Number, l.Number, errSpecSectionTwice)
			}
			start, level = i+1, len(m[1])
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("§%s: %w", number, errSpecNoSection)
	}

	end := len(lines)
	inFence = false
	for i := start; i < len(lines); i++ {
		if isFence(lines[i].Text) {
			inFence = !inFence

			continue
		}
		if inFence {
			continue
		}
		if m := specAnyHeadingRe.FindStringSubmatch(lines[i].Text); m != nil && len(m[1]) <= level {
			end = i

			break
		}
	}

	return lines[start-1 : end], nil
}

func parseGlobalFlagBlock(block []specLine) ([]specFlag, error) {
	var out []specFlag
	index := map[string]int{}
	for _, l := range block {
		text := strings.TrimSpace(l.Text)
		if text == "" {
			continue
		}
		if !strings.HasPrefix(text, "-") {
			if strings.Contains(text, "--") {
				return nil, fmt.Errorf("line %d %q: %w", l.Number, l.Text, errSpecBadLine)
			}

			continue
		}
		m := specGlobalFlagRe.FindStringSubmatchIndex(text)
		if m == nil || argumentNamesFlag(text[m[5]:]) {
			return nil, fmt.Errorf("line %d %q: %w", l.Number, l.Text, errSpecBadLine)
		}
		shorthand := ""
		if m[2] >= 0 {
			shorthand = text[m[2]:m[3]]
		}
		flag := specFlag{Name: text[m[4]:m[5]], Shorthand: shorthand, Line: l.Number}
		if i, seen := index[flag.Name]; seen {
			if out[i].Shorthand != flag.Shorthand {
				return nil, fmt.Errorf("--%s at lines %d and %d: %w", flag.Name, out[i].Line, l.Number, errSpecDuplicateFlag)
			}

			continue
		}
		index[flag.Name] = len(out)
		out = append(out, flag)
	}

	return out, nil
}

func argumentNamesFlag(afterName string) bool {
	argument := afterName
	if i := strings.Index(afterName, "  "); i >= 0 {
		argument = afterName[:i]
	}
	for _, word := range strings.Fields(argument) {
		if strings.HasPrefix(strings.TrimLeft(word, ",/"), "--") {
			return true
		}
	}

	return false
}

func parseSubcommandFlagBlock(block []specLine) (map[string][]specFlag, error) {
	out := map[string][]specFlag{}
	command := ""
	for _, l := range block {
		fields := strings.Fields(l.Text)
		if len(fields) == 0 {
			continue
		}

		rest := fields
		switch {
		case fields[0] == programName && len(fields) >= 2:
			command = fields[1]
			rest = fields[2:]
		case command == "" || !strings.HasPrefix(l.Text, " "):
			return nil, fmt.Errorf("line %d %q: %w", l.Number, l.Text, errSpecOrphanLine)
		}

		path := command
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			path = command + " " + rest[0]
			rest = rest[1:]
		}
		if len(rest) == 0 || !strings.HasPrefix(rest[0], "-") {
			if strings.Contains(l.Text, "--") {
				return nil, fmt.Errorf("line %d %q: %w", l.Number, l.Text, errSpecBadLine)
			}

			continue
		}

		m := specFlagTokenRe.FindStringSubmatch(rest[0])
		if m == nil {
			return nil, fmt.Errorf("line %d %q: %w", l.Number, l.Text, errSpecBadLine)
		}
		at := strings.Index(l.Text, rest[0])
		if argumentNamesFlag(l.Text[at+len(rest[0]):]) {
			return nil, fmt.Errorf("line %d %q: %w", l.Number, l.Text, errSpecBadLine)
		}
		for _, prior := range out[path] {
			if prior.Name == m[1] {
				return nil, fmt.Errorf("%s --%s at lines %d and %d: %w", path, m[1], prior.Line, l.Number, errSpecDuplicateFlag)
			}
		}
		out[path] = append(out[path], specFlag{Name: m[1], Line: l.Number})
	}

	return out, nil
}
