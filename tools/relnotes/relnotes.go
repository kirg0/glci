package main

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	changelogName = "CHANGELOG.md"
	unreleased    = "Unreleased"
	linkPrefix    = "https://github.com/kirg0/glci/"
)

func changeKinds() []string {
	return []string{"Added", "Changed", "Deprecated", "Removed", "Fixed", "Security"}
}

type section struct {
	label     string
	version   [3]int
	line      int
	bodyStart int
	bodyEnd   int
}

type changelog struct {
	lines    []string
	sections []section
}

func splitLines(src []byte) []string {
	text := strings.ReplaceAll(string(src), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	return strings.Split(text, "\n")
}

func parseVersion(s string) ([3]int, bool) {
	m := regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`).FindStringSubmatch(s)
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		v[i] = n
	}
	return v, true
}

type lineError struct {
	line int
	msg  string
}

func (e lineError) Error() string {
	if e.line == 0 {
		return changelogName + ": " + e.msg
	}
	return fmt.Sprintf("%s:%d: %s", changelogName, e.line, e.msg)
}

func problem(line int, format string, args ...any) error {
	return lineError{line: line, msg: fmt.Sprintf(format, args...)}
}

func joinByLine(problems []error) error {
	key := func(err error) int {
		var le lineError
		if errors.As(err, &le) && le.line > 0 {
			return le.line
		}
		return math.MaxInt
	}
	slices.SortStableFunc(problems, func(a, b error) int { return cmp.Compare(key(a), key(b)) })
	return errors.Join(problems...)
}

func parseChangelog(src []byte) (changelog, error) {
	linkRe := regexp.MustCompile(`^\[([^\]]+)\]: (\S+)$`)
	versionRe := regexp.MustCompile(`^## \[([^\]]+)\] - (.+)$`)
	lines := splitLines(src)

	var problems []error
	if lines[0] != "# Changelog" {
		problems = append(problems, problem(1, "the first line must be # Changelog"))
	}

	footer := len(lines)
	for footer > 0 && (strings.TrimSpace(lines[footer-1]) == "" || linkRe.MatchString(lines[footer-1])) {
		footer--
	}

	var sections []section
	links := map[string]int{}
	fenced := false
	closeSection := func(end int) {
		if len(sections) > 0 && sections[len(sections)-1].bodyEnd < 0 {
			sections[len(sections)-1].bodyEnd = end
		}
	}
	for i, line := range lines {
		n := i + 1
		if i >= footer {
			m := linkRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			if prev, ok := links[m[1]]; ok {
				problems = append(problems, problem(n, "link [%s] is already defined on line %d", m[1], prev))
				continue
			}
			links[m[1]] = n
			if !strings.HasPrefix(m[2], linkPrefix) {
				problems = append(problems, problem(n, "link [%s] must start with %s", m[1], linkPrefix))
			}
			continue
		}
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if m := linkRe.FindStringSubmatch(line); m != nil {
			problems = append(problems, problem(n, "link [%s] must be at the end of the file, after the last section", m[1]))
			continue
		}
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		closeSection(i)
		s := section{line: n, bodyStart: i + 1, bodyEnd: -1}
		if len(sections) == 0 {
			if line == "## ["+unreleased+"]" {
				s.label = unreleased
				sections = append(sections, s)
				continue
			}
			problems = append(problems, problem(n, "the first section must be ## [%s], got %q", unreleased, line))
		}
		m := versionRe.FindStringSubmatch(line)
		if m == nil {
			problems = append(problems, problem(n, "want ## [X.Y.Z] - YYYY-MM-DD, got %q", line))
			sections = append(sections, s)
			continue
		}
		s.label = m[1]
		v, ok := parseVersion(m[1])
		if !ok {
			problems = append(problems, problem(n, "%q is not a release version X.Y.Z", m[1]))
		}
		s.version = v
		if _, err := time.Parse("2006-01-02", m[2]); err != nil {
			problems = append(problems, problem(n, "%q is not a date YYYY-MM-DD", m[2]))
		}
		sections = append(sections, s)
	}
	closeSection(footer)
	if fenced {
		problems = append(problems, problem(0, "a code fence is not closed"))
	}
	if len(sections) == 0 {
		problems = append(problems, problem(0, "no ## [%s] section", unreleased))
	}

	if len(sections) > 0 {
		problems = append(problems, checkPreamble(lines[:sections[0].line-1])...)
	}
	var previous *section
	seen := map[string]int{}
	for i := range sections {
		s := &sections[i]
		problems = append(problems, checkSubsections(lines, *s)...)
		if s.label == "" {
			continue
		}
		if prev, ok := seen[s.label]; ok {
			problems = append(problems, problem(s.line, "version %s is already listed on line %d", s.label, prev))
			continue
		}
		seen[s.label] = s.line
		if _, ok := links[s.label]; !ok {
			problems = append(problems, problem(s.line, "no link [%s]: %s... at the end of the file", s.label, linkPrefix))
		}
		if s.label == unreleased {
			continue
		}
		if _, ok := parseVersion(s.label); !ok {
			continue
		}
		if previous != nil && slices.Compare(s.version[:], previous.version[:]) >= 0 {
			problems = append(problems, problem(s.line, "version %s must be below %s on line %d", s.label, previous.label, previous.line))
		}
		previous = s
	}
	return changelog{lines: lines, sections: sections}, joinByLine(problems)
}

