package vars_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const expandCasesFile = "../../testdata/vars/expand.yaml"

const chainRoot = "../../testdata/chain"

type expandTable struct {
	Vars  map[string]string `yaml:"vars"`
	Cases []expandRow       `yaml:"cases"`
}

type expandRow struct {
	Name       string            `yaml:"name"`
	Value      string            `yaml:"value"`
	GitLab     *string           `yaml:"gitlab"`
	Pattern    *string           `yaml:"pattern"`
	Include    *string           `yaml:"include"`
	Runner     *string           `yaml:"runner"`
	GitLabFrom string            `yaml:"gitlab_from"`
	Open       map[string]string `yaml:"open"`
}

type chainGoldenFile struct {
	Signature struct {
		Case     string `json:"case"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Chain []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"chain"`
	Measured   string `json:"measured"`
	SeenBy     string `json:"seen_by"`
	Value      string `json:"value"`
	Candidates []struct {
		Value    string   `json:"value"`
		Variants []string `json:"variants"`
		Survived bool     `json:"survived"`
	} `json:"candidates"`
}

const runnerSeamProvenance = "runner seam: NOT oracle-verified, no golden - holds by SPEC §11.2 " +
	"(docs; $$ by gitlab-runner source, ADR-0156); the oracle project has no runners (SPEC §18.1.2), " +
	"lifted when job execution exists"

func readChainGolden(t *testing.T, name string) chainGoldenFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(chainRoot, name+".json"))
	if errors.Is(err, os.ErrNotExist) {
		t.Skipf("TODO: oracle - no chain golden %s.json yet (testdata/chain/README.md)", name)
	}
	if err != nil {
		t.Fatalf("read chain golden %s: %v", name, err)
	}
	var g chainGoldenFile
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("parse chain golden %s: %v", name, err)
	}
	if g.Signature.Case != name {
		t.Fatalf("chain golden %s.json is signed as case %q", name, g.Signature.Case)
	}
	signed, err := gitlabver.Parse(g.Signature.Instance.Version)
	if err != nil {
		t.Fatalf("chain golden %s: instance version %q: %v", name, g.Signature.Instance.Version, err)
	}
	if inst := gitlabver.OracleInstance(); !signed.Equal(inst) {
		t.Skipf("chain golden %s was taken on GitLab %s, the oracle instance is %s: inapplicable (ADR-0082)",
			name, signed, inst)
	}
	return g
}

func storeOf(chain []vars.Var) *vars.Store {
	s := vars.NewStore()
	for _, v := range chain {
		if v.Level == 0 {
			v.Level = vars.LevelGlobal
		}
		s.Set(v)
	}
	return s
}

func goldenChain(g chainGoldenFile) []vars.Var {
	out := make([]vars.Var, 0, len(g.Chain))
	for _, c := range g.Chain {
		out = append(out, vars.Var{Name: c.Name, Value: c.Value, Level: vars.LevelGlobal})
	}
	return out
}

func mapLookup(m map[string]string) vars.Lookup {
	return func(name string) (string, bool) {
		v, ok := m[name]
		return v, ok
	}
}

