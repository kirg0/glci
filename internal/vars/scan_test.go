package vars_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const scanCasesFile = "../../testdata/vars/scan.yaml"

const scanFieldsFile = "../../testdata/vars/scan_pipeline/fields.yml"

var requiredForms = []string{
	"plain", "positional", "positional_literal", "special", "pid", "substitution",
	"backslash", "single_quote", "brace_malformed", "percent", "length", "runner", "gitlab", "heredoc",
}

var shellOperators = map[string]bool{
	":-": true, "-": true, ":=": true, "=": true,
	":+": false, "+": false, ":?": false, "?": false,
	"#": false, "##": false, "%": false, "%%": false,
	"/": false, "//": false, "^": false, "^^": false,
	",": false, ",,": false, ":": false,
}

var validName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type scanTable struct {
	Cases    []scanRow     `yaml:"cases"`
	Declared []declaredRow `yaml:"declared"`
}

type scanRow struct {
	Name  string       `yaml:"name"`
	Form  string       `yaml:"form"`
	Side  string       `yaml:"side"`
	Value string       `yaml:"value"`
	Uses  []scanUseRow `yaml:"uses"`
	None  bool         `yaml:"none"`
}

type scanUseRow struct {
	Name    string `yaml:"name"`
	Text    string `yaml:"text"`
	Start   int    `yaml:"start"`
	Default bool   `yaml:"default"`
}

type declaredRow struct {
	Name  string   `yaml:"name"`
	Lines []string `yaml:"lines"`
	Want  []string `yaml:"want"`
}

type textUse struct {
	Name       string
	Start, End int
	HasDefault bool
}

type fieldUse struct {
	Name       string
	Field      string
	HasDefault bool
}

var sidesByName = map[string]vars.Side{
	"shell":  vars.SideShell,
	"runner": vars.SideRunner,
	"gitlab": vars.SideGitLab,
}

