package cli_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/events"
)

const (
	skillDir      = "../../skills/glci"
	skillCasesDir = "../../testdata/skill"
	pluginDir     = "../../.claude-plugin"
	formulaFile   = "../../Formula/glci.rb"
)

type skillFile struct {
	rel  string
	text string
}

type skillBlock struct {
	file  string
	line  int
	info  string
	lines []string
}

func skillFiles(t *testing.T) []skillFile {
	t.Helper()

	var out []skillFile
	err := filepath.WalkDir(skillDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(skillDir, path)
		if err != nil {
			return err
		}
		out = append(out, skillFile{rel: filepath.ToSlash(rel), text: string(src)})

		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", skillDir, err)
	}
	if len(out) == 0 {
		t.Fatalf("%s holds no files: a gate that scanned nothing proves nothing", skillDir)
	}

	return out
}

func splitSkillMarkdown(t *testing.T, file, text string) (string, []skillBlock) {
	t.Helper()

	var prose strings.Builder
	var blocks []skillBlock
	var cur *skillBlock
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		switch {
		case strings.HasPrefix(trimmed, "```") && cur == nil:
			cur = &skillBlock{file: file, line: i + 1, info: strings.TrimSpace(trimmed[3:])}
		case strings.HasPrefix(trimmed, "```"):
			blocks = append(blocks, *cur)
			cur = nil
		case cur != nil:
			cur.lines = append(cur.lines, line)
		default:
			prose.WriteString(line)
			prose.WriteByte('\n')
		}
	}
	if cur != nil {
		t.Fatalf("%s:%d: a fenced block that never closes", file, cur.line)
	}

	return prose.String(), blocks
}

func proseSpans(prose string) []string {
	var out []string
	for _, s := range codeSpans(prose) {
		out = append(out, strings.Join(strings.Fields(s), " "))
	}

	return out
}

type skillMarker struct {
	code int
	dir  string
}

var skillMarkerRe = regexp.MustCompile(`^# expect: exit (\d+) in testdata/skill/([a-z][a-z0-9-]*)$`)

func markerOf(b skillBlock) (m skillMarker, marked bool, problem string) {
	if len(b.lines) == 0 || !strings.HasPrefix(b.lines[0], "# expect:") {
		return skillMarker{}, false, ""
	}
	sub := skillMarkerRe.FindStringSubmatch(b.lines[0])
	if sub == nil {
		return skillMarker{}, true, fmt.Sprintf("%s:%d: the first line %q is not \"# expect: exit N in testdata/skill/<case>\"", b.file, b.line+1, b.lines[0])
	}
	code, _ := strconv.Atoi(sub[1])

	return skillMarker{code: code, dir: sub[2]}, true, ""
}

var skillSegmentSplit = regexp.MustCompile(`&&|\|\||;|\|`)

func isShellComment(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "#")
}

func unquoteWord(w string) string {
	return strings.Trim(w, `'"`)
}

type skillCall struct {
	words  []string
	docker bool
	line   string
}

func callsOfLine(line string) []skillCall {
	if isShellComment(line) {
		return nil
	}
	docker := strings.HasPrefix(strings.TrimSpace(line), "docker")
	var out []skillCall
	for _, seg := range skillSegmentSplit.Split(line, -1) {
		words := strings.Fields(seg)
		if len(words) > 0 && words[0] == "glci" {
			out = append(out, skillCall{words: words[1:], docker: docker, line: line})
		}
	}

	return out
}

func callsOfSpan(span string) []skillCall {
	if !strings.HasPrefix(span, "glci ") {
		return nil
	}

	return callsOfLine(span)
}

type skillNames struct {
	root       *cobra.Command
	allLong    map[string]bool
	allShort   map[string]bool
	perCommand map[string]map[string]bool
	ids        []string
	idSet      map[string]bool
	idPrefixes map[string]bool
	events     map[string]bool
	refWords   map[string]bool
}

var jobTraps = []string{"build"}

func skillSubcommands(c *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	for _, sub := range c.Commands() {
		if sub.Name() != "help" && sub.Name() != "completion" {
			out = append(out, sub)
		}
	}

	return out
}

func newSkillNames(t *testing.T) skillNames {
	t.Helper()

	root := cli.NewRootCommand()
	n := skillNames{
		root: root, allLong: map[string]bool{}, allShort: map[string]bool{}, perCommand: map[string]map[string]bool{},
		idSet: map[string]bool{}, idPrefixes: map[string]bool{}, events: map[string]bool{}, refWords: map[string]bool{},
	}
	collect := func(set *pflag.FlagSet) {
		set.VisitAll(func(f *pflag.Flag) {
			n.allLong[f.Name] = true
			if f.Shorthand != "" {
				n.allShort[f.Shorthand] = true
			}
		})
	}
	collect(root.PersistentFlags())
	collect(root.LocalFlags())
	for _, c := range append([]*cobra.Command{root}, commandsOf(root)...) {
		if c != root {
			collect(c.LocalFlags())
		}
		set := map[string]bool{}
		for _, fs := range []*pflag.FlagSet{c.Flags(), c.InheritedFlags(), c.PersistentFlags()} {
			fs.VisitAll(func(f *pflag.Flag) {
				set[f.Name] = true
				if f.Shorthand != "" {
					set["-"+f.Shorthand] = true
				}
			})
		}
		n.perCommand[c.CommandPath()] = set
	}
	for _, id := range check.IDs() {
		n.ids = append(n.ids, string(id))
		n.idSet[string(id)] = true
		first, _, _ := strings.Cut(string(id), ".")
		n.idPrefixes[first] = true
	}
	for _, typ := range events.Types() {
		n.events[string(typ)] = true
	}
	prose, _ := splitSkillMarkdown(t, referenceFile, readReference(t))
	for _, span := range codeSpans(prose) {
		for _, w := range regexp.MustCompile(`[a-z][a-z0-9_]*`).FindAllString(span, -1) {
			n.refWords[w] = true
		}
	}

	return n
}

