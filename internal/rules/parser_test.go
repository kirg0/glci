package rules_test

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	parserCasesFile = "../../testdata/rules/parser.yaml"
	fuzzSeedFile    = "../../testdata/rules/seed.txt"
)

const (
	msgUnmatched     = "Unmatched parenthesis"
	msgUnprocessable = "Unprocessable token found in parse tree: parenthesis_open"
	msgUnreachable   = "Unreachable nodes in parse tree"
	msgEmptyTree     = "Empty parse tree"
	msgInvalidOp     = "Invalid operand"
	msgInvalidLeft   = "Invalid left operand"

	msgInvalidRight = "Invalid right operand"

	msgInvalidRegexp = "Invalid regular expression!"
)

const errorClassLexer = "lexer"

var reachableTexts = map[string]string{
	msgUnmatched:     "parse",
	msgUnprocessable: "parse",
	msgUnreachable:   "parse",
	msgEmptyTree:     "parse",
	msgInvalidOp:     "operator",
	msgInvalidLeft:   "operator",
	"":               "statement",
}

type parserTable struct {
	Cases []parserRow `yaml:"cases"`
}

type parserRow struct {
	Name     string            `yaml:"name"`
	Expr     string            `yaml:"expr"`
	Target   string            `yaml:"target"`
	Tree     string            `yaml:"tree"`
	Error    *parseErrorRow    `yaml:"error"`
	Gate     bool              `yaml:"gate"`
	Source   string            `yaml:"source"`
	Vars     map[string]string `yaml:"vars"`
	Truthful *bool             `yaml:"truthful"`
	Server   string            `yaml:"server"`
	Probe    string            `yaml:"probe"`
}

type parseErrorRow struct {
	Class  string `yaml:"class"`
	Msg    string `yaml:"msg"`
	Offset int    `yaml:"offset"`
	Hint   string `yaml:"hint"`
}

func loadParserTable(tb testing.TB) parserTable {
	tb.Helper()

	src, err := os.ReadFile(parserCasesFile)
	if err != nil {
		tb.Fatalf("read %s: %v", parserCasesFile, err)
	}
	var table parserTable
	dec, err := yamlutil.Decode(parserCasesFile, src, &table)
	if err != nil {
		tb.Fatalf("decode %s: %v", parserCasesFile, err)
	}
	for _, u := range dec.Unknown {
		tb.Errorf("%s: %s", parserCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 {
		tb.Fatalf("%s holds no cases", parserCasesFile)
	}

	seen := make(map[string]bool, len(table.Cases))
	for _, row := range table.Cases {
		if row.Name == "" {
			tb.Fatalf("%s: a row has no name (expr %q)", parserCasesFile, row.Expr)
		}
		if seen[row.Name] {
			tb.Fatalf("%s: row %q is named twice; subtests would shadow each other", parserCasesFile, row.Name)
		}
		seen[row.Name] = true

		outcomes := 0
		if row.Tree != "" {
			outcomes++
		}
		if row.Error != nil {
			outcomes++
		}
		if row.Gate {
			outcomes++
		}
		if outcomes != 1 {
			tb.Fatalf("%s: row %q states %d of tree/error/gate, want exactly one", parserCasesFile, row.Name, outcomes)
		}
		if row.Truthful != nil && row.Tree == "" {
			tb.Fatalf("%s: row %q states truthful without a tree", parserCasesFile, row.Name)
		}
		if row.Error != nil {
			switch row.Error.Class {
			case "parse", "operator", "statement", errorClassLexer:
			default:
				tb.Fatalf("%s: row %q has error class %q", parserCasesFile, row.Name, row.Error.Class)
			}
		}
	}

	return table
}

func TestParseExpr(t *testing.T) {
	t.Parallel()

	table := loadParserTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			target := lexTarget(t, row.Target)
			got, err := rules.ParseExpr(row.Expr, target)

			switch {
			case row.Tree != "":
				if err != nil {
					t.Fatalf("ParseExpr(%q) under %s: unexpected error %v", row.Expr, target.Version, err)
				}
				if got == nil {
					t.Fatalf("ParseExpr(%q) under %s = nil node, nil error", row.Expr, target.Version)
				}
				if diff := cmp.Diff(row.Tree, got.String()); diff != "" {
					t.Errorf("ParseExpr(%q) under %s tree (-want +got):\n%s", row.Expr, target.Version, diff)
				}
				checkShape(t, row.Expr, got)
				if row.Truthful != nil {
					truthful, err := rules.Truthful(got, rules.MapEnv{Variables: row.Vars})
					if err != nil {
						t.Fatalf("Truthful(%q) under vars %v: unexpected error %v", row.Expr, row.Vars, err)
					}
					if truthful != *row.Truthful {
						t.Errorf("Truthful(%q) under vars %v = %v, want %v; the tree %s is not the one the instance evaluates",
							row.Expr, row.Vars, truthful, *row.Truthful, row.Tree)
					}
				}

			case row.Gate:
				checkGate(t, row, target, got, err)

			default:
				checkParseFailure(t, row, target, got, err)
			}

			samePathThroughParse(t, row, target)
		})
	}
}

