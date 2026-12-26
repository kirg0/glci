package rules_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/yamlutil"
)

const evalCasesFile = "../../testdata/rules/eval.yaml"

const (
	evalClassEval   = "eval"
	evalClassSyntax = "syntax"
)

type evalTable struct {
	Cases []evalRow `yaml:"cases"`
}

type evalRow struct {
	Name     string            `yaml:"name"`
	Expr     string            `yaml:"expr"`
	Vars     map[string]string `yaml:"vars"`
	Inputs   map[string]string `yaml:"inputs"`
	Truthful *bool             `yaml:"truthful"`
	Value    string            `yaml:"value"`
	Error    *evalErrorRow     `yaml:"error"`
	Source   string            `yaml:"source"`
	Server   string            `yaml:"server"`
	Probe    string            `yaml:"probe"`
}

type evalErrorRow struct {
	Class string `yaml:"class"`
	Msg   string `yaml:"msg"`
}

func loadEvalTable(tb testing.TB) evalTable {
	tb.Helper()

	src, err := os.ReadFile(evalCasesFile)
	if err != nil {
		tb.Fatalf("read %s: %v", evalCasesFile, err)
	}
	var table evalTable
	dec, err := yamlutil.Decode(evalCasesFile, src, &table)
	if err != nil {
		tb.Fatalf("decode %s: %v", evalCasesFile, err)
	}
	for _, u := range dec.Unknown {
		tb.Errorf("%s: %s", evalCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 {
		tb.Fatalf("%s holds no cases", evalCasesFile)
	}

	seen := make(map[string]bool, len(table.Cases))
	for _, row := range table.Cases {
		if row.Name == "" {
			tb.Fatalf("%s: a row has no name (expr %q)", evalCasesFile, row.Expr)
		}
		if seen[row.Name] {
			tb.Fatalf("%s: row %q is named twice; subtests would shadow each other", evalCasesFile, row.Name)
		}
		seen[row.Name] = true

		if row.Source == "" {
			tb.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", evalCasesFile, row.Name)
		}
		if (row.Truthful != nil) == (row.Error != nil) {
			tb.Fatalf("%s: row %q states %s; want exactly one of truthful and error",
				evalCasesFile, row.Name, map[bool]string{true: "both", false: "neither"}[row.Truthful != nil])
		}
		if row.Error != nil {
			switch row.Error.Class {
			case evalClassEval:
				if row.Value != "" {
					tb.Fatalf("%s: row %q states a value next to an evaluation error", evalCasesFile, row.Name)
				}
			case evalClassSyntax:
				if row.Error.Msg == "" {
					tb.Fatalf("%s: row %q has a syntax error with no msg", evalCasesFile, row.Name)
				}
			default:
				tb.Fatalf("%s: row %q has error class %q", evalCasesFile, row.Name, row.Error.Class)
			}
		}
	}

	return table
}

func envOf(tb testing.TB, row evalRow) rules.MapEnv {
	tb.Helper()

	env := rules.MapEnv{Variables: row.Vars}
	if row.Inputs == nil {
		return env
	}
	env.Inputs = make(map[string]any, len(row.Inputs))
	for name, text := range row.Inputs {
		v, err := parseTyped(text)
		if err != nil {
			tb.Fatalf("row %q: input %s = %q is not JSON: %v", row.Name, name, text, err)
		}
		env.Inputs[name] = v
	}

	return env
}

func parseTyped(text string) (any, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}

	return typedNumbers(v), nil
}

func typedNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := strconv.Atoi(x.String()); err == nil {
			return i
		}
		if i, ok := new(big.Int).SetString(x.String(), 10); ok {
			return i
		}
		f, err := x.Float64()
		if err != nil {
			panic(fmt.Sprintf("json.Number %q is not a number", x))
		}

		return f
	case []any:
		for i := range x {
			x[i] = typedNumbers(x[i])
		}

		return x
	case map[string]any:
		for k := range x {
			x[k] = typedNumbers(x[k])
		}

		return x
	default:
		return v
	}
}

func inspect(v any) string {
	switch x := v.(type) {
	case nil:
		return "nil"
	case string:
		return strconv.Quote(x)
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case *big.Int:
		return x.String()
	case float64:
		s := strconv.FormatFloat(x, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eEn") {
			s += ".0"
		}

		return s
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = inspect(e)
		}

		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = strconv.Quote(k) + "=>" + inspect(x[k])
		}

		return "{" + strings.Join(parts, ", ") + "}"
	case *rules.Regexp:
		if x == nil {
			return "(*rules.Regexp)(nil)"
		}

		return "regexp"
	default:
		return fmt.Sprintf("%T(%v)", v, v)
	}
}