var skillWordForm = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func (n skillNames) resolve(words []string) (*cobra.Command, error) {
	cur := n.root
	for _, w := range words {
		w = unquoteWord(w)
		subs := skillSubcommands(cur)
		if !skillWordForm.MatchString(w) || len(subs) == 0 {
			break
		}
		next := slices.IndexFunc(subs, func(c *cobra.Command) bool { return c.Name() == w })
		switch {
		case next >= 0:
			cur = subs[next]
		case cur != n.root:
			return nil, fmt.Errorf("%q is not a subcommand of %q", w, cur.CommandPath())
		case slices.Contains(jobTraps, w):
			return subs[slices.IndexFunc(subs, func(c *cobra.Command) bool { return c.Name() == "run" })], nil
		default:
			return nil, fmt.Errorf("%q is neither a command nor a word of the job traps", w)
		}
	}

	return cur, nil
}

func (n skillNames) isRun(c *cobra.Command) bool {
	return c != nil && c.Name() == "run" && c.Parent() == n.root
}

var (
	skillLongFlag  = regexp.MustCompile(`^--[a-z][a-z0-9-]*`)
	skillShortFlag = regexp.MustCompile(`^-[A-Za-z]$`)
)

func flagsOf(words []string) (long, short []string) {
	for _, w := range words {
		w = unquoteWord(w)
		switch {
		case skillLongFlag.MatchString(w):
			name, _, _ := strings.Cut(strings.TrimPrefix(skillLongFlag.FindString(w), "--"), "=")
			long = append(long, name)
		case skillShortFlag.MatchString(w):
			short = append(short, w[1:])
		}
	}

	return long, short
}

func (n skillNames) registeredAt(c *cobra.Command, long, short string) bool {
	if long == "help" || long == "version" || short == "h" {
		return true
	}

	return n.perCommand[c.CommandPath()][long] || n.perCommand[c.CommandPath()]["-"+short]
}

func (n skillNames) callProblems(words []string) []string {
	cmd, err := n.resolve(words)
	if err != nil {
		return []string{"glci " + strings.Join(words, " ") + ": " + err.Error()}
	}
	var out []string
	long, short := flagsOf(words)
	for _, f := range long {
		if !n.registeredAt(cmd, f, "") {
			out = append(out, fmt.Sprintf("--%s is not a flag of %q", f, cmd.CommandPath()))
		}
	}
	for _, f := range short {
		if !n.registeredAt(cmd, "", f) {
			out = append(out, fmt.Sprintf("-%s is not a flag of %q", f, cmd.CommandPath()))
		}
	}

	return out
}