func checkPreamble(lines []string) []error {
	var problems []error
	for i, line := range lines {
		if strings.HasPrefix(line, "### ") {
			problems = append(problems, problem(i+1, "%q is outside any ## section", line))
		}
	}
	return problems
}

func checkSubsections(lines []string, s section) []error {
	var problems []error
	kinds := changeKinds()
	last := -1
	seen := map[int]bool{}
	count := 0
	heading := -1
	fenced := false
	closeHeading := func(end int) {
		if heading >= 0 && blank(lines[heading+1:end]) {
			problems = append(problems, problem(heading+1, "%q has no entries", lines[heading]))
		}
	}
	for i := s.bodyStart; i < s.bodyEnd; i++ {
		line := lines[i]
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
			continue
		}
		if fenced || !strings.HasPrefix(line, "### ") {
			continue
		}
		closeHeading(i)
		heading = i
		count++
		kind := slices.Index(kinds, strings.TrimPrefix(line, "### "))
		switch {
		case kind < 0:
			problems = append(problems, problem(i+1, "%q is not one of ### %s", line, strings.Join(kinds, ", ")))
		case seen[kind]:
			problems = append(problems, problem(i+1, "%q appears twice in one version", line))
		case kind < last:
			seen[kind] = true
			problems = append(problems, problem(i+1, "%q must come before ### %s", line, kinds[last]))
		default:
			seen[kind] = true
			last = kind
		}
	}
	closeHeading(s.bodyEnd)
	if count == 0 && s.label != unreleased {
		problems = append(problems, problem(s.line, "%q has no ### section", lines[s.line-1]))
	}
	return problems
}

func blank(lines []string) bool {
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			return false
		}
	}
	return true
}

func checkChangelog(src []byte) error {
	_, err := parseChangelog(src)
	return err
}

func releaseNotes(src []byte, tag string) (string, error) {
	tagRe := regexp.MustCompile(`^v((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*))(-[0-9A-Za-z.-]+)?$`)
	c, err := parseChangelog(src)
	if err != nil {
		return "", err
	}
	m := tagRe.FindStringSubmatch(tag)
	if m == nil {
		return "", fmt.Errorf("tag %q is not v<major>.<minor>.<patch>[-<pre-release>]", tag)
	}
	label := m[1]
	if m[2] != "" {
		label = unreleased
	}
	i := slices.IndexFunc(c.sections, func(s section) bool { return s.label == label })
	if i < 0 {
		return "", fmt.Errorf("%s has no section for %s", changelogName, label)
	}
	s := c.sections[i]
	body := c.lines[s.bodyStart:s.bodyEnd]
	for len(body) > 0 && strings.TrimSpace(body[0]) == "" {
		body = body[1:]
	}
	for len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
		body = body[:len(body)-1]
	}
	if len(body) == 0 {
		return "", fmt.Errorf("%s:%d: [%s] is empty, a pre-release of %s needs its notes there", changelogName, s.line, unreleased, tag)
	}
	return strings.Join(body, "\n"), nil
}