func TestEval(t *testing.T) {
	t.Parallel()

	table := loadEvalTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			target := lexTarget(t, "")
			node, err := rules.ParseExpr(row.Expr, target)
			if row.Error != nil && row.Error.Class == evalClassSyntax {
				checkEvalSyntax(t, row, node, err)

				return
			}
			if err != nil {
				t.Fatalf("ParseExpr(%q): %v; the row evaluates the expression, it has to parse", row.Expr, err)
			}

			env := envOf(t, row)
			value, evalErr := rules.Eval(node, env)
			truthful, truthErr := rules.Truthful(node, env)

			if row.Error != nil {
				checkEvalError(t, row, "Eval", evalErr)
				checkEvalError(t, row, "Truthful", truthErr)
				if truthful {
					t.Errorf("Truthful(%q) = true next to an error, want false", row.Expr)
				}

				return
			}

			if evalErr != nil {
				t.Fatalf("Eval(%q) under %s: unexpected error %v", row.Expr, describeEnv(row), evalErr)
			}
			if truthErr != nil {
				t.Fatalf("Truthful(%q) under %s: unexpected error %v", row.Expr, describeEnv(row), truthErr)
			}
			if truthful != *row.Truthful {
				t.Errorf("Truthful(%q) under %s = %v, want %v (Eval gave %s)",
					row.Expr, describeEnv(row), truthful, *row.Truthful, inspect(value))
			}
			if row.Value != "" {
				if diff := cmp.Diff(row.Value, inspect(value)); diff != "" {
					t.Errorf("Eval(%q) under %s value (-want +got):\n%s", row.Expr, describeEnv(row), diff)
				}
			}
			if p := rules.Present(value); p != truthful {
				t.Errorf("Truthful(%q) = %v but Present(Eval) = %v on %s; Truthful is Statement#truthful?, evaluate.present?",
					row.Expr, truthful, p, inspect(value))
			}
		})
	}
}

func describeEnv(row evalRow) string {
	return fmt.Sprintf("vars %v, inputs %v", row.Vars, row.Inputs)
}

func checkEvalSyntax(t *testing.T, row evalRow, node *rules.Node, err error) {
	t.Helper()

	if err == nil {
		t.Fatalf("ParseExpr(%q) = %v, nil error; want SyntaxError %q", row.Expr, node, row.Error.Msg)
	}
	if node != nil {
		t.Errorf("ParseExpr(%q) returned node %v next to an error", row.Expr, node)
	}
	var syn *rules.SyntaxError
	if !errors.As(err, &syn) {
		t.Fatalf("ParseExpr(%q) error is %T (%v), want a *rules.SyntaxError", row.Expr, err, err)
	}
	if syn.Msg != row.Error.Msg {
		t.Errorf("ParseExpr(%q) SyntaxError.Msg = %q, want %q", row.Expr, syn.Msg, row.Error.Msg)
	}
	if syn.Gate != nil {
		t.Errorf("ParseExpr(%q) SyntaxError carries gate %v, want nil", row.Expr, syn.Gate)
	}
}

func checkEvalError(t *testing.T, row evalRow, fn string, err error) {
	t.Helper()

	if err == nil {
		t.Errorf("%s(%q) under %s: nil error, want a *rules.EvalError", fn, row.Expr, describeEnv(row))

		return
	}
	var ee *rules.EvalError
	if !errors.As(err, &ee) {
		t.Errorf("%s(%q) error is %T (%v), want a *rules.EvalError", fn, row.Expr, err, err)

		return
	}
	if ee.Msg == "" || ee.Error() == "" {
		t.Errorf("%s(%q) EvalError has no text: %#v", fn, row.Expr, ee)
	}
	if row.Error.Msg != "" && ee.Msg != row.Error.Msg {
		t.Errorf("%s(%q) EvalError.Msg = %q, want %q", fn, row.Expr, ee.Msg, row.Error.Msg)
	}
	if ee.Offset < 0 || ee.Offset > len(row.Expr) {
		t.Errorf("%s(%q) EvalError.Offset = %d, outside the expression", fn, row.Expr, ee.Offset)
	}
}

type recordingEnv struct {
	rules.MapEnv

	mu   sync.Mutex
	read []string
}

func (e *recordingEnv) Variable(name string) any {
	e.mu.Lock()
	e.read = append(e.read, "$"+name)
	e.mu.Unlock()

	return e.MapEnv.Variable(name)
}

func (e *recordingEnv) Input(name string) any {
	e.mu.Lock()
	e.read = append(e.read, "inputs."+name)
	e.mu.Unlock()

	return e.MapEnv.Input(name)
}