func checkGate(t *testing.T, row parserRow, target gitlabver.Target, got *rules.Node, err error) {
	t.Helper()

	if err == nil {
		t.Fatalf("ParseExpr(%q) under %s = %v, nil error; want the FeatUnaryNot gate", row.Expr, target.Version, got)
	}
	want := target.Require(gitlabver.FeatUnaryNot)
	if want == nil {
		t.Fatalf("row %q marks a gate, but target %s supports FeatUnaryNot; the row is wrong", row.Name, target.Version)
	}
	var gate *gitlabver.GateError
	if !errors.As(err, &gate) {
		t.Fatalf("ParseExpr(%q) under %s error is %T (%v), want a *gitlabver.GateError", row.Expr, target.Version, err, err)
	}
	if _, ok := err.(*gitlabver.GateError); !ok { //nolint:errorlint // the contract returns the gate itself, not a wrapper
		t.Errorf("ParseExpr(%q) under %s error is %T wrapping the gate; the contract returns *gitlabver.GateError itself", row.Expr, target.Version, err)
	}
	if diff := cmp.Diff(want, gate); diff != "" {
		t.Errorf("ParseExpr(%q) under %s gate (-want +got):\n%s", row.Expr, target.Version, diff)
	}
	if got != nil {
		t.Errorf("ParseExpr(%q) returned node %v next to an error", row.Expr, got)
	}
}

func checkParseFailure(t *testing.T, row parserRow, target gitlabver.Target, got *rules.Node, err error) {
	t.Helper()

	want := row.Error
	if err == nil {
		t.Fatalf("ParseExpr(%q) under %s = %v, nil error; want %s %q at offset %d",
			row.Expr, target.Version, got, want.Class, want.Msg, want.Offset)
	}
	if got != nil {
		t.Errorf("ParseExpr(%q) returned node %v next to an error", row.Expr, got)
	}
	if err.Error() == "" {
		t.Errorf("ParseExpr(%q) error renders as an empty string", row.Expr)
	}

	if want.Class == errorClassLexer {
		syn, ok := err.(*rules.SyntaxError) //nolint:errorlint // the contract returns the lexer's error as it is
		if !ok || syn == nil {
			t.Fatalf("ParseExpr(%q) error is %T (%v), want the lexer's *rules.SyntaxError", row.Expr, err, err)
		}
		if syn.Offset != want.Offset || syn.Msg != want.Msg {
			t.Errorf("ParseExpr(%q) lexer error = {Offset: %d, Msg: %q}, want {Offset: %d, Msg: %q}",
				row.Expr, syn.Offset, syn.Msg, want.Offset, want.Msg)
		}
		if syn.Gate != nil {
			t.Errorf("ParseExpr(%q) lexer error carries gate %v, want nil", row.Expr, syn.Gate)
		}
		if got := syn.Hint.String(); got != want.Hint {
			t.Errorf("ParseExpr(%q) lexer error Hint = %q, want %q", row.Expr, got, want.Hint)
		}

		return
	}

	pe, ok := err.(*rules.ParseError) //nolint:errorlint // the contract fixes the concrete type
	if !ok || pe == nil {
		t.Fatalf("ParseExpr(%q) error is %T (%v), want *rules.ParseError", row.Expr, err, err)
	}
	gotRow := parseErrorRow{Class: pe.Class.String(), Msg: pe.Msg, Offset: pe.Offset}
	if diff := cmp.Diff(*want, gotRow); diff != "" {
		t.Errorf("ParseExpr(%q) under %s error (-want +got):\n%s", row.Expr, target.Version, diff)
	}
}