func loadScanTable(tb testing.TB) scanTable {
	tb.Helper()
	src, err := os.ReadFile(scanCasesFile)
	if err != nil {
		tb.Fatalf("read %s: %v", scanCasesFile, err)
	}
	var table scanTable
	dec, err := yamlutil.Decode(scanCasesFile, src, &table)
	if err != nil {
		tb.Fatalf("decode %s: %v", scanCasesFile, err)
	}
	for _, u := range dec.Unknown {
		tb.Errorf("%s: %s", scanCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 || len(table.Declared) == 0 {
		tb.Fatalf("%s holds %d scan rows and %d declared rows; both must be non-empty",
			scanCasesFile, len(table.Cases), len(table.Declared))
	}
	seen := map[string]bool{}
	for _, row := range table.Cases {
		if seen[row.Name] {
			tb.Errorf("%s: row %q appears twice", scanCasesFile, row.Name)
		}
		seen[row.Name] = true
		if _, ok := sidesByName[row.Side]; !ok {
			tb.Errorf("%s: row %q: unknown side %q", scanCasesFile, row.Name, row.Side)
		}
		if row.None == (len(row.Uses) > 0) {
			tb.Errorf("%s: row %q states %s; a row states exactly one of uses and none: true",
				scanCasesFile, row.Name, map[bool]string{true: "both", false: "neither"}[row.None])
		}
		for _, u := range row.Uses {
			if end := u.Start + len(u.Text); u.Start < 0 || end > len(row.Value) || row.Value[u.Start:end] != u.Text {
				tb.Errorf("%s: row %q: use %s says value[%d:%d] is %q; the value is %q",
					scanCasesFile, row.Name, u.Name, u.Start, u.Start+len(u.Text), u.Text, row.Value)
			}
		}
	}
	seenDecl := map[string]bool{}
	for _, row := range table.Declared {
		if seenDecl[row.Name] {
			tb.Errorf("%s: declared row %q appears twice", scanCasesFile, row.Name)
		}
		seenDecl[row.Name] = true
	}

	return table
}

func (r scanRow) want() []textUse {
	out := make([]textUse, 0, len(r.Uses))
	for _, u := range r.Uses {
		out = append(out, textUse{Name: u.Name, Start: u.Start, End: u.Start + len(u.Text), HasDefault: u.Default})
	}

	return out
}

func textUses(uses []vars.Use) []textUse {
	out := make([]textUse, 0, len(uses))
	for _, u := range uses {
		out = append(out, textUse{Name: u.Name, Start: u.Start, End: u.End, HasDefault: u.HasDefault})
	}

	return out
}

func fieldUses(uses []vars.Use) []fieldUse {
	out := make([]fieldUse, 0, len(uses))
	for _, u := range uses {
		out = append(out, fieldUse{Name: u.Name, Field: u.Field, HasDefault: u.HasDefault})
	}

	return out
}

func TestScanTableCoversEveryForm(t *testing.T) {
	t.Parallel()
	table := loadScanTable(t)

	type cover struct{ none, some int }
	byForm := map[string]*cover{}
	for _, row := range table.Cases {
		c := byForm[row.Form]
		if c == nil {
			c = &cover{}
			byForm[row.Form] = c
		}
		if row.None {
			c.none++
		} else {
			c.some++
		}
		if op, ok := strings.CutPrefix(row.Form, "op:"); ok {
			wantDefault, known := shellOperators[op]
			if !known {
				t.Errorf("row %q: operator %q is not one of ADR-0188 D2", row.Name, op)
				continue
			}
			if len(row.Uses) == 0 || row.Uses[0].Default != wantDefault {
				t.Errorf("row %q: the first use of ${V%sword} must have default: %v (ADR-0188 D2)", row.Name, op, wantDefault)
			}
		}
	}
	missing := 0
	for _, f := range requiredForms {
		c := byForm[f]
		switch {
		case c == nil:
			t.Errorf("form %q has no row in %s", f, scanCasesFile)
			missing++
		case c.none == 0:
			t.Errorf("form %q has no row that finds no use", f)
			missing++
		case c.some == 0:
			t.Errorf("form %q has no row that finds a use", f)
			missing++
		}
	}
	ops := 0
	for op := range shellOperators {
		if byForm["op:"+op] == nil {
			t.Errorf("operator %q of ADR-0188 D2 has no row op:%s in %s", op, op, scanCasesFile)
			continue
		}
		ops++
	}
	t.Logf("%d scan rows, %d declared rows; %d/%d forms covered both ways, %d/%d operators",
		len(table.Cases), len(table.Declared), len(requiredForms)-missing, len(requiredForms), ops, len(shellOperators))
}

func TestScanText(t *testing.T) {
	t.Parallel()
	table := loadScanTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			side := sidesByName[row.Side]
			got := vars.ScanText(row.Value, side)
			if diff := cmp.Diff(row.want(), textUses(got), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("ScanText(%q, %s) (-want +got):\n%s", row.Value, side, diff)
			}
			for _, u := range got {
				if u.Field != "" || !u.Pos.IsZero() {
					t.Errorf("ScanText(%q, %s): use %s carries Field %q, Pos %v; ScanText has no field",
						row.Value, side, u.Name, u.Field, u.Pos)
				}
			}
		})
	}
}

func TestScanTextOnTheGitLabSideIsRefs(t *testing.T) {
	t.Parallel()
	table := loadScanTable(t)
	extra := []string{"$A-${B}-%C%-$$D", "%%A% $$ %B", "${A:-x} $1 $@"}
	values := make([]string, 0, len(table.Cases)+len(extra))
	for _, row := range table.Cases {
		values = append(values, row.Value)
	}
	values = append(values, extra...)
	for _, v := range values {
		var want []textUse
		for _, r := range vars.Refs(v, vars.SideGitLab) {
			want = append(want, textUse{Name: r.Name, Start: r.Start, End: r.End})
		}
		if diff := cmp.Diff(want, textUses(vars.ScanText(v, vars.SideGitLab)), cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("ScanText(%q, gitlab) is not Refs(%q, gitlab) (-Refs +ScanText):\n%s", v, v, diff)
		}
	}
}

func TestShellDeclared(t *testing.T) {
	t.Parallel()
	table := loadScanTable(t)
	for _, row := range table.Declared {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			got := vars.ShellDeclared(row.Lines)
			if diff := cmp.Diff(row.Want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("ShellDeclared(%q) (-want +got):\n%s", row.Lines, diff)
			}
		})
	}
}

func TestSideShellIsASideOfItsOwn(t *testing.T) {
	t.Parallel()
	shell := vars.SideShell.String()
	if shell == "" || shell == vars.Side(0).String() {
		t.Errorf("SideShell is named %q, the name of no side", shell)
	}
	for _, sd := range []vars.Side{vars.SideGitLab, vars.SidePattern, vars.SideInclude, vars.SideRunner} {
		if sd == vars.SideShell {
			t.Errorf("SideShell == side %s", sd)
		}
		if sd.String() == shell {
			t.Errorf("SideShell and side %d are both named %q", sd, shell)
		}
	}
}