var skillIDToken = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.$/-])([a-z][a-z0-9_]*(?:\.[a-z0-9_]+)*(?:\.\*|\*)?)`)

func (n skillNames) idProblems(text string) []string {
	var out []string
	for _, m := range skillIDToken.FindAllStringSubmatch(text, -1) {
		tok := m[1]
		first, _, dotted := strings.Cut(tok, ".")
		if !dotted || !n.idPrefixes[first] {
			continue
		}
		if stem, wild := strings.CutSuffix(tok, "*"); wild {
			if !slices.ContainsFunc(n.ids, func(id string) bool { return strings.HasPrefix(id, stem) }) {
				out = append(out, fmt.Sprintf("%q matches no check ID", tok))
			}

			continue
		}
		if !n.idSet[tok] {
			out = append(out, fmt.Sprintf("%q looks like a check ID, but the registry holds none", tok))
		}
	}

	return out
}

var skillEventSpan = regexp.MustCompile(`^([a-z][a-z0-9]*(?:_[a-z0-9]+)+)((?:\.[a-z0-9_]+(?:\[\])?|\[\])*)$`)

func (n skillNames) eventSpanProblems(span string) []string {
	m := skillEventSpan.FindStringSubmatch(span)
	if m == nil {
		return nil
	}
	if !n.events[m[1]] {
		if n.refWords[m[1]] {
			return nil
		}

		return []string{fmt.Sprintf("%q is neither an event of the catalog nor a word of a code span of the reference", m[1])}
	}
	rest := strings.TrimPrefix(m[2], ".")
	if rest == "" {
		return nil
	}
	if _, err := resolveJSONPath(reflect.TypeOf(referenceEventShapes[events.Type(m[1])]), rest); err != nil {
		return []string{fmt.Sprintf("%q: %v", span, err)}
	}

	return nil
}

func (n skillNames) spanProblems(span string) []string {
	var out []string
	for _, c := range callsOfSpan(span) {
		out = append(out, n.callProblems(c.words)...)
	}
	if strings.HasPrefix(span, "-") {
		long, short := flagsOf(strings.Fields(span))
		for _, f := range long {
			if !n.allLong[f] && f != "help" && f != "version" {
				out = append(out, fmt.Sprintf("--%s is registered by no command", f))
			}
		}
		for _, f := range short {
			if !n.allShort[f] && f != "h" {
				out = append(out, fmt.Sprintf("-%s is registered by no command", f))
			}
		}
	}
	out = append(out, n.idProblems(span)...)

	return append(out, n.eventSpanProblems(span)...)
}

var skillBlockEvents = []*regexp.Regexp{
	regexp.MustCompile(`\.event\s*==\s*"([a-z_]+)"`),
	regexp.MustCompile(`"event":"([a-z_]+)"`),
	regexp.MustCompile(`"event":"\(([a-z_|]+)\)"`),
}

func blockCalls(b skillBlock) []skillCall {
	var out []skillCall
	for _, line := range b.lines {
		out = append(out, callsOfLine(line)...)
	}

	return out
}

func (n skillNames) blockProblems(b skillBlock) []string {
	var out []string
	for _, c := range blockCalls(b) {
		out = append(out, n.callProblems(c.words)...)
	}
	for _, line := range b.lines {
		if isShellComment(line) {
			continue
		}
		out = append(out, n.idProblems(line)...)
		for _, re := range skillBlockEvents {
			for _, m := range re.FindAllStringSubmatch(line, -1) {
				for name := range strings.SplitSeq(m[1], "|") {
					if !n.events[name] {
						out = append(out, fmt.Sprintf("%q is not an event of the catalog", name))
					}
				}
			}
		}
	}

	return out
}

func TestSkillNameRules(t *testing.T) {
	t.Parallel()

	n := newSkillNames(t)
	spans := []struct {
		span string
		why  string
		want string
	}{
		{span: "glci check --non-interactive --output json-brief", why: "a real command with real flags"},
		{span: "glci dump --to x", want: "--to is not a flag of", why: "--to belongs to baseline write, not to dump"},
		{span: "glci baseline chek", want: `"chek" is not a subcommand`, why: "a group command takes one of its subcommands"},
		{span: "glci baseline write --to f", why: "the flag of the subcommand"},
		{span: "glci show deploy --changed doc/index.md", why: "a leaf command takes an argument that is not checked"},
		{span: "glci build", why: "the trap word of the job traps is allowed"},
		{span: "glci deploy", want: "neither a command nor a word of the job traps", why: "any other first word would run a job"},
		{span: "glci run [job...]", why: "a placeholder ends the path"},
		{span: "glci --version", why: "version is a registered flag"},
		{span: "glci lint --output json | head -n 1", why: "the pipe ends the call"},
		{span: "--output json-brief", why: "a flag span is checked against every command"},
		{span: "--no-such-flag", want: "registered by no command", why: "a span starting with a dash names flags"},
		{span: "-tags docker", why: "not the form of a flag"},
		{span: "env.git.shallow", why: "a registered ID"},
		{span: "env.git.shalow", want: "looks like a check ID", why: "a typo of an ID"},
		{span: "inc.*", why: "a prefix of IDs"},
		{span: "env.runtime*", why: "a prefix of IDs without the dot"},
		{span: "env.nothing*", want: "matches no check ID", why: "a prefix that matches no ID"},
		{span: "data.version", why: "the first part is no check prefix"},
		{span: "job_finished", why: "an event"},
		{span: "job_finished.log", why: "a field of an event"},
		{span: "pipeline_resolved.jobs[]", why: "a list field of an event"},
		{span: "job_finsihed", want: "neither an event of the catalog", why: "a typo of an event"},
		{span: "job_finished.nothing", want: "no field", why: "a field the event does not have"},
		{span: "allow_failure", why: "a word of a code span of the reference"},
	}
	for _, tc := range spans {
		t.Run(tc.span, func(t *testing.T) {
			t.Parallel()

			got := strings.Join(n.spanProblems(tc.span), "\n")
			switch {
			case tc.want == "" && got != "":
				t.Errorf("span %q is rejected: %s\nwhy it should pass: %s", tc.span, got, tc.why)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Errorf("span %q: problems = %q, want one holding %q\nwhy: %s", tc.span, got, tc.want, tc.why)
			}
		})
	}

	blocks := []struct {
		name string
		line string
		want string
	}{
		{name: "event filter", line: `jq -c 'select(.event=="error")' f`},
		{name: "event typo in a filter", line: `jq -c 'select(.event=="job_finsihed")' f`, want: "not an event"},
		{name: "event alternatives", line: `grep -E '"event":"(error|pipeline_finished)"' f`},
		{name: "event typo in alternatives", line: `grep -E '"event":"(error|pipeline_finsihed)"' f`, want: "not an event"},
		{name: "a call in a block", line: `glci baseline chek --from x`, want: "not a subcommand"},
		{name: "a call after a semicolon", line: `echo a; glci dump --to x`, want: "--to is not a flag"},
		{name: "an ID after a slash is a file", line: `diff "$tmp/env.yml" x`},
	}
	for _, tc := range blocks {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := strings.Join(n.blockProblems(skillBlock{info: "sh", lines: []string{tc.line}}), "\n")
			switch {
			case tc.want == "" && got != "":
				t.Errorf("line %q is rejected: %s", tc.line, got)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Errorf("line %q: problems = %q, want one holding %q", tc.line, got, tc.want)
			}
		})
	}
}

func TestSkillTrapWordsAreNoCommands(t *testing.T) {
	t.Parallel()

	root := cli.NewRootCommand()
	for _, w := range jobTraps {
		for _, c := range skillSubcommands(root) {
			if c.Name() == w {
				t.Errorf("%q is a command now: the skill's warning about it as a job name is stale", w)
			}
		}
	}
}

func TestSkillNamesExist(t *testing.T) {
	t.Parallel()

	n := newSkillNames(t)
	var problems []string
	spans, blocks, calls := 0, 0, 0
	for _, f := range skillFiles(t) {
		prose, bs := splitSkillMarkdown(t, f.rel, f.text)
		for _, span := range proseSpans(prose) {
			spans++
			calls += len(callsOfSpan(span))
			for _, p := range n.spanProblems(span) {
				problems = append(problems, fmt.Sprintf("%s: span `%s`: %s", f.rel, span, p))
			}
		}
		for _, b := range bs {
			blocks++
			calls += len(blockCalls(b))
			for _, p := range n.blockProblems(b) {
				problems = append(problems, fmt.Sprintf("%s:%d: %s", f.rel, b.line, p))
			}
		}
	}
	if spans == 0 || blocks == 0 || calls == 0 {
		t.Fatalf("the gate saw %d spans, %d blocks, %d glci calls: it scanned nothing", spans, blocks, calls)
	}
	if len(problems) > 0 {
		t.Errorf("%d names of the skill do not exist:\n%s", len(problems), strings.Join(problems, "\n"))
	}
	fmt.Printf("skill names: %d spans, %d blocks, %d glci calls checked, %d problems\n", spans, blocks, calls, len(problems))
}

func skillFrontmatterProblems(text, dir string) []string {
	lines := strings.Split(text, "\n")
	if lines[0] != "---" {
		return []string{"the file does not start with ---"}
	}
	end := slices.Index(lines[1:], "---")
	if end < 0 {
		return []string{"the frontmatter has no closing ---"}
	}

	topRe := regexp.MustCompile(`^([a-z][a-z-]*): (.+)$`)
	nestedRe := regexp.MustCompile(`^ {2}([a-z][a-z0-9-]*): (.+)$`)
	quoted := regexp.MustCompile(`^"([^"\\]*)"$`)
	simple := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
	value := func(raw string, quotedOnly bool) (string, bool) {
		if m := quoted.FindStringSubmatch(raw); m != nil {
			return m[1], true
		}

		return raw, !quotedOnly && simple.MatchString(raw)
	}

	var problems []string
	top, meta := map[string]string{}, map[string]string{}
	inMeta := false
	for _, line := range lines[1 : end+1] {
		if line == "metadata:" {
			if _, dup := top["metadata"]; dup {
				problems = append(problems, "key metadata repeats")
			}
			top["metadata"] = ""
			inMeta = true

			continue
		}
		if m := topRe.FindStringSubmatch(line); m != nil {
			inMeta = false
			v, ok := value(m[2], false)
			if !ok {
				problems = append(problems, fmt.Sprintf("the value of %s is neither quoted without \" and \\ nor a simple word: %q", m[1], m[2]))
			}
			if !slices.Contains([]string{"name", "description", "license", "compatibility", "metadata", "allowed-tools"}, m[1]) {
				problems = append(problems, "unknown key "+m[1])
			}
			if _, dup := top[m[1]]; dup {
				problems = append(problems, "key "+m[1]+" repeats")
			}
			top[m[1]] = v

			continue
		}
		if m := nestedRe.FindStringSubmatch(line); m != nil && inMeta {
			v, ok := value(m[2], true)
			if !ok {
				problems = append(problems, fmt.Sprintf("the value of metadata %s is not quoted: %q", m[1], m[2]))
			}
			if _, dup := meta[m[1]]; dup {
				problems = append(problems, "metadata key "+m[1]+" repeats")
			}
			meta[m[1]] = v

			continue
		}
		problems = append(problems, fmt.Sprintf("line %q is outside the strict frontmatter grammar", line))
	}

	if name := top["name"]; !regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`).MatchString(name) || utf8.RuneCountInString(name) > 64 || name != dir {
		problems = append(problems, fmt.Sprintf("name %q is not a lowercase hyphenated name of at most 64 characters equal to the directory %q", name, dir))
	}
	if n := utf8.RuneCountInString(top["description"]); n < 1 || n > 1024 {
		problems = append(problems, fmt.Sprintf("description holds %d characters, want 1 to 1024", n))
	}
	if n := utf8.RuneCountInString(top["compatibility"]); n > 500 {
		problems = append(problems, fmt.Sprintf("compatibility holds %d characters, want at most 500", n))
	}
	if v := meta["glci-min-version"]; !regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`).MatchString(v) {
		problems = append(problems, fmt.Sprintf("metadata glci-min-version %q is not a semantic version", v))
	}

	return problems
}