func samePathThroughParse(t *testing.T, row parserRow, target gitlabver.Target) {
	t.Helper()

	tokens, lexErr := rules.Lex(row.Expr, target)
	if lexErr != nil {
		return
	}
	node, err := rules.Parse(tokens)

	if len(tokens) == 0 {
		pe, ok := err.(*rules.ParseError) //nolint:errorlint // the contract fixes the concrete type
		if !ok || pe == nil {
			t.Fatalf("Parse(no tokens of %q) = %v, %v; want *rules.ParseError %q", row.Expr, node, err, msgEmptyTree)
		}
		if pe.Class != rules.ClassParse || pe.Msg != msgEmptyTree || pe.Offset != 0 {
			t.Errorf("Parse(no tokens of %q) error = {%s %q %d}, want {parse %q 0}", row.Expr, pe.Class, pe.Msg, pe.Offset, msgEmptyTree)
		}

		return
	}

	switch {
	case row.Tree != "":
		if err != nil || node == nil {
			t.Fatalf("Parse(Lex(%q)) = %v, %v; want tree %s", row.Expr, node, err, row.Tree)
		}
		if got := node.String(); got != row.Tree {
			t.Errorf("Parse(Lex(%q)) = %s, want %s: ParseExpr and Parse disagree", row.Expr, got, row.Tree)
		}
	case row.Error != nil:
		pe, ok := err.(*rules.ParseError) //nolint:errorlint // the contract fixes the concrete type
		if !ok || pe == nil {
			t.Fatalf("Parse(Lex(%q)) error is %T (%v), want *rules.ParseError", row.Expr, err, err)
		}
		gotRow := parseErrorRow{Class: pe.Class.String(), Msg: pe.Msg, Offset: pe.Offset}
		if diff := cmp.Diff(*row.Error, gotRow); diff != "" {
			t.Errorf("Parse(Lex(%q)) error (-want +got): ParseExpr and Parse disagree\n%s", row.Expr, diff)
		}
	}
}

func checkShape(tb testing.TB, expr string, n *rules.Node) {
	tb.Helper()

	var walk func(n *rules.Node)
	walk = func(n *rules.Node) {
		tok := n.Token
		end := tok.Offset + len(tok.Text)
		if tok.Offset < 0 || end > len(expr) || expr[tok.Offset:end] != tok.Text {
			tb.Errorf("node %s: token Text %q is not expr[%d:%d] of %q", tok.Kind, tok.Text, tok.Offset, end, expr)
		}
		switch {
		case isValue(tok.Kind):
			if n.Operand != nil || n.Left != nil || n.Right != nil {
				tb.Errorf("value node %q of %q has children", tok.Text, expr)
			}
		case tok.Kind == rules.KindNot:
			if n.Operand == nil || n.Left != nil || n.Right != nil {
				tb.Fatalf("\"!\" node at %d of %q: want only Operand set", tok.Offset, expr)
			}
			walk(n.Operand)
		case isBinary(tok.Kind):
			if n.Operand != nil || n.Left == nil || n.Right == nil {
				tb.Fatalf("%q node at %d of %q: want only Left and Right set", tok.Text, tok.Offset, expr)
			}
			walk(n.Left)
			walk(n.Right)
		default:
			tb.Errorf("node of kind %s at %d of %q; parentheses never reach the tree", tok.Kind, tok.Offset, expr)
		}
	}
	walk(n)
}

func isValue(k rules.Kind) bool {
	switch k {
	case rules.KindInput, rules.KindVariable, rules.KindString, rules.KindPattern, rules.KindNull, rules.KindBoolean:
		return true
	default:
		return false
	}
}

func isBinary(k rules.Kind) bool {
	switch k {
	case rules.KindEquals, rules.KindMatches, rules.KindNotEquals, rules.KindNotMatches, rules.KindAnd, rules.KindOr:
		return true
	default:
		return false
	}
}