func loadExpandTable(t *testing.T) expandTable {
	t.Helper()
	src, err := os.ReadFile(expandCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", expandCasesFile, err)
	}
	var table expandTable
	dec, err := yamlutil.Decode(expandCasesFile, src, &table)
	if err != nil {
		t.Fatalf("decode %s: %v", expandCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", expandCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 {
		t.Fatalf("%s holds no cases", expandCasesFile)
	}
	return table
}

func TestExpandFormsBySide(t *testing.T) {
	t.Parallel()
	table := loadExpandTable(t)

	seen := map[string]bool{}
	for _, row := range table.Cases {
		if seen[row.Name] {
			t.Errorf("row %q appears twice in %s", row.Name, expandCasesFile)
		}
		seen[row.Name] = true

		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			sides := []struct {
				name string
				side vars.Side
				want *string
			}{
				{"gitlab", vars.SideGitLab, row.GitLab},
				{"pattern", vars.SidePattern, row.Pattern},
				{"include", vars.SideInclude, row.Include},
				{"runner", vars.SideRunner, row.Runner},
			}
			for _, sd := range sides {
				t.Run(sd.name, func(t *testing.T) {
					t.Parallel()
					want := sd.want
					if sd.name == "gitlab" && row.GitLabFrom != "" {
						if want != nil {
							t.Fatalf("row %s states the GitLab side and a golden for it at once", row.Name)
						}
						g := readChainGolden(t, row.GitLabFrom)
						if got := goldenValueOf(g, g.Measured); got != row.Value {
							t.Fatalf("row %s expands %q, golden %s measured %s declared as %q: not the same question",
								row.Name, row.Value, row.GitLabFrom, g.Measured, got)
						}
						want = &g.Value
					}
					if reason, open := row.Open[sd.name]; open {
						if want != nil {
							t.Fatalf("row %s states side %s and marks it open", row.Name, sd.name)
						}
						t.Skip(reason)
					}
					if want == nil {
						t.Fatalf("row %s says nothing about side %s: state it, read it from a golden, or mark it open",
							row.Name, sd.name)
					}

					got, _, list := vars.Expand(row.Value, sd.side, mapLookup(table.Vars), vars.Options{})
					if !list.IsEmpty() {
						t.Errorf("Expand(%q, %s) without Strict reported: %v", row.Value, sd.side, list)
					}
					if got != *want {
						t.Errorf("Expand(%q, %s) = %q, want %q", row.Value, sd.side, got, *want)
					}
				})
			}
		})
	}
}