func TestSkillFrontmatterRules(t *testing.T) {
	t.Parallel()

	const valid = "---\nname: glci\ndescription: \"Validate.\"\nmetadata:\n  glci-min-version: \"1.1.0\"\n---\nbody\n"
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "a minimal valid file", text: valid},
		{name: "an upper case name", text: strings.Replace(valid, "name: glci", "name: Glci", 1), want: "name"},
		{name: "a name that is not the directory", text: strings.Replace(valid, "name: glci", "name: other", 1), want: "equal to the directory"},
		{name: "no description", text: strings.Replace(valid, "description: \"Validate.\"\n", "", 1), want: "description holds 0"},
		{name: "a repeated key", text: strings.Replace(valid, "name: glci\n", "name: glci\nname: glci\n", 1), want: "key name repeats"},
		{name: "an unknown key", text: strings.Replace(valid, "name: glci\n", "name: glci\ncolour: red\n", 1), want: "unknown key colour"},
		{name: "a folded scalar", text: strings.Replace(valid, "description: \"Validate.\"", "description: >", 1), want: "neither quoted"},
		{name: "an unquoted description", text: strings.Replace(valid, "\"Validate.\"", "Validate it", 1), want: "neither quoted"},
		{name: "a backslash in a quoted value", text: strings.Replace(valid, "Validate.", `Va\lidate.`, 1), want: "neither quoted"},
		{name: "an unquoted metadata value", text: strings.Replace(valid, `"1.1.0"`, "1.1.0", 1), want: "not quoted"},
		{name: "a version that is not semantic", text: strings.Replace(valid, "1.1.0", "1.1", 1), want: "not a semantic version"},
		{name: "a leading zero in a version", text: strings.Replace(valid, "1.1.0", "01.1.0", 1), want: "not a semantic version"},
		{name: "a description over the limit", text: strings.Replace(valid, "Validate.", strings.Repeat("x", 1025), 1), want: "description holds 1025"},
		{name: "a compatibility over the limit", text: strings.Replace(valid, "name: glci\n", "name: glci\ncompatibility: \""+strings.Repeat("x", 501)+"\"\n", 1), want: "compatibility holds 501"},
		{name: "an unclosed frontmatter", text: "---\nname: glci\n", want: "no closing"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := strings.Join(skillFrontmatterProblems(tc.text, "glci"), "\n")
			switch {
			case tc.want == "" && got != "":
				t.Errorf("problems = %q, want none", got)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Errorf("problems = %q, want one holding %q", got, tc.want)
			}
		})
	}
}