func FuzzScanText(f *testing.F) {
	table := loadScanTable(f)
	for _, row := range table.Cases {
		f.Add(row.Value)
	}
	for _, s := range []string{"", "$", "${", "${#", "${A:-${B", "$((", "'", "\"", "\\", "%", "%%A%", "$$$$", "${A:-'}'}"} {
		f.Add(s)
	}
	for _, p := range pathologicalInputs() {
		f.Add(p.build(64))
	}
	f.Fuzz(func(t *testing.T, value string) {
		for name, side := range sidesByName {
			uses := vars.ScanText(value, side)
			last := -1
			for _, u := range uses {
				if u.Start < 0 || u.Start >= u.End || u.End > len(value) {
					t.Fatalf("%s: ScanText(%q): use %q has span [%d:%d] outside the value of length %d",
						name, value, u.Name, u.Start, u.End, len(value))
				}
				sigil := value[u.Start]
				if sigil != '$' && (sigil != '%' || side != vars.SideGitLab) {
					t.Errorf("%s: ScanText(%q): span [%d:%d] %q does not start at a sigil of the side",
						name, value, u.Start, u.End, value[u.Start:u.End])
				}
				if !validName.MatchString(u.Name) {
					t.Errorf("%s: ScanText(%q): name %q is not a variable name", name, value, u.Name)
				}
				if !strings.Contains(value[u.Start:u.End], u.Name) {
					t.Errorf("%s: ScanText(%q): name %q is not inside its span %q", name, value, u.Name, value[u.Start:u.End])
				}
				if u.Start < last {
					t.Errorf("%s: ScanText(%q): use %q at %d comes after one at %d", name, value, u.Name, u.Start, last)
				}
				last = u.Start
				if u.HasDefault && side != vars.SideShell {
					t.Errorf("%s: ScanText(%q): use %q has a default; only a shell operator supplies one", name, value, u.Name)
				}
				if u.Field != "" || !u.Pos.IsZero() {
					t.Errorf("%s: ScanText(%q): use %q carries Field %q, Pos %v", name, value, u.Name, u.Field, u.Pos)
				}
			}
		}
	})
}

func FuzzShellDeclared(f *testing.F) {
	table := loadScanTable(f)
	for _, row := range table.Declared {
		f.Add(strings.Join(row.Lines, "\n"))
	}
	f.Fuzz(func(t *testing.T, script string) {
		lines := strings.Split(script, "\n")
		seen := map[string]bool{}
		for _, name := range vars.ShellDeclared(lines) {
			if !validName.MatchString(name) {
				t.Errorf("ShellDeclared(%q): %q is not a variable name", lines, name)
			}
			if seen[name] {
				t.Errorf("ShellDeclared(%q): %q answered twice", lines, name)
			}
			seen[name] = true
		}
	})
}

type typedMarkScan struct{ calls int }

func (m *typedMarkScan) AfterPhase(id resolve.PhaseID, _ *resolve.State) {
	if id == resolve.PhaseTyped {
		m.calls++
	}
}

func typedPipeline(t *testing.T, src string) *model.Pipeline {
	t.Helper()
	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   ".gitlab-ci.yml",
		Source: []byte(src),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	mark := &typedMarkScan{}
	p, err := resolve.NewPipeline(resolve.PipelineOptions{
		Phases: []resolve.Phase{
			resolve.NewParsePhase(),
			resolve.NewAnchorsPhase(),
			resolve.NewIncludePhase(nil, nil, resolve.IncludeVariables{}),
			resolve.NewExtendsPhase(),
			resolve.NewReferencePhase(),
			resolve.NewDefaultsPhase(),
			resolve.NewGlobalsPhase(),
			resolve.NewTypedPhase(resolve.TypedPhaseOptions{}),
		},
		Hooks: []resolve.Hook{mark},
	})
	if err != nil {
		t.Fatalf("assemble phases 1 to 8: %v", err)
	}
	p.Run(context.Background(), st)
	if mark.calls != 1 || st.Typed == nil {
		t.Fatalf("phase 8 ran %d times and typed %v; the input stops before it: %v", mark.calls, st.Typed, st.Diag)
	}
	if !st.Diag.IsEmpty() {
		t.Fatalf("phases 1 to 8 reported errors on the input; the test is about the scan: %v", st.Diag)
	}

	return st.Typed
}

