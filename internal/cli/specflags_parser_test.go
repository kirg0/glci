package cli_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func fencedDoc(doc string) []byte {
	return []byte(strings.ReplaceAll(doc, "~~~", "```"))
}

const acceptedSpecDoc = `# Spec

## 4 Commands

~~~yaml
### 4.2 not a heading inside a fence
~~~

### 4.2 Flags

~~~
Input
-f, --file PATH            path
    --input KEY=VAL        value
    --input KEY:json=VAL   same, parsed as JSON
    --workspace isolated|shared   isolation, unlike --no-git

Output
    --password-command CMD command
    --no-color / NO_COLOR  no colour
~~~

#### 4.2.1 Subcommand flags

~~~
glci clean       --all                   wipe
glci baseline    write --to PATH         write
                 check --from PATH       check
glci includes    pin URL FILE / refresh [URL]
glci secrets     set --from-file PATH    read
                 export --format dotenv|json
glci graph       --format dot|mermaid    format, see --output
~~~

### 4.3 Next

~~~
glci late        --zzz-late              must not be read
~~~
`

func TestParseSpecFlagsAccepts(t *testing.T) {
	t.Parallel()

	src := fencedDoc(acceptedSpecDoc)
	got, err := parseSpecFlags(src)
	if err != nil {
		t.Fatalf("parseSpecFlags: %v", err)
	}

	type flag struct{ Name, Shorthand string }
	globals := make([]flag, 0, len(got.Global))
	for _, f := range got.Global {
		globals = append(globals, flag{f.Name, f.Shorthand})
	}
	wantGlobals := []flag{
		{"file", "f"},
		{"input", ""},
		{"workspace", ""},
		{"password-command", ""},
		{"no-color", ""},
	}
	if diff := cmp.Diff(wantGlobals, globals); diff != "" {
		t.Errorf("global flags (-want +got):\n%s", diff)
	}

	subs := map[string][]string{}
	for path, flags := range got.Subcommand {
		for _, f := range flags {
			subs[path] = append(subs[path], f.Name)
			if f.Shorthand != "" {
				t.Errorf("%s --%s got shorthand %q; the subcommand block has none", path, f.Name, f.Shorthand)
			}
		}
	}
	wantSubs := map[string][]string{
		"clean":          {"all"},
		"baseline write": {"to"},
		"baseline check": {"from"},
		"secrets set":    {"from-file"},
		"secrets export": {"format"},
		"graph":          {"format"},
	}
	if diff := cmp.Diff(wantSubs, subs); diff != "" {
		t.Errorf("subcommand flags (-want +got):\n%s", diff)
	}

	lines := strings.Split(string(src), "\n")
	check := func(where string, f specFlag) {
		if f.Line < 1 || f.Line > len(lines) {
			t.Errorf("%s --%s points at line %d, outside the document", where, f.Name, f.Line)

			return
		}
		if !strings.Contains(lines[f.Line-1], "--"+f.Name+" ") {
			t.Errorf("%s --%s points at line %d %q, which does not name it", where, f.Name, f.Line, lines[f.Line-1])
		}
	}
	for _, f := range got.Global {
		check("global", f)
	}
	for path, flags := range got.Subcommand {
		for _, f := range flags {
			check(path, f)
		}
	}

	again, err := parseSpecFlags(src)
	if err != nil {
		t.Fatalf("second parseSpecFlags: %v", err)
	}
	if diff := cmp.Diff(got, again); diff != "" {
		t.Errorf("two parses of one document differ (-first +second):\n%s", diff)
	}
}

func TestParseSpecFlagsRefuses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		why  string
		doc  string
		want error
	}{
		{
			name: "no subcommand section",
			why:  "a renamed §4.2.1 heading must stop the gate, not leave the subcommand side empty",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
~~~
`,
			want: errSpecNoSection,
		},
		{
			name: "global section twice",
			why:  "two §4.2 headings leave the source of truth ambiguous",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
~~~
### 4.2 Flags again
~~~
-C, --cwd DIR  root
~~~
#### 4.2.1 Subcommand flags
~~~
glci clean  --all  wipe
~~~
`,
			want: errSpecSectionTwice,
		},
		{
			name: "fence past the section boundary",
			why:  "the block of the next section at the same level is not §4.2.1's block",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
~~~
#### 4.2.1 Subcommand flags
prose only
### 4.3 Next
~~~
glci clean  --all  wipe
~~~
`,
			want: errSpecNoFence,
		},
		{
			name: "group heading names a flag",
			why:  "a line without a leading dash that mentions -- is a flag the parser would lose",
			doc: `### 4.2 Flags
~~~
Input --file
-f, --file PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci clean  --all  wipe
~~~
`,
			want: errSpecBadLine,
		},
		{
			name: "global flag in an unread shape",
			why:  "an upper-case flag name is not a pflag name and must not be dropped silently",
			doc: `### 4.2 Flags
~~~
    --File PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci clean  --all  wipe
~~~
`,
			want: errSpecBadLine,
		},
		{
			name: "two global flags joined by a comma",
			why:  "--b on the line of --a would be lost to the first match",
			doc: `### 4.2 Flags
~~~
    --a, --b PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci clean  --all  wipe
~~~
`,
			want: errSpecBadLine,
		},
		{
			name: "shorthand flag with an alias",
			why:  "--files after --file would be lost to the first match",
			doc: `### 4.2 Flags
~~~
-f, --file, --files PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci clean  --all  wipe
~~~
`,
			want: errSpecBadLine,
		},
		{
			name: "second global flag inside the argument",
			why:  "--b before the description is a second flag on one line, not text",
			doc: `### 4.2 Flags
~~~
    --a PATH --b N  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci clean  --all  wipe
~~~
`,
			want: errSpecBadLine,
		},
		{
			name: "global flag twice with different shorthands",
			why:  "--input is collapsed because both lines agree; disagreeing lines are a spec error",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
-g, --file PATH  path again
~~~
#### 4.2.1 Subcommand flags
~~~
glci clean  --all  wipe
~~~
`,
			want: errSpecDuplicateFlag,
		},
		{
			name: "continuation line first",
			why:  "a continuation inherits the command of the line above; with none above it has no command",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
                 check --from PATH  check
glci clean  --all  wipe
~~~
`,
			want: errSpecOrphanLine,
		},
		{
			name: "flag-less subcommand line mentions a flag",
			why:  "a flag past the positional words of a line is one the parser would lose",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci includes    pin URL --force
~~~
`,
			want: errSpecBadLine,
		},
		{
			name: "subcommand flag in an unread shape",
			why:  "an upper-case flag token is not a pflag name",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci graph       --Format dot  format
~~~
`,
			want: errSpecBadLine,
		},
		{
			name: "second subcommand flag inside the argument",
			why:  "--b after the argument of --a would be lost to the first flag token",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci clean       --a PATH --b N  wipe
~~~
`,
			want: errSpecBadLine,
		},
		{
			name: "subcommand flag twice",
			why:  "one command listing one flag twice is a spec error, not a collapse",
			doc: `### 4.2 Flags
~~~
-f, --file PATH  path
~~~
#### 4.2.1 Subcommand flags
~~~
glci graph       --format dot  format
glci graph       --format mermaid  format
~~~
`,
			want: errSpecDuplicateFlag,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseSpecFlags(fencedDoc(tc.doc))
			if !errors.Is(err, tc.want) {
				t.Errorf("why: %s\nparseSpecFlags error = %v, want %v (result %+v)", tc.why, err, tc.want, got)
			}
		})
	}
}