func TestSkillFormat(t *testing.T) {
	t.Parallel()

	abs, err := filepath.Abs(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range skillFiles(t) {
		if f.rel != "SKILL.md" {
			continue
		}
		if problems := skillFrontmatterProblems(f.text, filepath.Base(abs)); len(problems) > 0 {
			t.Errorf("the frontmatter of %s:\n%s", f.rel, strings.Join(problems, "\n"))
		}

		return
	}
	t.Fatal("skills/glci/SKILL.md is missing")
}

func TestSkillSize(t *testing.T) {
	t.Parallel()

	for _, f := range skillFiles(t) {
		lines := len(strings.Split(strings.TrimSuffix(f.text, "\n"), "\n"))
		switch {
		case f.rel == "SKILL.md":
			if lines > 500 || len(f.text) > 20000 {
				t.Errorf("%s holds %d lines and %d bytes, want at most 500 and 20000", f.rel, lines, len(f.text))
			}
		case strings.HasPrefix(f.rel, "references/"):
			if lines > 400 {
				t.Errorf("%s holds %d lines, want at most 400", f.rel, lines)
			}
		}
	}
}

type rawTable struct {
	heading string
	header  string
	rows    []string
}

func rawTablesOf(text string, keyHeading *regexp.Regexp) []rawTable {
	var out []rawTable
	heading, inFence := "", false
	var cur *rawTable
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.HasPrefix(strings.TrimLeft(line, " "), "```"):
			flush()
			inFence = !inFence
		case inFence:
		case strings.HasPrefix(line, "#"):
			flush()
			heading = ""
			if keyHeading.MatchString(line) {
				heading = line
			}
		case strings.HasPrefix(line, "|"):
			if cur == nil {
				cur = &rawTable{heading: heading, header: line}
			} else {
				cur.rows = append(cur.rows, line)
			}
		default:
			flush()
		}
	}
	flush()

	return out
}

func referenceSection(t *testing.T, doc, name string) string {
	t.Helper()

	_, rest, found := strings.Cut(doc, "\n## "+name+"\n")
	if !found {
		t.Fatalf("%s has no %q section", referenceFile, "## "+name)
	}
	if before, _, more := strings.Cut(rest, "\n## "); more {
		rest = before
	}

	return rest
}

func tableCopyProblems(file string, skill, ref []rawTable, full, excluded func(rawTable) bool) []string {
	var out []string
	for _, st := range skill {
		if excluded(st) {
			continue
		}
		var match []rawTable
		for _, rt := range ref {
			if rt.heading == st.heading && rt.header == st.header {
				match = append(match, rt)
			}
		}
		if len(match) != 1 {
			out = append(out, fmt.Sprintf("%s: the table %q under %q has %d counterparts in the reference, want 1", file, st.header, st.heading, len(match)))

			continue
		}
		rt := match[0]
		if full(st) {
			if d := cmp.Diff(rt.rows, st.rows); d != "" {
				out = append(out, fmt.Sprintf("%s: the table %q under %q differs from the reference (-reference +skill):\n%s", file, st.header, st.heading, d))
			}

			continue
		}
		for _, row := range st.rows {
			if !slices.Contains(rt.rows, row) {
				out = append(out, fmt.Sprintf("%s: under %q, a row of %q that the reference does not hold byte for byte: %s", file, st.heading, st.header, row))
			}
		}
	}

	return out
}

func skillFileText(t *testing.T, rel string) string {
	t.Helper()

	for _, f := range skillFiles(t) {
		if f.rel == rel {
			return f.text
		}
	}
	t.Fatalf("%s/%s is missing", skillDir, rel)

	return ""
}

func TestSkillCommandsCopyTheReference(t *testing.T) {
	t.Parallel()

	doc := readReference(t)
	var ref []rawTable
	for _, name := range []string{"Commands", "Flags", "Not implemented in this release"} {
		ref = append(ref, rawTablesOf(referenceSection(t, doc, name), regexp.MustCompile(`^### `))...)
	}
	skill := rawTablesOf(skillFileText(t, "references/commands.md"), regexp.MustCompile(`^### `))

	problems := tableCopyProblems("references/commands.md", skill, ref,
		func(tb rawTable) bool {
			return tb.heading == "" && strings.HasPrefix(tb.header, "| Command | What it does |")
		},
		func(tb rawTable) bool { return tb.header == "| Code | Meaning |" },
	)
	if len(problems) > 0 {
		t.Errorf("%d differences from the reference:\n%s", len(problems), strings.Join(problems, "\n"))
	}

	copied := false
	for _, tb := range skill {
		if tb.heading == "" && strings.HasPrefix(tb.header, "| Command | What it does |") {
			copied = true
		}
	}
	if !copied {
		t.Error("references/commands.md holds no table of commands")
	}
}