func TestEvalShortCircuits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		expr string
		vars map[string]string
		want []string
	}{
		{name: "or stops at an empty string", expr: "$E || $X", vars: map[string]string{"E": "", "X": "x"}, want: []string{"$E"}},
		{name: "or stops at text", expr: "$E || $X", vars: map[string]string{"E": "e"}, want: []string{"$E"}},
		{name: "or goes on past unset", expr: "$E || $X", want: []string{"$E", "$X"}},
		{name: "and stops at unset", expr: "$E && $X", want: []string{"$E"}},
		{name: "and stops at false", expr: "$E == \"y\" && $X", vars: map[string]string{"E": "n"}, want: []string{"$E"}},
		{name: "and goes on past an empty string", expr: "$E && $X", vars: map[string]string{"E": ""}, want: []string{"$E", "$X"}},
		{name: "or stops before an input", expr: "$E || $[[ inputs.x ]]", vars: map[string]string{"E": "e"}, want: []string{"$E"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			node, err := rules.ParseExpr(tt.expr, lexTarget(t, ""))
			if err != nil {
				t.Fatalf("ParseExpr(%q): %v", tt.expr, err)
			}
			env := &recordingEnv{MapEnv: rules.MapEnv{Variables: tt.vars}}
			if _, err := rules.Eval(node, env); err != nil {
				t.Fatalf("Eval(%q): %v", tt.expr, err)
			}
			if diff := cmp.Diff(tt.want, env.read); diff != "" {
				t.Errorf("Eval(%q) read (-want +got):\n%s", tt.expr, diff)
			}
		})
	}
}

func TestPresent(t *testing.T) {
	t.Parallel()

	re, err := rules.ParseExpr("/ab/", lexTarget(t, ""))
	if err != nil {
		t.Fatalf("ParseExpr(/ab/): %v", err)
	}
	regexpValue, err := rules.Eval(re, rules.MapEnv{})
	if err != nil {
		t.Fatalf("Eval(/ab/): %v", err)
	}
	if _, ok := regexpValue.(*rules.Regexp); !ok {
		t.Fatalf("Eval(/ab/) = %T, want *rules.Regexp", regexpValue)
	}

	tests := []struct {
		name string
		v    any
		want bool
	}{
		{name: "nil", v: nil, want: false},
		{name: "false", v: false, want: false},
		{name: "true", v: true, want: true},
		{name: "zero int", v: 0, want: true},
		{name: "zero float", v: 0.0, want: true},
		{name: "empty string", v: "", want: false},
		{name: "space", v: " ", want: false},
		{name: "ascii spaces", v: " \t\n\v\f\r", want: false},
		{name: "nul", v: "\x00", want: false},
		{name: "ideographic space", v: "　", want: true},
		{name: "no-break space", v: "\u00a0", want: true},
		{name: "information separator", v: "\x1c", want: true},
		{name: "text", v: "x", want: true},
		{name: "text in spaces", v: " x ", want: true},
		{name: "empty array", v: []any{}, want: false},
		{name: "array of an empty string", v: []any{""}, want: true},
		{name: "empty hash", v: map[string]any{}, want: false},
		{name: "hash", v: map[string]any{"a": nil}, want: true},
		{name: "regexp", v: regexpValue, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := rules.Present(tt.v); got != tt.want {
				t.Errorf("Present(%s) = %v, want %v", inspect(tt.v), got, tt.want)
			}
		})
	}
}

func TestMapEnvReadsUnsetAsNil(t *testing.T) {
	t.Parallel()

	env := rules.MapEnv{
		Variables: map[string]string{"E": ""},
		Inputs:    map[string]any{"n": 5},
	}
	got := []string{
		inspect(env.Variable("E")),
		inspect(env.Variable("U")),
		inspect(env.Input("n")),
		inspect(env.Input("u")),
		inspect(rules.MapEnv{}.Variable("U")),
		inspect(rules.MapEnv{}.Input("u")),
	}
	want := []string{`""`, "nil", "5", "nil", "nil", "nil"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("MapEnv reads (-want +got):\n%s", diff)
	}
}

func TestEvalTableCoverage(t *testing.T) {
	t.Parallel()

	table := loadEvalTable(t)
	target := lexTarget(t, "")

	kinds := make(map[rules.Kind]int)
	classes := make(map[string]int)
	probed := 0
	for _, row := range table.Cases {
		if row.Server != "" || row.Probe != "" {
			probed++
		}
		if row.Error != nil {
			classes[row.Error.Class]++
		}
		tokens, err := rules.Lex(row.Expr, target)
		if err != nil && row.Error != nil && row.Error.Class == evalClassSyntax {
			continue
		}
		if err != nil {
			t.Errorf("row %q does not lex: %v", row.Name, err)

			continue
		}
		for _, tok := range tokens {
			kinds[tok.Kind]++
		}
	}

	for _, k := range []rules.Kind{
		rules.KindVariable, rules.KindInput, rules.KindString, rules.KindPattern,
		rules.KindNull, rules.KindBoolean, rules.KindEquals, rules.KindNotEquals,
		rules.KindMatches, rules.KindNotMatches, rules.KindAnd, rules.KindOr,
		rules.KindNot, rules.KindParenOpen,
	} {
		if kinds[k] == 0 {
			t.Errorf("no row of %s uses %s", evalCasesFile, k)
		}
	}
	for _, c := range []string{evalClassEval, evalClassSyntax} {
		if classes[c] == 0 {
			t.Errorf("no row of %s fails with class %s", evalCasesFile, c)
		}
	}

	t.Logf("eval table: %d rows, %d with a server answer or an explicit probe; %d eval errors, %d syntax errors",
		len(table.Cases), probed, classes[evalClassEval], classes[evalClassSyntax])
}