func goldenValueOf(g chainGoldenFile, name string) string {
	for _, c := range g.Chain {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func TestGitLabSideKeepsTheDoubledDollarAsMeasured(t *testing.T) {
	t.Parallel()
	g := readChainGolden(t, "dollar-exists")
	if g.SeenBy != "rules:exists" {
		t.Fatalf("dollar-exists is seen by %q, the expanded collection is rules:exists", g.SeenBy)
	}

	exp, list := storeOf(goldenChain(g)).Expanded(vars.Options{Strict: true})
	if !list.IsEmpty() {
		t.Errorf("Expanded: unexpected diagnostics: %v", list)
	}
	got, ok := exp.Value(g.Measured)
	if !ok {
		t.Fatalf("%s is not in the expanded collection", g.Measured)
	}
	if got != g.Value {
		t.Errorf("expanded %s = %q, golden %q", g.Measured, got, g.Value)
	}
}

func TestChainSeams(t *testing.T) {
	t.Parallel()

	forward := []vars.Var{
		{Name: "A", Value: "hello"},
		{Name: "B", Value: "$A"},
		{Name: "C", Value: "$B"},
	}
	reverse := slices.Clone(forward)
	slices.Reverse(reverse)

	orders := []struct {
		name       string
		chain      []vars.Var
		rawGolden  string
		expGolden  string
		runnerWant string
	}{
		{"forward", forward, "forward", "forward-exists", "hello"},
		{"reverse", reverse, "reverse", "reverse-exists", "hello"},
	}

	for _, o := range orders {
		t.Run(o.name, func(t *testing.T) {
			t.Parallel()

			t.Run("raw", func(t *testing.T) {
				t.Parallel()
				g := readChainGolden(t, o.rawGolden)
				if g.SeenBy != "rules:if" {
					t.Fatalf("%s is seen by %q, want rules:if", o.rawGolden, g.SeenBy)
				}
				checkSameChain(t, g, o.chain)
				got, ok := storeOf(o.chain).Raw().Value(g.Measured)
				if !ok || got != g.Value {
					t.Errorf("raw %s = %q (defined %v), golden %q", g.Measured, got, ok, g.Value)
				}
			})

			t.Run("expanded", func(t *testing.T) {
				t.Parallel()
				g := readChainGolden(t, o.expGolden)
				if g.SeenBy != "rules:exists" {
					t.Fatalf("%s is seen by %q, want rules:exists", o.expGolden, g.SeenBy)
				}
				checkSameChain(t, g, o.chain)
				exp, list := storeOf(o.chain).Expanded(vars.Options{})
				if !list.IsEmpty() {
					t.Errorf("Expanded: %v", list)
				}
				got, ok := exp.Value(g.Measured)
				if !ok || got != g.Value {
					t.Errorf("expanded %s = %q (defined %v), golden %q", g.Measured, got, ok, g.Value)
				}
				if b, _ := exp.Value("B"); b != "hello" {
					t.Errorf("expanded B = %q, want hello (by the graph of references)", b)
				}
			})

			t.Run("runner", func(t *testing.T) {
				t.Parallel()
				t.Log(runnerSeamProvenance)
				first, list := vars.NewCollection(o.chain).RunnerVariables()
				if !list.IsEmpty() {
					t.Fatalf("RunnerVariables: %v", list)
				}
				out := vars.RunnerPass(first.Vars(), nil)
				got := map[string]string{}
				for _, v := range out {
					got[v.Name] = v.Value
				}
				if got["C"] != o.runnerWant {
					t.Errorf("runner pass C = %q, want %q (the GitLab step sorts by references, the runner step substitutes once)", got["C"], o.runnerWant)
				}
				if names := varNames(out); !slices.Equal(names, varNames(o.chain)) {
					t.Errorf("runner pass reordered the variables: %v, declared %v", names, varNames(o.chain))
				}
			})
		})
	}
}

func checkSameChain(t *testing.T, g chainGoldenFile, chain []vars.Var) {
	t.Helper()
	var got []string
	for _, c := range g.Chain {
		got = append(got, c.Name+"="+c.Value)
	}
	var want []string
	for _, v := range chain {
		want = append(want, v.Name+"="+v.Value)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("golden %s declares another chain (-test +golden):\n%s", g.Signature.Case, diff)
	}
}

func varNames(vs []vars.Var) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.Name)
	}
	return out
}

func TestRunnerPassDoesNotRescanTheResult(t *testing.T) {
	t.Parallel()
	out := vars.RunnerPass([]vars.Var{
		{Name: "A", Value: "hello"},
		{Name: "PASS", Value: "p$A", Raw: true},
		{Name: "USE", Value: "$PASS"},
	}, nil)
	got := map[string]string{}
	for _, v := range out {
		got[v.Name] = v.Value
	}
	if got["PASS"] != "p$A" {
		t.Errorf("raw PASS = %q, want it untouched", got["PASS"])
	}
	if got["USE"] != "p$A" {
		t.Errorf("USE = %q, want %q: the result of a substitution is not scanned again", got["USE"], "p$A")
	}
}