func TestSkillExitCodeTableIsHandWritten(t *testing.T) {
	t.Parallel()

	var codes []string
	for _, tb := range rawTablesOf(skillFileText(t, "references/commands.md"), regexp.MustCompile(`^### `)) {
		if tb.header != "| Code | Meaning |" {
			continue
		}
		for _, row := range tb.rows[1:] {
			codes = append(codes, tableCells(row)[0])
		}
	}
	if d := cmp.Diff([]string{"0", "1", "2", "3", "4", "5", "6"}, codes); d != "" {
		t.Errorf("the first column of the exit code table (-want +got):\n%s", d)
	}
}

func TestSkillChecksCopyTheReference(t *testing.T) {
	t.Parallel()

	section := referenceSection(t, readReference(t), "Checks")
	text := skillFileText(t, "references/checks.md")

	pick := func(src string, prefix func(string) bool) []string {
		var out []string
		for line := range strings.SplitSeq(src, "\n") {
			if prefix(line) {
				out = append(out, line)
			}
		}

		return out
	}
	rows := func(l string) bool { return strings.HasPrefix(l, "|") }
	notes := regexp.MustCompile(`^\(\d+\) `).MatchString

	if len(pick(section, rows)) == 0 || len(pick(section, notes)) == 0 {
		t.Fatal("the Checks section of the reference holds no rows or no footnotes")
	}
	if d := cmp.Diff(pick(section, rows), pick(text, rows)); d != "" {
		t.Errorf("the table rows of checks.md differ from the reference (-reference +skill):\n%s", d)
	}
	if d := cmp.Diff(pick(section, notes), pick(text, notes)); d != "" {
		t.Errorf("the footnotes of checks.md differ from the reference (-reference +skill):\n%s", d)
	}
}

func TestSkillEventsCopyTheReference(t *testing.T) {
	t.Parallel()

	key := regexp.MustCompile("^#### `[a-z_]+`$")
	ref := rawTablesOf(referenceSection(t, readReference(t), "Event stream"), key)
	skill := rawTablesOf(skillFileText(t, "references/events.md"), key)

	problems := tableCopyProblems("references/events.md", skill, ref,
		func(tb rawTable) bool { return tb.heading == "" && tb.header == "| Key | Value |" },
		func(rawTable) bool { return false },
	)
	if len(problems) > 0 {
		t.Errorf("%d differences from the reference:\n%s", len(problems), strings.Join(problems, "\n"))
	}
	if len(skill) < 10 {
		t.Errorf("references/events.md holds %d tables, want the shell, the events table and the field tables", len(skill))
	}
}

func TestSkillTableCopyRule(t *testing.T) {
	t.Parallel()

	ref := []rawTable{{heading: "", header: "| A | B |", rows: []string{"|---|---|", "| 1 | x |", "| 2 | y |"}}}
	tests := []struct {
		name  string
		skill rawTable
		full  bool
		want  int
	}{
		{name: "a full copy", skill: rawTable{header: "| A | B |", rows: []string{"|---|---|", "| 1 | x |", "| 2 | y |"}}, full: true},
		{name: "a full copy without a row", skill: rawTable{header: "| A | B |", rows: []string{"|---|---|", "| 1 | x |"}}, full: true, want: 1},
		{name: "a subset", skill: rawTable{header: "| A | B |", rows: []string{"|---|---|", "| 2 | y |"}}},
		{name: "a changed row", skill: rawTable{header: "| A | B |", rows: []string{"|---|---|", "| 2 | z |"}}, want: 1},
		{name: "a table the reference lacks", skill: rawTable{header: "| C | D |", rows: []string{"|---|---|"}}, want: 1},
		{name: "a table under another heading", skill: rawTable{heading: "### H", header: "| A | B |", rows: []string{"|---|---|"}}, want: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tableCopyProblems("f", []rawTable{tc.skill}, ref, func(rawTable) bool { return tc.full }, func(rawTable) bool { return false })
			if len(got) != tc.want {
				t.Errorf("problems = %d, want %d:\n%s", len(got), tc.want, strings.Join(got, "\n"))
			}
		})
	}
}