func TestScanShellScope(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string
		want []fieldUse
	}{
		{
			name: "declared_in_script_used_in_script",
			src:  "j:\n  script:\n    - export X=1\n    - echo $X\n",
		},
		{
			name: "declared_in_before_script_used_in_script",
			src:  "j:\n  before_script:\n    - export X=1\n  script:\n    - echo $X\n",
		},
		{
			name: "declared_after_the_use",
			src:  "j:\n  script:\n    - echo $X\n    - X=1\n",
		},
		{
			name: "declared_in_script_used_in_after_script",
			src:  "j:\n  script:\n    - export X=1\n  after_script:\n    - echo $X\n",
			want: []fieldUse{{Name: "X", Field: "jobs:j:after_script"}},
		},
		{
			name: "declared_in_after_script_used_in_script",
			src:  "j:\n  script:\n    - echo $X\n  after_script:\n    - export X=1\n",
			want: []fieldUse{{Name: "X", Field: "jobs:j:script"}},
		},
		{
			name: "declared_in_after_script_used_in_after_script",
			src:  "j:\n  script:\n    - echo ok\n  after_script:\n    - X=1\n    - echo $X\n",
		},
		{
			name: "declared_in_another_job",
			src:  "a:\n  script:\n    - export X=1\nb:\n  script:\n    - echo $X\n",
			want: []fieldUse{{Name: "X", Field: "jobs:b:script"}},
		},
		{
			name: "declared_in_script_used_in_artifacts_name",
			src:  "j:\n  script:\n    - export X=1\n  artifacts:\n    name: $X\n    paths: [out]\n",
			want: []fieldUse{{Name: "X", Field: "jobs:j:artifacts:name"}},
		},
		{
			name: "declared_in_script_used_in_variables",
			src:  "j:\n  variables:\n    V: $X\n  script:\n    - export X=1\n",
			want: []fieldUse{{Name: "X", Field: "jobs:j:variables:V"}},
		},
		{
			name: "declared_by_the_default_before_script",
			src:  "default:\n  before_script:\n    - export X=1\nj:\n  script:\n    - echo $X\n",
		},
		{
			name: "declared_in_a_heredoc_and_sourced",
			src:  "j:\n  script:\n    - |\n      cat > x.env <<EOF\n      TOKEN=zzz\n      EOF\n      source x.env\n      echo $TOKEN\n",
		},
		{
			name: "declared_in_a_quoted_heredoc_and_sourced",
			src:  "j:\n  script:\n    - |\n      cat > x.env <<'EOF'\n      TOKEN=zzz\n      EOF\n      . ./x.env\n    - echo $TOKEN\n",
		},
		{
			name: "declared_after_a_heredoc_with_an_apostrophe",
			src:  "j:\n  script:\n    - |\n      cat <<EOF\n      it's\n      EOF\n      X=1\n      echo $X\n",
		},
		{
			name: "heredoc_over_several_script_entries_is_none",
			src:  "j:\n  script:\n    - cat <<'EOF'\n    - echo $X\n    - EOF\n",
			want: []fieldUse{{Name: "X", Field: "jobs:j:script"}},
		},
		{
			name: "export_without_assignment_declares_nothing",
			src:  "j:\n  script:\n    - export X\n    - echo $X\n",
			want: []fieldUse{{Name: "X", Field: "jobs:j:script"}},
		},
		{
			name: "use_with_a_default_is_a_use",
			src:  "j:\n  script:\n    - echo ${X:-d}\n",
			want: []fieldUse{{Name: "X", Field: "jobs:j:script", HasDefault: true}},
		},
		{
			name: "script_is_read_by_the_shell",
			src:  "j:\n  script:\n    - \"echo $1 $@ $$X '$A' \\\\$B %C%\"\n",
		},
		{
			name: "variables_are_read_by_gitlab_first",
			src:  "j:\n  variables:\n    V: \"%P%\"\n  script:\n    - echo ok\n",
			want: []fieldUse{{Name: "P", Field: "jobs:j:variables:V"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := vars.Scan(typedPipeline(t, tt.src), vars.ScanOptions{})
			if diff := cmp.Diff(tt.want, fieldUses(got), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("Scan of\n%s(-want +got):\n%s", tt.src, diff)
			}
		})
	}
}