func TestParseNoTokens(t *testing.T) {
	t.Parallel()

	for name, tokens := range map[string][]rules.Token{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node, err := rules.Parse(tokens)
			if node != nil {
				t.Errorf("Parse(%s) node = %v, want nil", name, node)
			}
			pe, ok := err.(*rules.ParseError) //nolint:errorlint // the contract fixes the concrete type
			if !ok || pe == nil {
				t.Fatalf("Parse(%s) error is %T (%v), want *rules.ParseError", name, err, err)
			}
			want := parseErrorRow{Class: "parse", Msg: msgEmptyTree, Offset: 0}
			if diff := cmp.Diff(want, parseErrorRow{Class: pe.Class.String(), Msg: pe.Msg, Offset: pe.Offset}); diff != "" {
				t.Errorf("Parse(%s) error (-want +got):\n%s", name, diff)
			}
		})
	}
}

func TestErrorClassNames(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		class rules.ErrorClass
		name  string
	}{
		{rules.ClassParse, "parse"},
		{rules.ClassOperator, "operator"},
		{rules.ClassStatement, "statement"},
	} {
		if got := c.class.String(); got != c.name {
			t.Errorf("ErrorClass(%d).String() = %q, want %q", int(c.class), got, c.name)
		}
	}
}

func TestParseTableCoverage(t *testing.T) {
	t.Parallel()

	table := loadParserTable(t)
	texts := make(map[string]bool)
	lone := make(map[rules.Kind]bool)
	operators := make(map[rules.Kind]bool)
	for _, row := range table.Cases {
		if row.Error != nil && row.Error.Class != errorClassLexer {
			if class, ok := reachableTexts[row.Error.Msg]; !ok || class != row.Error.Class {
				t.Errorf("row %q: %s %q is no reachable text of that class", row.Name, row.Error.Class, row.Error.Msg)
			}
			texts[row.Error.Msg] = true
		}
		if row.Tree == "" {
			continue
		}
		tokens, err := rules.Lex(row.Expr, lexTarget(t, row.Target))
		if err != nil {
			t.Errorf("row %q states a tree, but Lex(%q) fails: %v", row.Name, row.Expr, err)

			continue
		}
		if len(tokens) == 1 {
			lone[tokens[0].Kind] = true
		}
		for _, tok := range tokens {
			if tok.Kind == rules.KindNot || isBinary(tok.Kind) {
				operators[tok.Kind] = true
			}
		}
	}

	var missing []string
	for msg, class := range reachableTexts {
		if !texts[msg] {
			missing = append(missing, class+" "+strconv.Quote(msg))
		}
	}
	values := []rules.Kind{rules.KindInput, rules.KindVariable, rules.KindString, rules.KindPattern, rules.KindNull, rules.KindBoolean}
	for _, k := range values {
		if !lone[k] {
			missing = append(missing, "lone "+k.String())
		}
	}
	ops := []rules.Kind{rules.KindEquals, rules.KindMatches, rules.KindNotEquals, rules.KindNotMatches, rules.KindAnd, rules.KindOr, rules.KindNot}
	for _, k := range ops {
		if !operators[k] {
			missing = append(missing, "operator "+k.String())
		}
	}

	t.Logf("%d rows; %d reachable error texts, %d covered (%q unreachable); %d value types, %d alone; %d operators, %d in trees",
		len(table.Cases), len(reachableTexts), len(texts), msgInvalidRight, len(values), len(lone), len(ops), len(operators))
	if len(missing) > 0 {
		slices.Sort(missing)
		t.Errorf("%s lacks rows for: %s", parserCasesFile, strings.Join(missing, "; "))
	}
}

func FuzzParseExpr(f *testing.F) {
	for _, row := range loadParserTable(f).Cases {
		f.Add(row.Expr)
	}
	for _, line := range seedExprs(f) {
		f.Add(line)
	}

	f.Fuzz(func(t *testing.T, expr string) {
		target := lexTarget(t, "")
		node, err := rules.ParseExpr(expr, target)
		if (node == nil) == (err == nil) {
			t.Fatalf("ParseExpr(%q) = %v, %v; want exactly one of a node and an error", expr, node, err)
		}
		tokens, lexErr := rules.Lex(expr, target)

		if err != nil {
			checkFuzzError(t, expr, err, tokens, lexErr)

			return
		}

		checkShape(t, expr, node)
		var used []int
		collectOffsets(node, &used)
		slices.Sort(used)
		var want []int
		for _, tok := range tokens {
			if tok.Kind != rules.KindParenOpen && tok.Kind != rules.KindParenClose {
				want = append(want, tok.Offset)
			}
		}
		if diff := cmp.Diff(want, used); diff != "" {
			t.Errorf("ParseExpr(%q) tree %s does not use every operand and operator exactly once (-want +got offsets):\n%s", expr, node, diff)
		}

		again := parenthesized(node)
		reparsed, err := rules.ParseExpr(again, target)
		var syn *rules.SyntaxError
		if errors.As(err, &syn) && syn.Msg == "Too many tokens!" {
			return
		}
		if err != nil {
			t.Fatalf("ParseExpr(%q), the parenthesized form of %q: %v", again, expr, err)
		}
		if reparsed.String() != node.String() {
			t.Errorf("ParseExpr(%q) = %s, but its parenthesized form %q parses to %s", expr, node, again, reparsed)
		}
	})
}