func TestSeamEntryPointsAgainstGoldens(t *testing.T) {
	t.Parallel()
	cases := []struct{ raw, exp string }{
		{"forward", "forward-exists"},
		{"reverse", "reverse-exists"},
		{"", "dollar-exists"},
	}
	for _, c := range cases {
		t.Run(c.exp, func(t *testing.T) {
			t.Parallel()
			g := readChainGolden(t, c.exp)
			if g.SeenBy != "rules:exists" {
				t.Fatalf("%s is seen by %q, want rules:exists", c.exp, g.SeenBy)
			}
			raw := storeOf(goldenChain(g)).Raw()

			exp, list := raw.ExpandAll(vars.Options{Strict: true})
			if !list.IsEmpty() {
				t.Errorf("ExpandAll: unexpected diagnostics: %v", list)
			}
			got, ok := exp.Value(g.Measured)
			if !ok || got != g.Value {
				t.Errorf("ExpandAll: %s = %q (defined %v), golden %q", g.Measured, got, ok, g.Value)
			}
			checkNotRejected(t, g, "ExpandAll", got)

			pattern := "$" + g.Measured
			pat, missing, list := exp.Expand(pattern, vars.SidePattern, vars.Options{Strict: true})
			if !list.IsEmpty() || len(missing) != 0 {
				t.Errorf("Expand(%q, %s): diagnostics %v, missing %v", pattern, vars.SidePattern, list, missing)
			}
			if pat != g.Value {
				t.Errorf("Expand(%q, %s) through the expanded collection = %q, golden %q",
					pattern, vars.SidePattern, pat, g.Value)
			}
			checkNotRejected(t, g, "Expand "+vars.SidePattern.String(), pat)

			for _, d := range g.Chain {
				if v, _ := raw.Value(d.Name); v != d.Value {
					t.Errorf("raw %s = %q after ExpandAll, declared %q", d.Name, v, d.Value)
				}
			}
			if c.raw == "" {
				return
			}
			rg := readChainGolden(t, c.raw)
			if rg.SeenBy != "rules:if" {
				t.Fatalf("%s is seen by %q, want rules:if", c.raw, rg.SeenBy)
			}
			if v, ok := raw.Value(rg.Measured); !ok || v != rg.Value {
				t.Errorf("raw %s = %q (defined %v), golden %s %q", rg.Measured, v, ok, c.raw, rg.Value)
			}
		})
	}
}

func checkNotRejected(t *testing.T, g chainGoldenFile, where, got string) {
	t.Helper()
	for _, cand := range g.Candidates {
		if !cand.Survived && cand.Value == got {
			t.Errorf("%s gives %q: the reading %v that golden %s rejected", where, got, cand.Variants, g.Signature.Case)
		}
	}
}

func TestRunnerFoldsTheDoubledDollar(t *testing.T) {
	t.Parallel()
	t.Log(runnerSeamProvenance)
	const want = "a$X"

	out := vars.RunnerPass([]vars.Var{
		{Name: "X", Value: "hello"},
		{Name: "D", Value: "a$$X"},
	}, nil)
	for _, v := range out {
		if v.Name == "D" && v.Value != want {
			t.Errorf("RunnerPass: D = %q, want %q ($$ folds, X is not glued into a reference)", v.Value, want)
		}
	}

	got, missing, list := vars.Expand("a$$X", vars.SideRunner, mapLookup(map[string]string{"X": "hello"}),
		vars.Options{Strict: true})
	if got != want || len(missing) != 0 || !list.IsEmpty() {
		t.Errorf("Expand(%q, %s) = %q, missing %v, diagnostics %v; want %q and nothing undefined",
			"a$$X", vars.SideRunner, got, missing, list, want)
	}
}

func TestExpandFalse(t *testing.T) {
	t.Parallel()
	off := false
	on := true
	block := model.Variables{
		Order: []string{"A", "B", "C", "D"},
		Values: map[string]model.Variable{
			"A": {Value: "hello"},
			"B": {Value: "$A", Expand: &off},
			"C": {Value: "$B"},
			"D": {Value: "$A", Expand: &on},
		},
	}
	s := vars.NewStore()
	s.SetDeclared(vars.LevelGlobal, block, "test")

	b, ok := s.Lookup("B")
	if !ok || !b.Raw {
		t.Fatalf("B with expand: false: Raw = %v (defined %v), want true", b.Raw, ok)
	}
	if d, _ := s.Lookup("D"); d.Raw {
		t.Errorf("D with expand: true is Raw")
	}
	if a, _ := s.Lookup("A"); a.Raw {
		t.Errorf("A without expand: is Raw; nil means expansion on")
	}

	exp, list := s.Expanded(vars.Options{Strict: true})
	if !list.IsEmpty() {
		t.Errorf("Expanded: %v", list)
	}
	want := map[string]string{"A": "hello", "B": "$A", "C": "$A", "D": "hello"}
	for name, w := range want {
		if got, _ := exp.Value(name); got != w {
			t.Errorf("expanded %s = %q, want %q", name, got, w)
		}
	}

	runner := map[string]string{}
	for _, v := range vars.RunnerPass(s.Raw().Vars(), nil) {
		runner[v.Name] = v.Value
	}
	for name, w := range want {
		if runner[name] != w {
			t.Errorf("runner %s = %q, want %q", name, runner[name], w)
		}
	}
}