type fakeIfNames struct {
	mu    sync.Mutex
	refs  map[string][]vars.Ref
	fail  map[string]bool
	asked []string
}

func (f *fakeIfNames) IfNames(expr string) ([]vars.Ref, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, expr)
	if f.fail[expr] {
		return nil, errors.New("fake: unparsable")
	}

	return f.refs[expr], nil
}

func TestScanRulesIfThroughIfNames(t *testing.T) {
	t.Parallel()
	const (
		good   = `$REAL == "x"`
		broken = `$BROKEN == "y"`
	)
	const src = "j:\n  script:\n    - echo $S\n  rules:\n    - if: '" + broken + "'\n    - if: '" + good + "'\n"
	pipe := typedPipeline(t, src)

	t.Run("no_IfNames", func(t *testing.T) {
		t.Parallel()
		want := []fieldUse{{Name: "S", Field: "jobs:j:script"}}
		if diff := cmp.Diff(want, fieldUses(vars.Scan(pipe, vars.ScanOptions{}))); diff != "" {
			t.Errorf("Scan without IfNames (-want +got):\n%s", diff)
		}
	})
	t.Run("fake_IfNames", func(t *testing.T) {
		t.Parallel()
		fake := &fakeIfNames{
			refs: map[string][]vars.Ref{good: {{Name: "FAKE", Start: 3, End: 8}}},
			fail: map[string]bool{broken: true},
		}
		got := fieldUses(vars.Scan(pipe, vars.ScanOptions{IfNames: fake.IfNames}))
		want := []fieldUse{
			{Name: "FAKE", Field: "jobs:j:rules:if"},
			{Name: "S", Field: "jobs:j:script"},
		}
		byName := cmpopts.SortSlices(func(a, b fieldUse) bool { return a.Name < b.Name })
		if diff := cmp.Diff(want, got, byName); diff != "" {
			t.Errorf("Scan with a fake IfNames (-want +got):\n%s", diff)
		}
		fake.mu.Lock()
		asked := slices.Clone(fake.asked)
		fake.mu.Unlock()
		slices.Sort(asked)
		if diff := cmp.Diff([]string{broken, good}, asked); diff != "" {
			t.Errorf("IfNames was asked (-want +got):\n%s", diff)
		}
	})
}

func lexedRefs(expr string) ([]vars.Ref, error) {
	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	tokens, err := rules.Lex(expr, target)
	if err != nil {
		return nil, err
	}
	var out []vars.Ref
	for _, tok := range tokens {
		if tok.Kind == rules.KindVariable {
			out = append(out, vars.Ref{Name: tok.Value, Text: tok.Text, Start: tok.Offset, End: tok.Offset + len(tok.Text)})
		}
	}

	return out, nil
}

func TestScanPlacesConditionsAndTheWorkflowName(t *testing.T) {
	t.Parallel()
	const src = `workflow:
  auto_cancel:
    on_new_commit: none
  name: run $W
  rules:
    - when: always
      if: $X == "$X" || $X
build:
  script: make
  rules:
    - when: manual
      allow_failure: true
      if: '"$A" == $A'
    - if: $B
`
	type placed struct {
		Name       string
		Field      string
		Line, Col  int
		Start, End int
	}
	want := []placed{
		{Name: "W", Field: "workflow:name", Line: 4, Col: 3, Start: 4, End: 6},
		{Name: "X", Field: "workflow:rules:if", Line: 7, Col: 7, Start: 0, End: 2},
		{Name: "X", Field: "workflow:rules:if", Line: 7, Col: 7, Start: 14, End: 16},
		{Name: "A", Field: "jobs:build:rules:if", Line: 13, Col: 7, Start: 8, End: 10},
		{Name: "B", Field: "jobs:build:rules:if", Line: 14, Col: 7, Start: 0, End: 2},
	}
	var got []placed
	for _, u := range vars.Scan(typedPipeline(t, src), vars.ScanOptions{IfNames: lexedRefs}) {
		got = append(got, placed{Name: u.Name, Field: u.Field, Line: u.Pos.Line, Col: u.Pos.Col, Start: u.Start, End: u.End})
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Scan of\n%s(-want +got):\n%s", src, diff)
	}
}