func checkFuzzError(t *testing.T, expr string, err error, tokens []rules.Token, lexErr error) {
	t.Helper()

	switch e := err.(type) { //nolint:errorlint // the contract fixes the concrete types
	case *rules.SyntaxError:
		if lexErr == nil && (e.Msg != msgInvalidRegexp || !patternAt(tokens, e.Offset)) {
			t.Errorf("ParseExpr(%q) returned lexer error %v, but Lex succeeds", expr, e)
		}
		if lexErr != nil && e.Msg == msgInvalidRegexp {
			t.Errorf("ParseExpr(%q) = %v, but Lex fails first with %v", expr, e, lexErr)
		}
		if e.Gate != nil {
			t.Errorf("ParseExpr(%q) under 18.11 carries gate %v", expr, e.Gate)
		}
	case *rules.ParseError:
		if lexErr != nil {
			t.Errorf("ParseExpr(%q) = parse error %v, but Lex fails first with %v", expr, e, lexErr)
		}
		if e.Msg == msgInvalidRight {
			t.Errorf("ParseExpr(%q) = %q, which the traced code cannot reach", expr, msgInvalidRight)
		}
		if class, ok := reachableTexts[e.Msg]; !ok || class != e.Class.String() {
			t.Errorf("ParseExpr(%q) = %s %q, no reachable text of that class", expr, e.Class, e.Msg)
		}
		if e.Offset < 0 || (len(expr) > 0 && e.Offset >= len(expr)) {
			t.Errorf("ParseExpr(%q) offset %d is outside the expression", expr, e.Offset)
		}
		if isStatement := e.Class == rules.ClassStatement; isStatement != (lexErr == nil && len(tokens) == 0) {
			t.Errorf("ParseExpr(%q) class %s with %d tokens; the statement error is exactly the empty token list", expr, e.Class, len(tokens))
		}
	default:
		t.Errorf("ParseExpr(%q) error is %T (%v), want *rules.SyntaxError or *rules.ParseError", expr, err, err)
	}
}

func patternAt(tokens []rules.Token, offset int) bool {
	for _, tok := range tokens {
		if tok.Offset == offset {
			return tok.Kind == rules.KindPattern
		}
	}

	return false
}

func collectOffsets(n *rules.Node, out *[]int) {
	if n == nil {
		return
	}
	*out = append(*out, n.Token.Offset)
	collectOffsets(n.Operand, out)
	collectOffsets(n.Left, out)
	collectOffsets(n.Right, out)
}

func parenthesized(n *rules.Node) string {
	switch {
	case n.Operand != nil:
		return "!(" + parenthesized(n.Operand) + ")"
	case n.Left != nil:
		return "(" + parenthesized(n.Left) + ") " + n.Token.Text + " (" + parenthesized(n.Right) + ")"
	default:
		return n.Token.Text
	}
}

func seedExprs(tb testing.TB) []string {
	tb.Helper()

	src, err := os.ReadFile(fuzzSeedFile)
	if err != nil {
		tb.Fatalf("read %s: %v", fuzzSeedFile, err)
	}
	var out []string
	for line := range strings.SplitSeq(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if inner, ok := strings.CutPrefix(line, "'"); ok && strings.HasSuffix(inner, "'") {
			if inner = strings.TrimSuffix(inner, "'"); !strings.Contains(inner, "'") {
				line = inner
			}
		}
		out = append(out, line)
	}

	return out
}
