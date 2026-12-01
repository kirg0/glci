package cli_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const acceptedCommandsDoc = `# Spec

## 4 Commands

~~~
### 4.1 not a heading inside a fence
| ` + "`glci fenced`" + ` | must not be read |
~~~

### 4.1 Commands

Prose before the table.

| Command | Meaning |
|---|---|
| ` + "`glci check`" + ` | run the checks |
| ` + "`glci run [job...]`" + ` | run, see ` + "`--dry`" + ` |
| ` + "`glci diff A B`" + ` | ` + "`--baseline REF\\|PATH`" + ` against a baseline |
| ` + "`glci baseline`" + ` | ` + "`write`" + ` — record; ` + "`check`" + ` — compare |
| ` + "`glci clean`" + ` | remove logs and ` + "`state.json`" + ` |

| ` + "`glci second`" + ` | a second table is not read |

### 4.2 Flags

| Command | Meaning |
|---|---|
| ` + "`glci late`" + ` | must not be read |
`

func TestParseSpecCommandsAccepts(t *testing.T) {
	t.Parallel()

	src := fencedDoc(acceptedCommandsDoc)
	got, err := parseSpecCommands(src)
	if err != nil {
		t.Fatalf("parseSpecCommands: %v", err)
	}

	type command struct {
		Name, Args  string
		Subcommands []string
	}
	commands := make([]command, 0, len(got))
	for _, c := range got {
		commands = append(commands, command{c.Name, c.Args, c.Subcommands})
	}
	want := []command{
		{Name: "check"},
		{Name: "run", Args: "[job...]"},
		{Name: "diff", Args: "A B"},
		{Name: "baseline", Subcommands: []string{"write", "check"}},
		{Name: "clean"},
	}
	if diff := cmp.Diff(want, commands); diff != "" {
		t.Errorf("commands (-want +got):\n%s", diff)
	}

	lines := strings.Split(string(src), "\n")
	for _, c := range got {
		if c.Line < 1 || c.Line > len(lines) || !strings.Contains(lines[c.Line-1], "`glci "+c.Name) {
			t.Errorf("%s points at line %d, which does not name it", c.Name, c.Line)
		}
	}
}

func TestParseSpecCommandsRefuses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		why  string
		doc  string
		want error
	}{
		{
			name: "no section",
			why:  "a renamed §4.1 heading must stop the gate, not leave the command side empty",
			doc:  "### 4.2 Flags\n",
			want: errSpecNoSection,
		},
		{
			name: "section twice",
			why:  "two §4.1 headings leave the source of truth ambiguous",
			doc: "### 4.1 Commands\n| A | B |\n|---|---|\n| `glci lint` | x |\n" +
				"### 4.1 Commands again\n| A | B |\n|---|---|\n| `glci dump` | x |\n",
			want: errSpecSectionTwice,
		},
		{
			name: "table past the section boundary",
			why:  "the table of the next section is not §4.1's table",
			doc:  "### 4.1 Commands\nprose only\n### 4.2 Next\n| A | B |\n|---|---|\n| `glci lint` | x |\n",
			want: errSpecNoTable,
		},
		{
			name: "table without a header rule",
			why:  "without the rule the first command row would be taken for the header and lost",
			doc:  "### 4.1 Commands\n| `glci lint` | x |\n| `glci dump` | x |\n",
			want: errSpecNoTable,
		},
		{
			name: "command cell without backticks",
			why:  "a row the parser cannot read is a command it would lose",
			doc:  "### 4.1 Commands\n| A | B |\n|---|---|\n| glci lint | x |\n",
			want: errSpecBadRow,
		},
		{
			name: "upper-case command name",
			why:  "an upper-case name is not a cobra command name and must not be dropped silently",
			doc:  "### 4.1 Commands\n| A | B |\n|---|---|\n| `glci Lint` | x |\n",
			want: errSpecBadRow,
		},
		{
			name: "row without the closing pipe",
			why:  "a broken row is a spec error, not a row to skip",
			doc:  "### 4.1 Commands\n| A | B |\n|---|---|\n| `glci lint` | x\n",
			want: errSpecBadRow,
		},
		{
			name: "command twice",
			why:  "one command listed twice is a spec error, not a collapse",
			doc:  "### 4.1 Commands\n| A | B |\n|---|---|\n| `glci lint` | x |\n| `glci lint` | y |\n",
			want: errSpecDuplicateCommand,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseSpecCommands([]byte(tc.doc))
			if !errors.Is(err, tc.want) {
				t.Errorf("why: %s\nparseSpecCommands error = %v, want %v (result %+v)", tc.why, err, tc.want, got)
			}
		})
	}
}