func TestScanReadsAnInheritedGlobalOnce(t *testing.T) {
	t.Parallel()
	const src = `variables:
  A: $G
  B: $H
plain:
  script: make
own:
  variables:
    C: $J
  script: make
overrides:
  variables:
    A: $K
  script: make
same_text:
  variables:
    A: $G
  script: make
`
	want := []fieldUse{
		{Name: "G", Field: "variables:A"},
		{Name: "H", Field: "variables:B"},
		{Name: "J", Field: "jobs:own:variables:C"},
		{Name: "K", Field: "jobs:overrides:variables:A"},
		{Name: "G", Field: "jobs:same_text:variables:A"},
	}
	if diff := cmp.Diff(want, fieldUses(vars.Scan(typedPipeline(t, src), vars.ScanOptions{}))); diff != "" {
		t.Errorf("Scan of\n%s(-want +got):\n%s", src, diff)
	}
}

func TestScanOrderIsDeterministic(t *testing.T) {
	t.Parallel()
	const src = "zeta:\n  script:\n    - echo $A $B $A\nalpha:\n  script:\n    - echo $C\nmid:\n  script:\n    - echo $D\n"
	pipe := typedPipeline(t, src)

	first := vars.Scan(pipe, vars.ScanOptions{})

	jobAt := map[string]int{}
	for i, name := range pipe.Order {
		jobAt[name] = i
	}
	last := -1
	var zeta []textUse
	for _, u := range first {
		rest, ok := strings.CutPrefix(u.Field, "jobs:")
		if !ok {
			t.Fatalf("use %s has field %q, want jobs:<job>:script", u.Name, u.Field)
		}
		job, _, _ := strings.Cut(rest, ":")
		at, ok := jobAt[job]
		if !ok {
			t.Fatalf("use %s names job %q, which is not in the model's order %v", u.Name, job, pipe.Order)
		}
		if at < last {
			t.Errorf("use %s of job %q comes after a use of a later job; model order %v", u.Name, job, pipe.Order)
		}
		last = at
		if job == "zeta" {
			zeta = append(zeta, textUse{Name: u.Name, Start: u.Start, End: u.End})
		}
	}
	wantZeta := []textUse{{Name: "A", Start: 5, End: 7}, {Name: "B", Start: 8, End: 10}, {Name: "A", Start: 11, End: 13}}
	if diff := cmp.Diff(wantZeta, zeta); diff != "" {
		t.Errorf("uses of zeta's script (-want +got):\n%s", diff)
	}

	const runs = 8
	results := make([][]vars.Use, runs)
	var wg sync.WaitGroup
	for i := range runs {
		wg.Go(func() {
			results[i] = vars.Scan(pipe, vars.ScanOptions{})
		})
	}
	wg.Wait()
	for i, r := range results {
		if diff := cmp.Diff(first, r); diff != "" {
			t.Errorf("concurrent scan %d differs from the first (-first +this):\n%s", i, diff)
		}
	}
}

func TestScanReadsWhatTheCorpusScannerReads(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile(scanFieldsFile)
	if err != nil {
		t.Fatalf("read %s: %v", scanFieldsFile, err)
	}
	res, errList := yamlutil.Parse(scanFieldsFile, src)
	if res == nil || !errList.IsEmpty() {
		t.Fatalf("parse %s: %v", scanFieldsFile, errList)
	}
	raw := map[string]bool{}
	var walk func(n yamlutil.Node)
	walk = func(n yamlutil.Node) {
		if n == nil {
			return
		}
		if items, ok := yamlutil.Sequence(n); ok {
			for _, item := range items {
				walk(item)
			}
			return
		}
		if entries, ok := yamlutil.Mapping(scanFieldsFile, n); ok {
			for _, e := range entries {
				walk(e.Value)
			}
			return
		}
		if text, ok := yamlutil.Scalar(n); ok {
			for _, side := range []vars.Side{vars.SideGitLab, vars.SideRunner} {
				for _, r := range vars.Refs(text, side) {
					raw[r.Name] = true
				}
			}
		}
	}
	walk(res.Body)

	ifNames := func(expr string) ([]vars.Ref, error) {
		return vars.Refs(expr, vars.SideGitLab), nil
	}
	scanned := map[string]bool{}
	for _, u := range vars.Scan(typedPipeline(t, string(src)), vars.ScanOptions{IfNames: ifNames}) {
		scanned[u.Name] = true
		if u.Field == "" {
			t.Errorf("Scan: use %s has no field", u.Name)
		}
	}

	var missing, extra []string
	for name := range raw {
		if !scanned[name] {
			missing = append(missing, name)
		}
	}
	for name := range scanned {
		if !raw[name] {
			extra = append(extra, name)
		}
	}
	slices.Sort(missing)
	slices.Sort(extra)
	t.Logf("%d names in the raw file, %d found by Scan, %d missing, %d extra",
		len(raw), len(scanned), len(missing), len(extra))
	if len(missing) != 0 {
		t.Errorf("Scan does not read the fields holding %v (%s)", missing, scanFieldsFile)
	}
	if len(extra) != 0 {
		t.Errorf("Scan finds %v, which no scalar of %s holds", extra, scanFieldsFile)
	}
}