func TestUndefinedAndStrict(t *testing.T) {
	t.Parallel()
	lookup := mapLookup(map[string]string{"A": "a", "EMPTY": ""})
	pos := errs.At(".gitlab-ci.yml", 3, 5)

	tests := []struct {
		name        string
		value       string
		side        vars.Side
		strict      bool
		want        string
		wantMissing []string
		wantErrs    int
	}{
		{"gitlab lenient", "x$NOPE${NOPE}y", vars.SideGitLab, false, "xy", []string{"NOPE"}, 0},
		{"gitlab strict", "x$NOPE${NOPE}%NOPE%y", vars.SideGitLab, true, "xy", []string{"NOPE"}, 1},
		{"gitlab strict two names", "$ONE$TWO", vars.SideGitLab, true, "", []string{"ONE", "TWO"}, 2},
		{"gitlab strict defined empty", "[$EMPTY]", vars.SideGitLab, true, "[]", nil, 0},
		{"runner strict", "$NOPE", vars.SideRunner, true, "", []string{"NOPE"}, 1},
		{"runner strict percent is text", "%NOPE%", vars.SideRunner, true, "%NOPE%", nil, 0},
		{"pattern strict keeps the name", "d/$NOPE", vars.SidePattern, true, "d/$NOPE", []string{"NOPE"}, 0},
		{"include lenient", "x$NOPE${NOPE}%NOPE%y", vars.SideInclude, false, "xy", []string{"NOPE"}, 0},
		{"include strict", "x$NOPE${NOPE}%NOPE%y", vars.SideInclude, true, "xy", []string{"NOPE"}, 1},
		{"include strict two names", "$ONE%TWO%", vars.SideInclude, true, "", []string{"ONE", "TWO"}, 2},
		{"include strict defined empty", "[%EMPTY%]", vars.SideInclude, true, "[]", nil, 0},
		{"include strict doubled dollar starts a reference", "a$$NOPE", vars.SideInclude, true, "a$", []string{"NOPE"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, missing, list := vars.Expand(tt.value, tt.side, lookup, vars.Options{Strict: tt.strict, Pos: pos})
			if got != tt.want {
				t.Errorf("Expand(%q) = %q, want %q", tt.value, got, tt.want)
			}
			if diff := cmp.Diff(tt.wantMissing, missing); diff != "" {
				t.Errorf("missing names (-want +got):\n%s", diff)
			}
			if list.Len() != tt.wantErrs {
				t.Fatalf("%d diagnostics, want %d: %v", list.Len(), tt.wantErrs, list)
			}
			for _, e := range list.Errs {
				if e.Code != "var.undefined" {
					t.Errorf("diagnostic code %q, want var.undefined", e.Code)
				}
				if e.Pos != pos {
					t.Errorf("diagnostic at %v, want %v", e.Pos, pos)
				}
			}
		})
	}
}

func TestExpandedStrictReportsUndefined(t *testing.T) {
	t.Parallel()
	chain := []vars.Var{{Name: "A", Value: "x$NOPE"}}

	exp, list := storeOf(chain).Expanded(vars.Options{})
	if !list.IsEmpty() {
		t.Errorf("lenient Expanded reported: %v", list)
	}
	if got, _ := exp.Value("A"); got != "x" {
		t.Errorf("lenient A = %q, want %q", got, "x")
	}

	_, list = storeOf(chain).Expanded(vars.Options{Strict: true})
	if list.Len() != 1 || list.Errs[0].Code != "var.undefined" {
		t.Errorf("strict Expanded: %v, want one var.undefined", list)
	}
}