func TestSkillExamplesAreMarkedWhereTheyCallGlci(t *testing.T) {
	t.Parallel()

	n := newSkillNames(t)
	var problems []string
	named := map[string]bool{}
	blocks, marked := 0, 0
	for _, f := range skillFiles(t) {
		_, bs := splitSkillMarkdown(t, f.rel, f.text)
		for _, b := range bs {
			blocks++
			where := fmt.Sprintf("%s:%d", f.rel, b.line)
			m, isMarked, problem := markerOf(b)
			if problem != "" {
				problems = append(problems, problem)

				continue
			}
			calls := blockCalls(b)
			if len(calls) > 0 && b.info != "sh" {
				problems = append(problems, where+": a block with a glci call is not an sh block")
			}
			if isMarked {
				marked++
				named[m.dir] = true
				if len(calls) == 0 {
					problems = append(problems, where+": a marker on a block that calls no glci")
				}
				for _, line := range b.lines {
					if strings.HasPrefix(strings.TrimSpace(line), "docker") {
						problems = append(problems, where+": a docker line in a marked block")
					}
				}
				for _, c := range calls {
					if cmd, err := n.resolve(c.words); err == nil && n.isRun(cmd) {
						problems = append(problems, where+": glci run in a marked block")
					}
					if c.docker {
						problems = append(problems, where+": a docker call in a marked block")
					}
				}
				if _, err := os.Stat(filepath.Join(skillCasesDir, m.dir)); err != nil {
					problems = append(problems, fmt.Sprintf("%s: the marker names testdata/skill/%s, which does not exist", where, m.dir))
				}
				for _, line := range b.lines {
					if len(callsOfLine(line)) == 0 {
						continue
					}
					if _, _, err := parseSkillShellLine(line, "$tmp"); err != nil {
						problems = append(problems, fmt.Sprintf("%s: unsupported shell in a marked example %q: %v", where, line, err))
					}
				}

				continue
			}
			for _, c := range calls {
				cmd, err := n.resolve(c.words)
				if err != nil || (!n.isRun(cmd) && !c.docker) {
					problems = append(problems, fmt.Sprintf("%s: an unmarked block calls %q: only glci run and docker lines may go without a marker", where, strings.TrimSpace(c.line)))
				}
			}
		}
	}

	entries, err := os.ReadDir(skillCasesDir)
	if err != nil {
		t.Fatal(err)
	}
	cases := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cases++
		if !named[e.Name()] {
			problems = append(problems, "testdata/skill/"+e.Name()+" is named by no marker")
		}
	}
	if blocks == 0 || marked == 0 || cases == 0 {
		t.Fatalf("the gate saw %d blocks, %d marked, %d cases: it scanned nothing", blocks, marked, cases)
	}
	if len(problems) > 0 {
		t.Errorf("%d problems with the examples:\n%s", len(problems), strings.Join(problems, "\n"))
	}
}

func TestSkillMarkerRules(t *testing.T) {
	t.Parallel()

	n := newSkillNames(t)
	tests := []struct {
		name  string
		lines []string
		want  bool
	}{
		{name: "a marked call", lines: []string{"# expect: exit 0 in testdata/skill/pipeline", "glci lint"}, want: true},
		{name: "a marker with no call", lines: []string{"# expect: exit 0 in testdata/skill/pipeline", "jq ."}, want: false},
		{name: "a run call without a marker", lines: []string{"glci run test; echo"}, want: true},
		{name: "a read call without a marker", lines: []string{"glci lint"}, want: false},
		{name: "a docker line without a marker", lines: []string{"docker run x sh -c 'a && glci check'"}, want: true},
		{name: "no glci at all", lines: []string{"grep -rn 'glci ' ."}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			b := skillBlock{info: "sh", lines: tc.lines}
			_, marked, _ := markerOf(b)
			calls := blockCalls(b)
			ok := true
			switch {
			case marked && len(calls) == 0:
				ok = false
			case !marked:
				for _, c := range calls {
					cmd, err := n.resolve(c.words)
					if err != nil || (!n.isRun(cmd) && !c.docker) {
						ok = false
					}
				}
			}
			if ok != tc.want {
				t.Errorf("block %q is accepted = %v, want %v", tc.lines, ok, tc.want)
			}
		})
	}
}

type skillToken struct {
	text string
	op   bool
}

func skillShellTokens(line, tmp string) ([]skillToken, error) {
	var out []skillToken
	var cur strings.Builder
	inWord := false
	end := func() {
		if inWord {
			out = append(out, skillToken{text: cur.String()})
			cur.Reset()
			inWord = false
		}
	}
	expand := func(rest string) (string, error) {
		if after, ok := strings.CutPrefix(rest, "$tmp"); ok && (after == "" || !strings.ContainsAny(after[:1], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_")) {
			return tmp, nil
		}

		return "", fmt.Errorf("a variable other than $tmp at %q", rest)
	}

	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == ' ' || c == '\t':
			end()
		case c == '\'':
			j := strings.IndexByte(line[i+1:], '\'')
			if j < 0 {
				return nil, fmt.Errorf("an unterminated single quote")
			}
			cur.WriteString(line[i+1 : i+1+j])
			inWord = true
			i += j + 1
		case c == '"':
			inWord = true
			for i++; ; i++ {
				if i >= len(line) {
					return nil, fmt.Errorf("an unterminated double quote")
				}
				if line[i] == '"' {
					break
				}
				switch line[i] {
				case '\\', '`':
					return nil, fmt.Errorf("%q inside double quotes", line[i])
				case '$':
					v, err := expand(line[i:])
					if err != nil {
						return nil, err
					}
					cur.WriteString(v)
					i += len("$tmp") - 1
				default:
					cur.WriteByte(line[i])
				}
			}
		case c == '$':
			v, err := expand(line[i:])
			if err != nil {
				return nil, err
			}
			cur.WriteString(v)
			inWord = true
			i += len("$tmp") - 1
		case c == '>':
			if inWord {
				return nil, fmt.Errorf("a redirect glued to the word %q", cur.String())
			}
			out = append(out, skillToken{text: ">", op: true})
		case strings.ContainsRune("\\`<&;|()*?[", rune(c)):
			return nil, fmt.Errorf("the unquoted character %q", c)
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	end()

	return out, nil
}

func parseSkillShellLine(line, tmp string) (args []string, redirect string, err error) {
	line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), `; echo "exit=$?"`))
	toks, err := skillShellTokens(line, tmp)
	if err != nil {
		return nil, "", err
	}
	if len(toks) == 0 || toks[0].op || toks[0].text != "glci" {
		return nil, "", fmt.Errorf("the line does not start with glci")
	}
	toks = toks[1:]
	for i, tok := range toks {
		if !tok.op {
			continue
		}
		if i != len(toks)-2 || toks[i+1].op {
			return nil, "", fmt.Errorf("a redirect must end the line and take one file")
		}
		redirect = toks[i+1].text
		toks = toks[:i]

		break
	}
	for _, tok := range toks {
		if tok.op {
			return nil, "", fmt.Errorf("a second redirect")
		}
		args = append(args, tok.text)
	}

	return args, redirect, nil
}