type pathological struct {
	name           string
	prefix, suffix string
}

func (p pathological) build(n int) string {
	return strings.Repeat(p.prefix, n) + strings.Repeat(p.suffix, n)
}

func pathologicalInputs() []pathological {
	return []pathological{
		{name: "unclosed_brace", prefix: "${a"},
		{name: "unclosed_operator", prefix: "${a:-"},
		{name: "unclosed_operator_in_double_quotes", prefix: `"${a:-`},
		{name: "nested_operators", prefix: "${a:-", suffix: "}"},
		{name: "unclosed_command_substitution", prefix: "$("},
	}
}

var timedPad = strings.Repeat(" ", 256)

func (p pathological) buildTimed(n int) string {
	return strings.Repeat(p.prefix+timedPad, n) + strings.Repeat(p.suffix, n) + " $B"
}

func perCall(value string) time.Duration {
	const window = 2 * time.Millisecond
	calls := 0
	start := time.Now()
	for {
		vars.ScanText(value, vars.SideShell)
		calls++
		if el := time.Since(start); el >= window {
			return el / time.Duration(calls)
		}
	}
}

func minPerCall(small, large string, samples int) (time.Duration, time.Duration) {
	ts, tl := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
	for range samples {
		ts = min(ts, perCall(small))
		tl = min(tl, perCall(large))
	}
	return ts, tl
}

// Not parallel: a timing ratio needs the package's parallel tests idle
func TestScanTextIsLinearOnPathologicalInput(t *testing.T) {
	const (
		shallow  = 4
		deep     = 64
		samples  = 7
		attempts = 5
		bound    = 2.0
	)
	wantB := func(t *testing.T, value string) {
		t.Helper()
		uses := vars.ScanText(value, vars.SideShell)
		if len(uses) == 0 || uses[len(uses)-1].Name != "B" || uses[len(uses)-1].End != len(value) {
			t.Fatalf("ScanText stops before the end of a %d-byte timing input: uses %v; "+
				"the timing would measure the nesting ceiling, not the scan", len(value), textUses(uses))
		}
	}
	for _, p := range pathologicalInputs() {
		t.Run(p.name, func(t *testing.T) {
			small, large := p.buildTimed(shallow), p.buildTimed(deep)
			wantB(t, small)
			wantB(t, large)
			// Other test binaries share the CPU; a quadratic scan stays near 16 on every attempt, noise does not
			var ts, tl time.Duration
			ratio := math.Inf(1)
			for range attempts {
				s, l := minPerCall(small, large, samples)
				if r := (float64(l) / float64(len(large))) / (float64(s) / float64(len(small))); r < ratio {
					ts, tl, ratio = s, l, r
				}
				if ratio < bound {
					break
				}
			}
			t.Logf("depth %d (%d bytes): %v per call; depth %d (%d bytes): %v per call; "+
				"per-byte ratio %.2f, bound %.1f (linear ~1)",
				shallow, len(small), ts, deep, len(large), tl, ratio, bound)
			if ratio >= bound {
				t.Errorf("ScanText on %s: time per byte at depth %d / at depth %d = %.2f, want < %.1f "+
					"(linear ~1; re-reading the rest from every opener grows with the depth)",
					p.name, deep, shallow, ratio, bound)
			}
		})
	}
}