func TestExpandedCycle(t *testing.T) {
	t.Parallel()
	for _, order := range [][]string{{"A", "B", "C"}, {"C", "B", "A"}} {
		t.Run(strings.Join(order, ""), func(t *testing.T) {
			t.Parallel()
			decl := map[string]string{"A": "$B", "B": "a$A", "C": "c"}
			var chain []vars.Var
			for _, n := range order {
				chain = append(chain, vars.Var{Name: n, Value: decl[n]})
			}
			exp, list := storeOf(chain).Expanded(vars.Options{})
			if list.IsEmpty() {
				t.Fatalf("a cycle A -> B -> A gave no diagnostic")
			}
			msg := list.Error()
			if !strings.Contains(msg, "circular") || !strings.Contains(msg, "A") || !strings.Contains(msg, "B") {
				t.Errorf("cycle diagnostic %q does not name the cycle", msg)
			}
			for _, n := range []string{"A", "B"} {
				if got, _ := exp.Value(n); got != decl[n] {
					t.Errorf("%s on the cycle = %q, want its raw value %q", n, got, decl[n])
				}
			}
			if got, _ := exp.Value("C"); got != "c" {
				t.Errorf("C off the cycle = %q, want c", got)
			}
		})
	}
}

func TestExpandedSelfReference(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		chain    []vars.Var
		want     map[string]string
		wantDiag string
	}{
		{
			name:  "nothing below",
			why:   "no earlier A: the reference expands to the empty string, no cycle",
			chain: []vars.Var{{Name: "A", Value: "$A", Level: vars.LevelJob}},
			want:  map[string]string{"A": ""},
		},
		{
			name: "the next definition below",
			why:  "a project A under the profile A: the reference takes the project value",
			chain: []vars.Var{
				{Name: "A", Value: "hello", Level: vars.LevelSecret},
				{Name: "A", Value: "$A", Level: vars.LevelProfile},
			},
			want: map[string]string{"A": "hello"},
		},
		{
			name: "job and global are one slot",
			why:  "variables: of the job replaces variables: of the file by key, so the job A has nothing below it",
			chain: []vars.Var{
				{Name: "A", Value: "$A", Level: vars.LevelGlobal},
				{Name: "A", Value: "$A", Level: vars.LevelJob},
			},
			want: map[string]string{"A": ""},
		},
		{
			name: "rule and job are one slot",
			why:  "rules:variables: merges into the job variables by key",
			chain: []vars.Var{
				{Name: "A", Value: "$A", Level: vars.LevelJob},
				{Name: "A", Value: "$A", Level: vars.LevelRule},
			},
			want: map[string]string{"A": ""},
		},
		{
			name: "two slots that both refer to themselves",
			why:  "the sort edges go to every element of the name: the two As form a component",
			chain: []vars.Var{
				{Name: "A", Value: "$A", Level: vars.LevelSecret},
				{Name: "A", Value: "$A", Level: vars.LevelJob},
			},
			wantDiag: `circular variable reference detected: ["A", "A"]`,
		},
		{
			name: "a pair across two slots, order of the names not measured on the instance (tail 629)",
			why:  "the project A refers to B and the job B refers back to A; glci names the component in declared order, the server order is open",
			chain: []vars.Var{
				{Name: "A", Value: "$B", Level: vars.LevelSecret},
				{Name: "B", Value: "$A", Level: vars.LevelJob},
			},
			wantDiag: `circular variable reference detected: ["B", "A"]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exp, list := storeOf(tt.chain).Expanded(vars.Options{})
			if tt.wantDiag != "" {
				if list.Len() != 1 || list.Errs[0].Msg != tt.wantDiag {
					t.Errorf("diagnostics = %v, want one %q\nwhy: %s", list, tt.wantDiag, tt.why)
				}

				return
			}
			if !list.IsEmpty() {
				t.Fatalf("diagnostics = %v, want none\nwhy: %s", list, tt.why)
			}
			got := map[string]string{}
			for name := range tt.want {
				got[name], _ = exp.Value(name)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("values (-want +got):\nwhy: %s\n%s", tt.why, diff)
			}
		})
	}
}

func TestRunnerVariablesKeepsASelfReferenceWithNothingBelow(t *testing.T) {
	t.Parallel()

	got, list := vars.NewCollection([]vars.Var{{Name: "A", Value: "$A"}}).RunnerVariables()
	if !list.IsEmpty() {
		t.Fatalf("diagnostics = %v, want none: a self reference is no cycle", list)
	}
	if v, _ := got.Value("A"); v != "$A" {
		t.Errorf("A = %q, want %q: the runner step keeps an undefined reference", v, "$A")
	}
}

func TestRefsFindsReferencesBySide(t *testing.T) {
	t.Parallel()
	const server = "$A-${B}-%C%-$$D"
	tests := []struct {
		side  vars.Side
		value string
		want  []vars.Ref
	}{
		{vars.SideGitLab, server, []vars.Ref{
			{Name: "A", Text: "$A", Start: 0, End: 2},
			{Name: "B", Text: "${B}", Start: 3, End: 7},
			{Name: "C", Text: "%C%", Start: 8, End: 11},
		}},
		{vars.SidePattern, server, []vars.Ref{
			{Name: "A", Text: "$A", Start: 0, End: 2},
			{Name: "B", Text: "${B}", Start: 3, End: 7},
			{Name: "C", Text: "%C%", Start: 8, End: 11},
			{Name: "D", Text: "$D", Start: 13, End: 15},
		}},
		{vars.SideInclude, server, []vars.Ref{
			{Name: "A", Text: "$A", Start: 0, End: 2},
			{Name: "B", Text: "${B}", Start: 3, End: 7},
			{Name: "C", Text: "%C%", Start: 8, End: 11},
			{Name: "D", Text: "$D", Start: 13, End: 15},
		}},
		{vars.SideRunner, "$A-${B}-%C%", []vars.Ref{
			{Name: "A", Text: "$A", Start: 0, End: 2},
			{Name: "B", Text: "${B}", Start: 3, End: 7},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.side.String(), func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tt.want, vars.Refs(tt.value, tt.side)); diff != "" {
				t.Errorf("Refs(%q, %s) (-want +got):\n%s", tt.value, tt.side, diff)
			}
		})
	}
}

func TestIncludeSideIsThePatternExpressionWithAnotherCallback(t *testing.T) {
	t.Parallel()
	want := vars.SidePattern.Forms()
	want.KeepUndefined = false
	if diff := cmp.Diff(want, vars.SideInclude.Forms()); diff != "" {
		t.Errorf("SideInclude.Forms() is not SidePattern's without KeepUndefined (-want +got):\n%s", diff)
	}
	if !vars.SidePattern.Forms().KeepUndefined {
		t.Errorf("SidePattern.Forms().KeepUndefined = false: expand_existing keeps an unknown name as written")
	}
}

func TestSidesAreNamedApart(t *testing.T) {
	t.Parallel()
	sides := []vars.Side{vars.SideGitLab, vars.SidePattern, vars.SideInclude, vars.SideRunner}
	unknown := vars.Side(0).String()
	seen := map[string]vars.Side{}
	for _, sd := range sides {
		name := sd.String()
		if name == "" || name == unknown {
			t.Errorf("side %d is named %q, the name of no side", sd, name)
		}
		if other, dup := seen[name]; dup {
			t.Errorf("sides %d and %d are both named %q", other, sd, name)
		}
		seen[name] = sd
	}
}