func TestSkillShellGrammar(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		line     string
		args     []string
		redirect string
		wantErr  string
	}{
		{name: "plain words and the echo suffix", line: `glci check --non-interactive; echo "exit=$?"`, args: []string{"check", "--non-interactive"}},
		{name: "single quotes are literal", line: `glci check -f 'templates/*.yml' --var 'A=$tmp'`, args: []string{"check", "-f", "templates/*.yml", "--var", "A=$tmp"}},
		{name: "double quotes expand tmp", line: `glci baseline write --to "$tmp/b.json"`, args: []string{"baseline", "write", "--to", "/t/b.json"}},
		{name: "a bare word expands tmp", line: `glci baseline write --to $tmp/b.json`, args: []string{"baseline", "write", "--to", "/t/b.json"}},
		{name: "a redirect", line: `glci dump > "$tmp/a.yml"`, args: []string{"dump"}, redirect: "/t/a.yml"},
		{name: "another variable", line: `glci dump --to $HOME`, wantErr: "variable other than $tmp"},
		{name: "a longer name starting with tmp", line: `glci dump --to $tmpx`, wantErr: "variable other than $tmp"},
		{name: "a substitution", line: `glci dump --to $(pwd)`, wantErr: "variable other than $tmp"},
		{name: "a backslash", line: `glci dump \`, wantErr: "unquoted character"},
		{name: "a bare glob", line: `glci check -f templates/*.yml`, wantErr: "unquoted character"},
		{name: "stderr redirect", line: `glci dump 2> x`, wantErr: "glued"},
		{name: "a pipe", line: `glci dump | jq .`, wantErr: "unquoted character"},
		{name: "an input redirect", line: `glci dump < x`, wantErr: "unquoted character"},
		{name: "a background ampersand", line: `glci dump &`, wantErr: "unquoted character"},
		{name: "a redirect in the middle", line: `glci dump > x --output plain`, wantErr: "must end the line"},
		{name: "not glci", line: `jq .`, wantErr: "does not start with glci"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			args, redirect, err := parseSkillShellLine(tc.line, "/t")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %v, want one holding %q", err, tc.wantErr)
				}

				return
			}
			if err != nil {
				t.Fatalf("error = %v, want none", err)
			}
			if d := cmp.Diff(tc.args, args); d != "" {
				t.Errorf("args (-want +got):\n%s", d)
			}
			if redirect != tc.redirect {
				t.Errorf("redirect = %q, want %q", redirect, tc.redirect)
			}
		})
	}
}

func TestSkillNamesNoPrivateSource(t *testing.T) {
	t.Parallel()

	forbidden := []*regexp.Regexp{regexp.MustCompile(`SPEC`), regexp.MustCompile(`ADR-`), regexp.MustCompile(`ROADMAP`)}
	for _, f := range skillFiles(t) {
		for i, line := range strings.Split(f.text, "\n") {
			for _, re := range forbidden {
				if re.MatchString(line) {
					t.Errorf("%s:%d names a private source (%s): %s", f.rel, i+1, re, strings.TrimSpace(line))
				}
			}
		}
	}
}

var formulaVersionRe = regexp.MustCompile(`(?m)^\s*version "([^"]*)"\s*$`)

func decodePluginFile(t *testing.T, name string, v any) {
	t.Helper()
	path := filepath.Join(pluginDir, name)
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	if err := json.Unmarshal(src, v); err != nil {
		t.Fatalf("%s is not valid JSON: %v", path, err)
	}
}

func TestSkillPlugin(t *testing.T) {
	t.Parallel()

	var market struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"plugins"`
	}
	var manifest struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	decodePluginFile(t, "marketplace.json", &market)
	decodePluginFile(t, "plugin.json", &manifest)

	if market.Name != "glci" {
		t.Errorf("marketplace.json name = %q, want %q: the plugin id is glci@glci", market.Name, "glci")
	}
	if len(market.Plugins) != 1 {
		t.Fatalf("marketplace.json lists %d plugins, want exactly one", len(market.Plugins))
	}
	entry := market.Plugins[0]
	if entry.Name != "glci" {
		t.Errorf("marketplace.json plugins[0].name = %q, want %q", entry.Name, "glci")
	}
	if entry.Source != "./" {
		t.Errorf("marketplace.json plugins[0].source = %q, want %q: the plugin is the repository root", entry.Source, "./")
	}
	if manifest.Name != entry.Name {
		t.Errorf("plugin.json name = %q, marketplace entry name = %q: install by name finds no plugin unless they match", manifest.Name, entry.Name)
	}

	formula, err := os.ReadFile(formulaFile)
	if err != nil {
		t.Fatalf("reading %s: %v", formulaFile, err)
	}
	versions := formulaVersionRe.FindAllStringSubmatch(string(formula), -1)
	if len(versions) != 1 {
		t.Fatalf("%s has %d version lines, want exactly one", formulaFile, len(versions))
	}
	if manifest.Version != versions[0][1] {
		t.Errorf("plugin.json version = %q, %s version = %q: the plugin ships with the release", manifest.Version, formulaFile, versions[0][1])
	}
}