// Not parallel: it compares two timings
func TestHeredocWithoutTerminatorsIsLinear(t *testing.T) {
	const small, large, rounds, bound = 12_500, 100_000, 5, 4.0

	shapes := []struct {
		name  string
		build func(n int) string
	}{
		{"one delimiter", func(n int) string { return strings.Repeat("<<A\n", n) }},
		{"distinct delimiters", func(n int) string {
			var b strings.Builder
			for i := range n {
				fmt.Fprintf(&b, "<<A%07d\n", i)
			}
			return b.String()
		}},
		{"one line", func(n int) string { return strings.Repeat("<<A ", n) + "\n" + strings.Repeat("x\n", n) }},
		{"one tabbed delimiter", func(n int) string { return strings.Repeat("\t<<-A\n", n) }},
	}
	for _, sh := range shapes {
		t.Run(sh.name, func(t *testing.T) {
			inputs := [2]string{sh.build(small), sh.build(large)}
			times := [2]int{large / small, 1}
			var best [2]time.Duration
			for range rounds {
				for i, in := range inputs {
					start := time.Now()
					for range times[i] {
						vars.ScanText(in, vars.SideShell)
						vars.ShellDeclared([]string{in})
					}
					if d := max(time.Since(start), time.Millisecond); best[i] == 0 || d < best[i] {
						best[i] = d
					}
				}
			}
			perByte := func(i int) float64 { return float64(best[i]) / float64(times[i]*len(inputs[i])) }
			if ratio := perByte(1) / perByte(0); ratio > bound {
				t.Errorf("time per byte grew %.1f x from %d to %d lines (%v for %d runs, %v for one), want at most %.0f x: a terminator is looked up in an index built once",
					ratio, small, large, best[0], times[0], best[1], bound)
			}
		})
	}
}

func TestScanTextNestingCeiling(t *testing.T) {
	t.Parallel()
	const ceiling = 64
	for _, p := range pathologicalInputs() {
		for _, depth := range []int{ceiling, ceiling + 1} {
			t.Run(fmt.Sprintf("%s/depth=%d", p.name, depth), func(t *testing.T) {
				t.Parallel()
				nest := p.build(depth)
				value := nest + " $B"
				uses := vars.ScanText(value, vars.SideShell)
				if depth > ceiling {
					if len(uses) != 0 {
						t.Errorf("ScanText at depth %d past the ceiling %d: %d uses, want none: %v",
							depth, ceiling, len(uses), textUses(uses))
					}
					return
				}
				wantB := textUse{Name: "B", Start: len(nest) + 1, End: len(nest) + 3}
				if len(uses) == 0 || textUses(uses)[len(uses)-1] != wantB {
					t.Fatalf("ScanText at depth %d: last use is not %+v; uses: %v", depth, wantB, textUses(uses))
				}
				if p.suffix != "" {
					if len(uses) != depth+1 {
						t.Errorf("ScanText of a balanced nest at depth %d: %d uses, want %d", depth, len(uses), depth+1)
					}
					for i, u := range uses[:len(uses)-1] {
						if u.Name != "a" || !u.HasDefault {
							t.Errorf("use %d of the nest is %+v, want a with a default", i, textUses([]vars.Use{u})[0])
						}
					}
				}
			})
		}
	}
}

func BenchmarkScanText(b *testing.B) {
	for _, p := range pathologicalInputs() {
		for _, n := range []int{4, 64} {
			value := p.buildTimed(n)
			b.Run(fmt.Sprintf("%s/n=%d", p.name, n), func(b *testing.B) {
				b.SetBytes(int64(len(value)))
				b.ReportAllocs()
				for b.Loop() {
					vars.ScanText(value, vars.SideShell)
				}
			})
		}
	}
}

func TestScanReadsCacheKeyPrefixAndFallbackKeys(t *testing.T) {
	t.Parallel()

	const doc = `build:
  script: [zzz]
  cache:
    key:
      prefix: $ZZZ_PREFIX
      KEYS
    fallback_keys: [$ZZZ_FALLBACK]
    paths: [zzz/]
`
	tests := []struct {
		name, keys string
	}{
		{"files", "files: [$ZZZ_FILES]"},
		{"files_commits", "files_commits: [$ZZZ_COMMITS]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := map[string]string{}
			for _, u := range vars.Scan(typedPipeline(t, strings.Replace(doc, "KEYS", tc.keys, 1)), vars.ScanOptions{}) {
				got[u.Name] = u.Field
			}
			want := map[string]string{
				"ZZZ_PREFIX":   "jobs:build:cache:key:prefix",
				"ZZZ_FALLBACK": "jobs:build:cache:fallback_keys",
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("name -> field of the uses found (-want +got):\n%s", diff)
			}
		})
	}
}
